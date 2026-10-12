//go:build integration

package onlineddl

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	_ "github.com/go-sql-driver/mysql"
)

func TestOnlineDDLToolsIntegration(t *testing.T) {
	if os.Getenv("ONLINE_DDL_INTEGRATION") != "1" {
		t.Skip("run through make test-online-ddl-integration")
	}
	host := envOnlineDDL("ONLINE_DDL_IT_HOST", "mysql80-source")
	portValue, err := strconv.ParseUint(envOnlineDDL("ONLINE_DDL_IT_PORT", "3306"), 10, 16)
	if err != nil {
		t.Fatal(err)
	}
	password := envOnlineDDL("ONLINE_DDL_IT_PASSWORD", "online_ddl_it")
	db, err := sql.Open("mysql", fmt.Sprintf("root:%s@tcp(%s:%d)/?charset=utf8mb4&parseTime=true&multiStatements=true", password, host, portValue))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 7*time.Minute)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		"DROP DATABASE IF EXISTS online_ddl_it",
		"CREATE DATABASE online_ddl_it",
	} {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { _, _ = db.Exec("DROP DATABASE IF EXISTS online_ddl_it") })

	adapters := map[string]Adapter{
		ModeGhost: NewGhostAdapter("/usr/local/bin/gh-ost"),
		ModePTOSC: NewPTOSCAdapter("/usr/local/bin/pt-online-schema-change"),
	}
	for mode, adapter := range adapters {
		version, err := adapter.Version(ctx)
		if err != nil || strings.TrimSpace(version) == "" {
			t.Fatalf("%s version=%q err=%v", mode, version, err)
		}
		t.Logf("%s version: %s", mode, version)
	}

	t.Run("source and replica use ROW FULL replication", func(t *testing.T) {
		var format, image string
		var replicas int
		if err := db.QueryRowContext(ctx, "SELECT @@GLOBAL.binlog_format, @@GLOBAL.binlog_row_image").Scan(&format, &image); err != nil {
			t.Fatal(err)
		}
		if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM performance_schema.replication_group_members").Scan(&replicas); err != nil {
			// Async replication is proven by SHOW REPLICAS below; group membership may be empty.
			replicas = 0
		}
		rows, err := db.QueryContext(ctx, "SHOW REPLICAS")
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		replicaRegistered := rows.Next()
		if !replicaRegistered || !strings.EqualFold(format, "ROW") || !strings.EqualFold(image, "FULL") {
			t.Fatalf("format=%s image=%s group_members=%d replica_registered=%v", format, image, replicas, replicaRegistered)
		}
	})

	for _, mode := range []string{ModeGhost, ModePTOSC} {
		mode := mode
		t.Run(mode+" cut-over", func(t *testing.T) {
			table := integrationTableName(mode, "cutover")
			seedOnlineDDLTable(t, db, table, 11)
			process := startOnlineDDLTool(t, adapters[mode], onlineDDLRequest(host, uint16(portValue), password, mode, table, "ADD COLUMN tool_note VARCHAR(64) NULL"))
			result, waitErr := waitOnlineDDLProcess(t, process, 2*time.Minute)
			if waitErr != nil {
				t.Fatalf("%s failed: %v\nstdout=%s\nstderr=%s", mode, waitErr, result.Stdout, result.Stderr)
			}
			assertColumnExists(t, db, table, "tool_note")
			artifacts, err := DiscoverArtifacts(ctx, SQLArtifactProbe{DB: db}, mode, "online_ddl_it", table)
			if err != nil {
				t.Fatal(err)
			}
			if artifacts.HasArtifacts() {
				t.Fatalf("%s successful cut-over left artifacts: %+v", mode, artifacts.Items)
			}
		})

		t.Run(mode+" preserves supported utf8mb4 metadata and row data", func(t *testing.T) {
			table := integrationTableName(mode, "utf8mb4")
			seedMultilingualOnlineDDLTable(t, db, table)
			beforeRows := multilingualRows(t, db, table)
			wantRows := fmt.Sprintf("1:%X:%X|2:%X:%X", []byte("中文"), []byte("測試😀"), []byte("繁體"), []byte("資料🚀"))
			if beforeRows != wantRows {
				t.Fatalf("multilingual seed rows=%q want=%q", beforeRows, wantRows)
			}
			process := startOnlineDDLTool(t, adapters[mode], onlineDDLRequest(host, uint16(portValue), password, mode, table, "ADD COLUMN status VARCHAR(32) CHARACTER SET utf8mb4 NOT NULL DEFAULT '待處理' COMMENT '處理狀態 Status'"))
			result, waitErr := waitOnlineDDLProcess(t, process, 2*time.Minute)
			if waitErr != nil {
				t.Fatalf("%s multilingual migration failed: %v\nstdout=%s\nstderr=%s", mode, waitErr, result.Stdout, result.Stderr)
			}
			if afterRows := multilingualRows(t, db, table); afterRows != beforeRows {
				t.Fatalf("%s multilingual rows changed: before=%q after=%q", mode, beforeRows, afterRows)
			}
			assertTableMetadata(t, db, table, "utf8mb4_0900_ai_ci", "中文 English 資料表")
			assertColumnMetadata(t, db, table, "display_name", "utf8mb4", "utf8mb4_0900_ai_ci", "中文欄位 Name", "'未設定'")
			assertColumnMetadata(t, db, table, "status", "utf8mb4", "utf8mb4_0900_ai_ci", "處理狀態 Status", "'待處理'")
			assertShowCreateContains(t, db, table, "`display_name`", "`status`", "DEFAULT CHARSET=utf8mb4", "COLLATE=utf8mb4_0900_ai_ci", "COMMENT='中文 English 資料表'", "DEFAULT '待處理'", "COMMENT '處理狀態 Status'")
		})

		t.Run(mode+" preserves latin1 data and UTF-8 metadata", func(t *testing.T) {
			table := integrationTableName(mode, "latin1")
			seedLatin1OnlineDDLTable(t, db, table)
			beforeRows := latin1Rows(t, db, table)
			if beforeRows != "1:636166E9|2:706C61696E2D6173636969" {
				t.Fatalf("latin1 seed rows=%q", beforeRows)
			}
			process := startOnlineDDLTool(t, adapters[mode], onlineDDLRequest(host, uint16(portValue), password, mode, table, "ADD INDEX idx_payload (payload) COMMENT '中文索引註解'"))
			result, waitErr := waitOnlineDDLProcess(t, process, 2*time.Minute)
			if waitErr != nil {
				t.Fatalf("%s latin1 migration failed: %v\nstdout=%s\nstderr=%s", mode, waitErr, result.Stdout, result.Stderr)
			}
			if afterRows := latin1Rows(t, db, table); afterRows != beforeRows {
				t.Fatalf("%s latin1 rows changed: before=%q after=%q", mode, beforeRows, afterRows)
			}
			assertTableMetadata(t, db, table, "latin1_swedish_ci", "latin1 中文表註解")
			assertColumnMetadata(t, db, table, "payload", "latin1", "latin1_swedish_ci", "原始中文註解", "")
			var indexComment string
			if err := db.QueryRow("SELECT INDEX_COMMENT FROM information_schema.STATISTICS WHERE TABLE_SCHEMA='online_ddl_it' AND TABLE_NAME=? AND INDEX_NAME='idx_payload' LIMIT 1", table).Scan(&indexComment); err != nil || indexComment != "中文索引註解" {
				t.Fatalf("%s latin1 index comment=%q err=%v", mode, indexComment, err)
			}
			assertShowCreateContains(t, db, table, "DEFAULT CHARSET=latin1", "COMMENT='latin1 中文表註解'", "COMMENT '原始中文註解'", "COMMENT '中文索引註解'")
		})

		t.Run(mode+" pause resume with concurrent DML", func(t *testing.T) {
			table := integrationTableName(mode, "control")
			seedOnlineDDLTable(t, db, table, 16)
			req := onlineDDLRequest(host, uint16(portValue), password, mode, table, "ADD COLUMN controlled_note VARCHAR(64) NULL")
			process := startOnlineDDLTool(t, adapters[mode], req)
			done := make(chan struct{})
			var result ToolResult
			var waitErr error
			go func() { result, waitErr = process.Wait(); close(done) }()
			pauseOnlineDDLProcess(t, process, done, mode)
			select {
			case <-done:
				t.Fatalf("%s completed before pause could be observed: %v\n%s", mode, waitErr, result.Stderr)
			case <-time.After(250 * time.Millisecond):
			}
			updateResult, err := db.ExecContext(ctx, "UPDATE online_ddl_it."+quoteIntegration(table)+" SET payload='during-copy' WHERE id <= 50")
			if err != nil {
				t.Fatal(err)
			}
			wantUpdated, err := updateResult.RowsAffected()
			if err != nil {
				t.Fatal(err)
			}
			if err := process.Resume(); err != nil {
				t.Fatalf("resume %s: %v", mode, err)
			}
			select {
			case <-done:
			case <-time.After(3 * time.Minute):
				_ = process.Terminate()
				t.Fatalf("%s did not finish after resume", mode)
			}
			if waitErr != nil {
				t.Fatalf("%s failed after resume: %v\nstdout=%s\nstderr=%s", mode, waitErr, result.Stdout, result.Stderr)
			}
			assertColumnExists(t, db, table, "controlled_note")
			var updated int
			if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM online_ddl_it."+quoteIntegration(table)+" WHERE payload='during-copy'").Scan(&updated); err != nil || int64(updated) != wantUpdated {
				t.Fatalf("concurrent DML rows=%d want=%d err=%v", updated, wantUpdated, err)
			}
		})

		t.Run(mode+" cancel preserves source and inventories artifacts", func(t *testing.T) {
			table := integrationTableName(mode, "cancel")
			seedOnlineDDLTable(t, db, table, 16)
			process := startOnlineDDLTool(t, adapters[mode], onlineDDLRequest(host, uint16(portValue), password, mode, table, "ADD COLUMN cancelled_note VARCHAR(64) NULL"))
			done := make(chan struct{})
			go func() { _, _ = process.Wait(); close(done) }()
			pauseOnlineDDLProcess(t, process, done, mode)
			if err := process.CancelGracefully(); err != nil {
				t.Fatalf("cancel %s: %v", mode, err)
			}
			select {
			case <-done:
			case <-time.After(20 * time.Second):
				_ = process.Terminate()
				<-done
			}
			var sourceExists bool
			if err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM information_schema.TABLES WHERE TABLE_SCHEMA='online_ddl_it' AND TABLE_NAME=?)", table).Scan(&sourceExists); err != nil || !sourceExists {
				t.Fatalf("source exists=%v err=%v", sourceExists, err)
			}
			artifacts, err := DiscoverArtifacts(ctx, SQLArtifactProbe{DB: db}, mode, "online_ddl_it", table)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("%s cancel artifacts: %+v", mode, artifacts.Items)
		})
	}

	t.Run("credential and network failures remain bounded", func(t *testing.T) {
		for name, mutate := range map[string]func(*ToolRequest){
			"invalid credential":   func(req *ToolRequest) { req.Password = "wrong" },
			"unreachable endpoint": func(req *ToolRequest) { req.Host, req.Port = "127.0.0.1", 1 },
		} {
			t.Run(name, func(t *testing.T) {
				req := onlineDDLRequest(host, uint16(portValue), password, ModePTOSC, "ptosc_cutover", "ADD COLUMN never_added INT NULL")
				req.Timeout = 10 * time.Second
				mutate(&req)
				process := startOnlineDDLTool(t, adapters[ModePTOSC], req)
				_, err := waitOnlineDDLProcess(t, process, 15*time.Second)
				if !errors.Is(err, ErrToolProcessFailed) && !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("error=%v", err)
				}
			})
		}
	})
}

func onlineDDLRequest(host string, port uint16, password, mode, table, alter string) ToolRequest {
	parameters := DefaultParameters(mode)
	if mode == ModeGhost {
		parameters.Ghost.ChunkSize = 100
		parameters.Ghost.NiceRatio = 1
	} else {
		chunk := 100
		parameters.PTOSC.ChunkSize = &chunk
	}
	return ToolRequest{Statement: Statement{Database: "online_ddl_it", Table: table, AlterClause: alter}, Parameters: parameters, Host: host, Port: port, Username: "root", Password: password, Timeout: 3 * time.Minute, MaxOutputBytes: maxToolOutputBytes}
}

func startOnlineDDLTool(t *testing.T, adapter Adapter, request ToolRequest) ToolProcess {
	t.Helper()
	process, err := adapter.Start(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	return process
}

func waitOnlineDDLProcess(t *testing.T, process ToolProcess, timeout time.Duration) (ToolResult, error) {
	t.Helper()
	done := make(chan struct{})
	var result ToolResult
	var err error
	go func() { result, err = process.Wait(); close(done) }()
	select {
	case <-done:
		return result, err
	case <-time.After(timeout):
		_ = process.Terminate()
		<-done
		t.Fatalf("tool process timed out after %s", timeout)
		return ToolResult{}, context.DeadlineExceeded
	}
}

func pauseOnlineDDLProcess(t *testing.T, process ToolProcess, done <-chan struct{}, mode string) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-done:
			t.Fatalf("%s completed before pause became available", mode)
		default:
		}
		if err := process.Pause(); err == nil {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	_ = process.Terminate()
	t.Fatalf("%s pause did not become available", mode)
}

func seedOnlineDDLTable(t *testing.T, db *sql.DB, table string, doublings int) {
	t.Helper()
	quoted := "online_ddl_it." + quoteIntegration(table)
	if _, err := db.Exec("DROP TABLE IF EXISTS " + quoted); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("CREATE TABLE " + quoted + " (id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY, payload VARCHAR(255) NOT NULL) ENGINE=InnoDB"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO " + quoted + " (payload) VALUES (REPEAT('x', 200))"); err != nil {
		t.Fatal(err)
	}
	for range doublings {
		if _, err := db.Exec("INSERT INTO " + quoted + " (payload) SELECT payload FROM " + quoted); err != nil {
			t.Fatal(err)
		}
	}
}

func seedMultilingualOnlineDDLTable(t *testing.T, db *sql.DB, table string) {
	t.Helper()
	quoted := "online_ddl_it." + quoteIntegration(table)
	if _, err := db.Exec("DROP TABLE IF EXISTS " + quoted); err != nil {
		t.Fatal(err)
	}
	statement := "CREATE TABLE " + quoted + " (id BIGINT NOT NULL PRIMARY KEY, display_name VARCHAR(64) CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_ai_ci NOT NULL DEFAULT '未設定' COMMENT '中文欄位 Name', note VARCHAR(64) CHARACTER SET utf8mb4 NOT NULL COMMENT '資料內容 Payload') ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci COMMENT='中文 English 資料表'"
	if _, err := db.Exec(statement); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO " + quoted + " (id, display_name, note) VALUES (1, '中文', '測試😀'), (2, '繁體', '資料🚀')"); err != nil {
		t.Fatal(err)
	}
}

func seedLatin1OnlineDDLTable(t *testing.T, db *sql.DB, table string) {
	t.Helper()
	quoted := "online_ddl_it." + quoteIntegration(table)
	if _, err := db.Exec("DROP TABLE IF EXISTS " + quoted); err != nil {
		t.Fatal(err)
	}
	statement := "CREATE TABLE " + quoted + " (id BIGINT NOT NULL PRIMARY KEY, payload VARCHAR(64) CHARACTER SET latin1 COLLATE latin1_swedish_ci NOT NULL COMMENT '原始中文註解') ENGINE=InnoDB DEFAULT CHARSET=latin1 COLLATE=latin1_swedish_ci COMMENT='latin1 中文表註解'"
	if _, err := db.Exec(statement); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO " + quoted + " (id, payload) VALUES (1, CONVERT(0x636166E9 USING latin1)), (2, 'plain-ascii')"); err != nil {
		t.Fatal(err)
	}
}

func multilingualRows(t *testing.T, db *sql.DB, table string) string {
	t.Helper()
	var snapshot string
	query := "SELECT GROUP_CONCAT(CONCAT(id, ':', HEX(display_name), ':', HEX(note)) ORDER BY id SEPARATOR '|') FROM online_ddl_it." + quoteIntegration(table)
	if err := db.QueryRow(query).Scan(&snapshot); err != nil {
		t.Fatal(err)
	}
	return snapshot
}

func latin1Rows(t *testing.T, db *sql.DB, table string) string {
	t.Helper()
	var snapshot string
	query := "SELECT GROUP_CONCAT(CONCAT(id, ':', HEX(payload)) ORDER BY id SEPARATOR '|') FROM online_ddl_it." + quoteIntegration(table)
	if err := db.QueryRow(query).Scan(&snapshot); err != nil {
		t.Fatal(err)
	}
	return snapshot
}

func assertTableMetadata(t *testing.T, db *sql.DB, table, wantCollation, wantComment string) {
	t.Helper()
	var collation, comment string
	if err := db.QueryRow("SELECT TABLE_COLLATION, TABLE_COMMENT FROM information_schema.TABLES WHERE TABLE_SCHEMA='online_ddl_it' AND TABLE_NAME=?", table).Scan(&collation, &comment); err != nil || collation != wantCollation || comment != wantComment {
		t.Fatalf("table %s collation=%q comment=%q err=%v", table, collation, comment, err)
	}
}

func assertColumnMetadata(t *testing.T, db *sql.DB, table, column, wantCharset, wantCollation, wantComment, wantDefault string) {
	t.Helper()
	var charset, collation, comment string
	var defaultValue sql.NullString
	if err := db.QueryRow("SELECT CHARACTER_SET_NAME, COLLATION_NAME, COLUMN_COMMENT, COLUMN_DEFAULT FROM information_schema.COLUMNS WHERE TABLE_SCHEMA='online_ddl_it' AND TABLE_NAME=? AND COLUMN_NAME=?", table, column).Scan(&charset, &collation, &comment, &defaultValue); err != nil {
		t.Fatal(err)
	}
	gotDefault := ""
	if defaultValue.Valid {
		gotDefault = "'" + defaultValue.String + "'"
	}
	if charset != wantCharset || collation != wantCollation || comment != wantComment || gotDefault != wantDefault {
		t.Fatalf("column %s.%s charset=%q collation=%q comment=%q default=%q", table, column, charset, collation, comment, gotDefault)
	}
}

func assertShowCreateContains(t *testing.T, db *sql.DB, table string, expected ...string) {
	t.Helper()
	var returnedTable, createSQL string
	if err := db.QueryRow("SHOW CREATE TABLE online_ddl_it."+quoteIntegration(table)).Scan(&returnedTable, &createSQL); err != nil {
		t.Fatal(err)
	}
	for _, value := range expected {
		if !strings.Contains(createSQL, value) {
			t.Fatalf("SHOW CREATE TABLE %s missing %q:\n%s", table, value, createSQL)
		}
	}
}

func assertColumnExists(t *testing.T, db *sql.DB, table, column string) {
	t.Helper()
	var exists bool
	if err := db.QueryRow("SELECT EXISTS(SELECT 1 FROM information_schema.COLUMNS WHERE TABLE_SCHEMA='online_ddl_it' AND TABLE_NAME=? AND COLUMN_NAME=?)", table, column).Scan(&exists); err != nil || !exists {
		t.Fatalf("column %s.%s exists=%v err=%v", table, column, exists, err)
	}
}

func integrationTableName(mode, suffix string) string {
	return strings.NewReplacer("-", "", " ", "_").Replace(mode + "_" + suffix)
}
func quoteIntegration(value string) string { return "`" + strings.ReplaceAll(value, "`", "``") + "`" }
func envOnlineDDL(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}
