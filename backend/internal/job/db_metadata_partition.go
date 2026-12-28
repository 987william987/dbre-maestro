package job

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/go-sql-driver/mysql"
)

// Partition and INSTANT row version inspection run inside the object scan, on the same metadata
// connection, as separate queries: INNODB_TABLES only matches TABLES through a computed name (no index)
// and has one row per partition, and PARTITIONS has one row per partition, so neither fits the
// one-row-per-table object query. Each query fails independently without failing the object scan.

// collectMySQLInstantRowVersions returns the highest TOTAL_ROW_VERSIONS per "database.table" (only tables
// with at least one version). supported is false when the server has no TOTAL_ROW_VERSIONS (< 8.0.29).
func collectMySQLInstantRowVersions(ctx context.Context, db *sql.DB) (map[string]int, bool, error) {
	rows, err := db.QueryContext(ctx, `SELECT NAME, TOTAL_ROW_VERSIONS FROM information_schema.INNODB_TABLES WHERE TOTAL_ROW_VERSIONS > 0`)
	if err != nil {
		var mysqlErr *mysql.MySQLError
		if errors.As(err, &mysqlErr) && (mysqlErr.Number == 1054 || mysqlErr.Number == 1109) {
			return nil, false, nil
		}
		return nil, false, err
	}
	defer rows.Close()
	versions := map[string]int{}
	for rows.Next() {
		var name string
		var total int
		if err := rows.Scan(&name, &total); err != nil {
			return nil, false, err
		}
		key, ok := innodbTableKey(name)
		if !ok {
			continue
		}
		if total > versions[key] {
			versions[key] = total
		}
	}
	return versions, true, rows.Err()
}

// innodbTableKey converts an InnoDB table name ("db/t", "db/t#p#p0", "db/t#p#p0#sp#p0sp0", with special
// characters encoded as @XXXX) to the lower-cased "db.t" key used to match information_schema.TABLES.
func innodbTableKey(name string) (string, bool) {
	slash := strings.Index(name, "/")
	if slash <= 0 {
		return "", false
	}
	database, table := name[:slash], name[slash+1:]
	if index := strings.Index(strings.ToLower(table), "#p#"); index >= 0 {
		table = table[:index]
	}
	return objectKey(decodeInnoDBIdentifier(database), decodeInnoDBIdentifier(table)), true
}

var innodbEncodedChar = regexp.MustCompile(`@([0-9a-fA-F]{4})`)

func decodeInnoDBIdentifier(value string) string {
	return innodbEncodedChar.ReplaceAllStringFunc(value, func(match string) string {
		code, err := strconv.ParseUint(match[1:], 16, 32)
		if err != nil {
			return match
		}
		return string(rune(code))
	})
}

func objectKey(database, table string) string {
	return strings.ToLower(database) + "." + strings.ToLower(table)
}

type mysqlPartitionRow struct {
	Database           string
	Table              string
	Partition          string
	Ordinal            int
	Method             string
	SubpartitionMethod string
	Expression         string
	Description        string
	Rows               int64
	AutoIncrement      sql.NullInt64
}

type mysqlColumnInfo struct {
	DataType      string
	AutoIncrement bool
}

// collectMySQLPartitions reads every partitioned table. It pins one connection to turn off the
// information_schema statistics cache (information_schema_stats_expiry, 24h by default), otherwise
// AUTO_INCREMENT and partition row counts can be a day old and hide data already landing in MAXVALUE.
func collectMySQLPartitions(ctx context.Context, db *sql.DB, conn *model.DBConnection, snapshotAt time.Time, clusterName, nodeName *string) ([]model.DBPartitionSnapshot, error) {
	pinned, err := db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	defer pinned.Close()
	return readMySQLPartitions(ctx, pinned, conn, snapshotAt, clusterName, nodeName, "", "")
}

// ReadMySQLTablePartitions reads one table's partitions as they are right now, on the caller's connection.
// It returns nil when the table does not exist or is not partitioned.
func ReadMySQLTablePartitions(ctx context.Context, pinned *sql.Conn, conn *model.DBConnection, database, table string) (*model.DBPartitionSnapshot, error) {
	items, err := readMySQLPartitions(ctx, pinned, conn, time.Now().UTC(), nil, nil, database, table)
	if err != nil || len(items) == 0 {
		return nil, err
	}
	return &items[0], nil
}

// readMySQLPartitions reads every partitioned table, or only database.table when both are given.
func readMySQLPartitions(ctx context.Context, pinned *sql.Conn, conn *model.DBConnection, snapshotAt time.Time, clusterName, nodeName *string, database, table string) ([]model.DBPartitionSnapshot, error) {
	only, args := "", []any{}
	if database != "" && table != "" {
		only, args = " AND P.TABLE_SCHEMA = ? AND P.TABLE_NAME = ?", []any{database, table}
	}
	// Older servers have no such variable; the cached statistics are then the best available.
	_, _ = pinned.ExecContext(ctx, `SET SESSION information_schema_stats_expiry = 0`)

	rows, err := pinned.QueryContext(ctx, `SELECT P.TABLE_SCHEMA, P.TABLE_NAME, P.PARTITION_NAME, P.PARTITION_ORDINAL_POSITION,
		       P.PARTITION_METHOD, IFNULL(P.SUBPARTITION_METHOD, ''), IFNULL(P.PARTITION_EXPRESSION, ''),
		       IFNULL(P.PARTITION_DESCRIPTION, ''), SUM(IFNULL(P.TABLE_ROWS, 0)), T.AUTO_INCREMENT
		FROM information_schema.PARTITIONS P
		INNER JOIN information_schema.TABLES T ON T.TABLE_SCHEMA = P.TABLE_SCHEMA AND T.TABLE_NAME = P.TABLE_NAME
		WHERE P.PARTITION_NAME IS NOT NULL
		  AND P.TABLE_SCHEMA NOT IN ('information_schema', 'performance_schema', 'mysql', 'sys')`+only+`
		GROUP BY P.TABLE_SCHEMA, P.TABLE_NAME, P.PARTITION_NAME, P.PARTITION_ORDINAL_POSITION, P.PARTITION_METHOD,
		         P.SUBPARTITION_METHOD, P.PARTITION_EXPRESSION, P.PARTITION_DESCRIPTION, T.AUTO_INCREMENT
		ORDER BY P.TABLE_SCHEMA, P.TABLE_NAME, P.PARTITION_ORDINAL_POSITION`, args...)
	if err != nil {
		return nil, fmt.Errorf("query mysql partitions: %w", err)
	}
	partitionRows := make([]mysqlPartitionRow, 0)
	for rows.Next() {
		var row mysqlPartitionRow
		if err := rows.Scan(&row.Database, &row.Table, &row.Partition, &row.Ordinal, &row.Method, &row.SubpartitionMethod, &row.Expression, &row.Description, &row.Rows, &row.AutoIncrement); err != nil {
			rows.Close()
			return nil, fmt.Errorf("scan mysql partition row: %w", err)
		}
		partitionRows = append(partitionRows, row)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	if len(partitionRows) == 0 {
		return []model.DBPartitionSnapshot{}, nil
	}

	columnRows, err := pinned.QueryContext(ctx, `SELECT C.TABLE_SCHEMA, C.TABLE_NAME, C.COLUMN_NAME, C.DATA_TYPE, C.EXTRA
		FROM information_schema.COLUMNS C
		INNER JOIN (SELECT DISTINCT TABLE_SCHEMA, TABLE_NAME FROM information_schema.PARTITIONS P WHERE PARTITION_NAME IS NOT NULL`+only+`) P
		        ON P.TABLE_SCHEMA = C.TABLE_SCHEMA AND P.TABLE_NAME = C.TABLE_NAME`, args...)
	if err != nil {
		return nil, fmt.Errorf("query mysql partition key columns: %w", err)
	}
	defer columnRows.Close()
	columns := map[string]mysqlColumnInfo{}
	for columnRows.Next() {
		var database, table, column, dataType, extra string
		if err := columnRows.Scan(&database, &table, &column, &dataType, &extra); err != nil {
			return nil, fmt.Errorf("scan mysql partition key column: %w", err)
		}
		columns[objectKey(database, table)+"."+strings.ToLower(column)] = mysqlColumnInfo{
			DataType:      strings.ToLower(dataType),
			AutoIncrement: strings.Contains(strings.ToLower(extra), "auto_increment"),
		}
	}
	if err := columnRows.Err(); err != nil {
		return nil, err
	}
	return buildPartitionSnapshots(partitionRows, columns, conn, snapshotAt, clusterName, nodeName), nil
}

// buildPartitionSnapshots folds per-partition rows (already ordered) into one snapshot per table.
func buildPartitionSnapshots(rows []mysqlPartitionRow, columns map[string]mysqlColumnInfo, conn *model.DBConnection, snapshotAt time.Time, clusterName, nodeName *string) []model.DBPartitionSnapshot {
	items := make([]model.DBPartitionSnapshot, 0)
	var current *model.DBPartitionSnapshot
	for _, row := range rows {
		if current == nil || current.DatabaseName != row.Database || current.TableName != row.Table {
			items = append(items, model.DBPartitionSnapshot{
				SnapshotAt:          snapshotAt,
				DBConnectionID:      conn.ID,
				ConnectionName:      conn.Name,
				ClusterName:         clusterName,
				NodeName:            nodeName,
				DatabaseName:        row.Database,
				TableName:           row.Table,
				PartitionMethod:     strings.ToUpper(row.Method),
				PartitionExpression: row.Expression,
				Partitions:          []model.DBPartitionInfo{},
			})
			current = &items[len(items)-1]
			if row.SubpartitionMethod != "" {
				method := strings.ToUpper(row.SubpartitionMethod)
				current.SubpartitionMethod = &method
			}
			if row.AutoIncrement.Valid && row.AutoIncrement.Int64 > 0 {
				value := uint64(row.AutoIncrement.Int64)
				current.AutoIncrementValue = &value
			}
			if column := partitionKeyColumn(row.Expression); column != "" {
				if info, ok := columns[objectKey(row.Database, row.Table)+"."+strings.ToLower(column)]; ok {
					dataType := info.DataType
					current.KeyColumnType = &dataType
					current.KeyColumnAutoIncrement = info.AutoIncrement
				}
			}
		}
		current.Partitions = append(current.Partitions, model.DBPartitionInfo{
			Name:        row.Partition,
			Ordinal:     row.Ordinal,
			Description: row.Description,
			Rows:        row.Rows,
		})
		current.PartitionCount = len(current.Partitions)
	}
	return items
}

var partitionKeyColumnPattern = regexp.MustCompile("^(?:[a-z_]+\\()?`([^`]+)`\\)?$")

// partitionKeyColumn returns the single column of a partition expression such as "`id`" or
// "to_days(`created_at`)"; multi-column or complex expressions return "".
func partitionKeyColumn(expression string) string {
	match := partitionKeyColumnPattern.FindStringSubmatch(strings.ToLower(strings.TrimSpace(expression)))
	if match == nil {
		return ""
	}
	// Return the original-case column name.
	start := strings.Index(expression, "`")
	end := strings.LastIndex(expression, "`")
	if start < 0 || end <= start {
		return match[1]
	}
	return expression[start+1 : end]
}
