package repository

import (
	"context"
	"database/sql/driver"
	"fmt"
	"strings"

	"github.com/jmoiron/sqlx"
)

// Rows written inside one transaction go out as multi-row INSERTs instead of
// one round trip per row: a 5,000-row snapshot used to keep its transaction
// open 4-8 s and trip the long-transaction alert. A batch ends at
// batchInsertMaxRows rows (16 columns x 1,000 stays under MySQL's 65,535
// placeholder limit) or about batchInsertMaxBytes of argument data, whichever
// comes first, so long sql_stmt values cannot build a statement larger than
// max_allowed_packet. Batching does not limit how many rows are written.
const (
	batchInsertMaxRows  = 1000
	batchInsertMaxBytes = 16 << 20
)

// placeholderRow returns "(?, ?, ...)" with n placeholders.
func placeholderRow(n int) string {
	return "(" + strings.TrimSuffix(strings.Repeat("?, ", n), ", ") + ")"
}

// insertRowsInBatches runs insertPrefix ("INSERT INTO t (...) VALUES ") followed
// by one rowPlaceholder per row, rowArgs(i) supplying the arguments of row i.
func insertRowsInBatches(ctx context.Context, tx *sqlx.Tx, insertPrefix, rowPlaceholder string, total int, rowArgs func(int) []any) error {
	for start := 0; start < total; {
		values := make([]string, 0, min(total-start, batchInsertMaxRows))
		var args []any
		size, end := 0, start
		for end < total && end-start < batchInsertMaxRows {
			row := rowArgs(end)
			rowSize := approxArgsBytes(row)
			if end > start && size+rowSize > batchInsertMaxBytes {
				break
			}
			values = append(values, rowPlaceholder)
			args = append(args, row...)
			size += rowSize
			end++
		}
		if _, err := tx.ExecContext(ctx, insertPrefix+strings.Join(values, ", "), args...); err != nil {
			return fmt.Errorf("rows %d-%d: %w", start+1, end, err)
		}
		start = end
	}
	return nil
}

// approxArgsBytes estimates how many bytes the arguments add to the statement.
func approxArgsBytes(args []any) int {
	total := 0
	for _, arg := range args {
		if valuer, ok := arg.(driver.Valuer); ok {
			if value, err := valuer.Value(); err == nil {
				arg = value
			}
		}
		switch v := arg.(type) {
		case string:
			total += len(v)
		case *string:
			if v != nil {
				total += len(*v)
			}
		case []byte:
			total += len(v)
		default:
			total += 8
		}
	}
	return total
}
