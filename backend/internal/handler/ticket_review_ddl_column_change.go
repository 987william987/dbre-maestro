package handler

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/onlineddl"
	tidbast "github.com/pingcap/tidb/pkg/parser/ast"
)

// Column change reasons: why changing a column definition can lose or alter existing data.
const (
	columnChangeNotNull        = "null_to_not_null"
	columnChangeCharset        = "charset_changed"
	columnChangeLengthReduced  = "length_reduced"
	columnChangeSign           = "sign_changed"
	columnChangeIntegerNarrow  = "integer_narrowed"
	columnChangeDecimalNarrow  = "decimal_narrowed"
	columnChangeTypeChanged    = "type_changed"
	columnChangeEnumSetChanged = "enum_set_changed"
	columnChangePrecision      = "precision_changed"
)

// evaluateColumnChanges records whether an ALTER that changes column definitions can lose or alter data.
// The execution plan reads the note: an unsafe change never goes to gh-ost / pt-osc, because both copy rows
// with INSERT IGNORE and would truncate or convert values without failing.
func evaluateColumnChanges(alter *tidbast.AlterTableStmt, before, after *shadowTableState, findings *ddlStandardFindings) {
	if alter == nil || before == nil || after == nil {
		return
	}
	changes := false
	renamed := map[string]string{}
	for _, spec := range alter.Specs {
		if onlineddl.SpecChangesColumnDefinitions(spec) {
			changes = true
		}
		if spec == nil {
			continue
		}
		switch spec.Tp {
		case tidbast.AlterTableChangeColumn:
			if spec.OldColumnName != nil && len(spec.NewColumns) > 0 && spec.NewColumns[0] != nil && spec.NewColumns[0].Name != nil {
				renamed[spec.OldColumnName.Name.L] = spec.NewColumns[0].Name.Name.L
			}
		case tidbast.AlterTableRenameColumn:
			if spec.OldColumnName != nil && spec.NewColumnName != nil {
				renamed[spec.OldColumnName.Name.L] = spec.NewColumnName.Name.L
			}
		}
	}
	if !changes {
		return
	}
	type unsafeColumn struct{ column, reason string }
	var unsafe []unsafeColumn
	for name, old := range before.columns {
		target := name
		if to, ok := renamed[name]; ok {
			target = to
		}
		current, ok := after.columns[target]
		if !ok {
			continue // dropped in the same statement
		}
		if reason := columnChangeReason(old, current); reason != "" {
			unsafe = append(unsafe, unsafeColumn{column: target, reason: reason})
		}
	}
	if len(unsafe) == 0 {
		// A safe change needs no line in the review message. The verdict is still recorded, on the probe
		// result, because the execution plan must tell "checked and safe" from "not checked".
		markColumnChangeSafe(findings)
		return
	}
	sort.Slice(unsafe, func(i, j int) bool { return unsafe[i].column < unsafe[j].column })
	names := make([]string, 0, len(unsafe))
	details := make([]map[string]any, 0, len(unsafe))
	for _, item := range unsafe {
		names = append(names, item.column)
		details = append(details, map[string]any{"column": item.column, "reason": item.reason})
	}
	columns := strings.Join(names, ", ")
	findings.note(model.ReviewIssue{
		Code:   onlineddl.IssueCodeColumnChangeUnsafe,
		Params: map[string]any{"columns": columns, "details": details},
		Text:   fmt.Sprintf("欄位變更可能遺失或改變現有資料：%s", columns),
	})
}

var (
	integerRanks = map[string]int{"tinyint": 1, "smallint": 2, "mediumint": 3, "int": 4, "bigint": 5}
	textRanks    = map[string]int{"tinytext": 1, "text": 2, "mediumtext": 3, "longtext": 4}
	blobRanks    = map[string]int{"tinyblob": 1, "blob": 2, "mediumblob": 3, "longblob": 4}
	typeArgs     = regexp.MustCompile(`\(([^)]*)\)`)
)

// columnChangeReason returns why changing a column from before to after can lose or alter data, or "" when
// the change is a safe widening: longer VARCHAR / VARBINARY, a wider integer of the same sign, a DECIMAL
// whose integer and fraction digits both do not shrink, NOT NULL to NULL, or a larger TEXT / BLOB type.
// Anything else counts as unsafe.
func columnChangeReason(before, after shadowColumn) string {
	if before.nullable && !after.nullable {
		return columnChangeNotNull
	}
	if before.charset != after.charset || before.collation != after.collation {
		return columnChangeCharset
	}
	if before.columnType == after.columnType {
		return ""
	}
	if strings.Contains(before.columnType, "unsigned") != strings.Contains(after.columnType, "unsigned") {
		return columnChangeSign
	}
	switch {
	case before.dataType == "varchar" || before.dataType == "varbinary":
		if after.dataType != before.dataType {
			return columnChangeTypeChanged
		}
		if firstTypeArg(after.columnType) < firstTypeArg(before.columnType) {
			return columnChangeLengthReduced
		}
		return ""
	case integerRanks[before.dataType] > 0:
		if integerRanks[after.dataType] == 0 {
			return columnChangeTypeChanged
		}
		if integerRanks[after.dataType] < integerRanks[before.dataType] {
			return columnChangeIntegerNarrow
		}
		return ""
	case before.dataType == "decimal":
		if after.dataType != "decimal" {
			return columnChangeTypeChanged
		}
		beforePrecision, beforeScale := decimalArgs(before.columnType)
		afterPrecision, afterScale := decimalArgs(after.columnType)
		if afterScale < beforeScale || afterPrecision-afterScale < beforePrecision-beforeScale {
			return columnChangeDecimalNarrow
		}
		return ""
	case textRanks[before.dataType] > 0:
		return rankedTypeReason(textRanks, before.dataType, after.dataType)
	case blobRanks[before.dataType] > 0:
		return rankedTypeReason(blobRanks, before.dataType, after.dataType)
	case before.dataType == "enum" || before.dataType == "set":
		return columnChangeEnumSetChanged
	}
	if before.dataType == after.dataType && before.datetimePrecision != after.datetimePrecision {
		return columnChangePrecision
	}
	return columnChangeTypeChanged
}

func rankedTypeReason(ranks map[string]int, before, after string) string {
	if ranks[after] == 0 {
		return columnChangeTypeChanged
	}
	if ranks[after] < ranks[before] {
		return columnChangeLengthReduced
	}
	return ""
}

func firstTypeArg(columnType string) int {
	precision, _ := decimalArgs(columnType)
	return precision
}

// decimalArgs reads "(p,s)" or "(n)" from a column type; missing parts are 0.
func decimalArgs(columnType string) (int, int) {
	match := typeArgs.FindStringSubmatch(columnType)
	if match == nil {
		return 0, 0
	}
	parts := strings.Split(match[1], ",")
	first, _ := strconv.Atoi(strings.TrimSpace(parts[0]))
	second := 0
	if len(parts) > 1 {
		second, _ = strconv.Atoi(strings.TrimSpace(parts[1]))
	}
	return first, second
}

// markColumnChangeSafe records the safe verdict in the params of the algorithm probe issue of the statement.
func markColumnChangeSafe(findings *ddlStandardFindings) {
	for i := range findings.issues {
		switch findings.issues[i].Code {
		case onlineddl.IssueCodeRebuildCopy, onlineddl.IssueCodeRebuildInplace, onlineddl.IssueCodeInstant:
			params := map[string]any{}
			for key, value := range findings.issues[i].Params {
				params[key] = value
			}
			params[onlineddl.IssueParamColumnChange] = onlineddl.ColumnChangeSafe
			findings.issues[i].Params = params
			return
		}
	}
}
