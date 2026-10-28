package dataarchive

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/dbre-maestro/maestro/internal/tableschema"
)

type ExplainResult struct {
	Key           string `json:"key"`
	AccessType    string `json:"type"`
	EstimatedRows int64  `json:"estimated_rows"`
}

// ExplainSelect explains a SELECT on the reader and returns the first plan row.
// Preview uses it on the first-batch SELECT printed by --dry-run, which is the
// query pt-archiver really runs (index-ordered, with LIMIT).
func ExplainSelect(ctx context.Context, q Queryer, statement string) (ExplainResult, error) {
	statement = strings.TrimSpace(statement)
	if !strings.HasPrefix(strings.ToUpper(statement), "SELECT") {
		return ExplainResult{}, fmt.Errorf("explain: not a SELECT statement")
	}
	rows, err := q.QueryContext(ctx, "EXPLAIN "+statement)
	if err != nil {
		return ExplainResult{}, fmt.Errorf("explain: %w", err)
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		return ExplainResult{}, fmt.Errorf("explain: %w", err)
	}
	if !rows.Next() {
		return ExplainResult{}, fmt.Errorf("explain: no plan rows")
	}
	values := make([]sql.NullString, len(columns))
	pointers := make([]any, len(columns))
	for i := range values {
		pointers[i] = &values[i]
	}
	if err := rows.Scan(pointers...); err != nil {
		return ExplainResult{}, fmt.Errorf("explain: %w", err)
	}
	var result ExplainResult
	for i, column := range columns {
		switch strings.ToLower(column) {
		case "key":
			result.Key = values[i].String
		case "type":
			result.AccessType = values[i].String
		case "rows":
			fmt.Sscan(values[i].String, &result.EstimatedRows)
		}
	}
	return result, rows.Err()
}

// EstimateMatchingRows explains a plain filter over the whole table to estimate
// how many rows the task will archive in total.
func EstimateMatchingRows(ctx context.Context, q Queryer, database, table, where string) (ExplainResult, error) {
	statement := fmt.Sprintf("SELECT 1 FROM %s.%s WHERE (%s)", tableschema.QuoteIdentifier(database), tableschema.QuoteIdentifier(table), where)
	return ExplainSelect(ctx, q, statement)
}
