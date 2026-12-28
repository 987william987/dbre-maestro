package onlineddl

import (
	"github.com/dbre-maestro/maestro/internal/sqlparse"
	tidbast "github.com/pingcap/tidb/pkg/parser/ast"
)

// Execution plan item statuses.
const (
	PlanStatusNeedsManual  = "needs_manual"  // the platform does not pick a mode; the executor must
	PlanStatusNeedsConfirm = "needs_confirm" // a mode is suggested and waits for confirmation
	PlanStatusConfirming   = "confirming"    // dry-run in progress
	PlanStatusConfirmed    = "confirmed"
)

// Plan categories, checked in this order; the first match wins.
const (
	PlanCategoryNotAlter       = 1
	PlanCategoryNotProbed      = 2
	PlanCategoryUniqueKey      = 3
	PlanCategoryColumnChange   = 4
	PlanCategoryInstant        = 5
	PlanCategoryAddIndex       = 6
	PlanCategoryInplaceRebuild = 7
	PlanCategoryBlocksWrites   = 8
	PlanCategoryUnclassified   = 9
	// Checked first for an ALTER; numbered last so stored categories keep their meaning.
	PlanCategoryPartition = 10
)

// Reason codes shown to the executor next to the suggested mode.
const (
	PlanReasonNotAlter         = "not_alter"
	PlanReasonNotProbed        = "not_probed"
	PlanReasonUniqueKeyChange  = "unique_key_change"
	PlanReasonNarrowingChange  = "narrowing_change"
	PlanReasonInstant          = "instant"
	PlanReasonMetadataOnly     = "metadata_only"
	PlanReasonAddIndex         = "add_index"
	PlanReasonInplaceRebuild   = "inplace_rebuild"
	PlanReasonInstantLimit     = "instant_limit"
	PlanReasonBlocksWrites     = "blocks_writes"
	PlanReasonUnclassified     = "unclassified"
	PlanReasonPartition        = "partition"
	PlanReasonPartitionRebuild = "partition_rebuild"
	// PlanReasonPartitionSplitEmptyMaxValue: REORGANIZE that only splits the empty MAXVALUE partition.
	PlanReasonPartitionSplitEmptyMaxValue = "partition_split_empty_maxvalue"
)

// Details that narrow a reason down (why a statement counts as not probed, or why no mode was suggested).
const (
	PlanDetailNoProbeResult       = "no_probe_result"
	PlanDetailRuleDisabled        = "rule_disabled"
	PlanDetailRebuildUnknown      = "rebuild_unknown"
	PlanDetailRowsUnknown         = "rows_unknown"
	PlanDetailColumnChangeUnknown = "column_change_unknown"
	PlanDetailOverThreshold       = "over_threshold"
	PlanDetailToolsUnavailable    = "tools_unavailable"
	PlanDetailToolUnsupported     = "tool_unsupported_operation"
)

// Review issue codes the suggestion reads. The table rebuild and instant codes come from the shadow
// algorithm probe; the column change codes report whether a MODIFY / CHANGE / CONVERT can lose data.
const (
	IssueCodeInstant            = "ddl_algorithm.instant"
	IssueCodeRebuildCopy        = "ddl_table_rebuild.copy"
	IssueCodeRebuildInplace     = "ddl_table_rebuild.inplace"
	IssueCodeColumnChangeSafe   = "ddl_column_change.safe"
	IssueCodeColumnChangeUnsafe = "ddl_column_change.unsafe"
)

// IssueParamColumnChange on a probe issue records that the statement's column changes were compared and
// found safe; nothing is shown for it in the review message.
const (
	IssueParamColumnChange = "column_change"
	ColumnChangeSafe       = "safe"
)

// PlanIssue is the part of a SQL review issue the suggestion needs.
type PlanIssue struct {
	Code   string
	Params map[string]any
}

// PlanInput describes one approved DDL statement.
type PlanInput struct {
	SQL    string
	Issues []PlanIssue
	// Rows is the table row count seen at review time, nil when unknown.
	Rows *int64
	// Threshold is the row threshold of the ddl_table_rebuild review rule.
	Threshold int64
	// GhostAvailable / PTOSCAvailable are false when the tool is disabled, missing, or the target does
	// not meet its requirements (for gh-ost: binlog on, ROW format, binlog_row_image=FULL).
	GhostAvailable bool
	PTOSCAvailable bool
	// ProbeRuleDisabled is true when the ddl_table_rebuild review rule is off, so no ALTER gets probed.
	ProbeRuleDisabled bool
	// MaxValueSplitEmpty is true when the statement only splits the table's MAXVALUE partition (see
	// MaxValueSplitPartition) and that partition was found to hold no rows when the plan was built.
	MaxValueSplitEmpty bool
}

// PlanSuggestion is the suggested way to run one statement.
type PlanSuggestion struct {
	Category int
	// Mode is empty when Status is needs_manual.
	Mode   string
	Status string
	Reason string
	Detail string
}

// SuggestPlan picks how an approved DDL statement should run: natively when that is quick and safe, with
// gh-ost / pt-osc when a native run would block writes or rebuild a large table, and by the executor when
// the platform cannot tell or either choice can lose data. The version mismatch note is not an input.
func SuggestPlan(in PlanInput) PlanSuggestion {
	stmt := parsePlanStatement(in.SQL)
	if stmt.kind == planStatementOther {
		return confirmedNative(PlanCategoryNotAlter, PlanReasonNotAlter)
	}
	if stmt.partitionOnly {
		// Partition statements cannot be probed: MySQL reads an ALGORITHM clause after DROP PARTITION as one
		// more partition name. They do not need a probe either. Whether and when the statement runs stays
		// with the workflow rule and the executor; the platform only picks the mode.
		if stmt.partitionNativeOnly {
			// Statements on existing partitions (DROP, TRUNCATE, ADD, EXCHANGE...) have one way to run.
			// gh-ost and pt-osc apply the ALTER to an empty copy of the table and then copy every row, so
			// a dropped or truncated partition's rows come back and the tool still reports success.
			return confirmedNative(PlanCategoryPartition, PlanReasonPartition)
		}
		// Re-partitioning (PARTITION BY, REMOVE PARTITIONING, REORGANIZE, COALESCE, REBUILD) copies every row
		// and blocks writes for as long as that takes (MySQL only accepts COPY or a shared lock; REMOVE
		// PARTITIONING on a million rows took 25s). The tools give the same result online, so it goes to a
		// tool whatever the table size, like any other ALTER that blocks writes. A person can still switch a
		// small table to native.
		//
		// The exception is adding partitions to a table that ends in MAXVALUE: that is written as REORGANIZE
		// of the MAXVALUE partition, and while that partition is empty there are no rows to move. Natively it
		// is a metadata change; a tool would copy the whole table to add a few empty partitions.
		if in.MaxValueSplitEmpty {
			return confirmedNative(PlanCategoryPartition, PlanReasonPartitionSplitEmptyMaxValue)
		}
		return toolOnly(in, stmt, PlanCategoryPartition, PlanReasonPartitionRebuild)
	}
	probe := readPlanProbe(in.Issues)
	if stmt.kind == planStatementAlter {
		if !probe.found {
			if in.ProbeRuleDisabled {
				// Say what to fix: without the rule the platform cannot choose for any ALTER.
				return needsManual(PlanCategoryNotProbed, PlanReasonNotProbed, PlanDetailRuleDisabled)
			}
			return needsManual(PlanCategoryNotProbed, PlanReasonNotProbed, PlanDetailNoProbeResult)
		}
		if probe.detail == "rebuild_unknown" {
			return needsManual(PlanCategoryNotProbed, PlanReasonNotProbed, PlanDetailRebuildUnknown)
		}
		if probe.advice == "rows_unknown" {
			return needsManual(PlanCategoryNotProbed, PlanReasonNotProbed, PlanDetailRowsUnknown)
		}
	}

	if stmt.addsUniqueKey {
		// A new unique or primary key changes which data the table accepts, so a person confirms it even on a
		// small table, where the native ALTER is safe for existing rows (it fails on a duplicate).
		return bySize(in, PlanCategoryUniqueKey, PlanReasonUniqueKeyChange, PlanStatusNeedsConfirm)
	}

	instant := probe.found && probe.algorithm == "INSTANT"
	if stmt.changesColumns && !instant {
		switch {
		case hasIssue(in.Issues, IssueCodeColumnChangeUnsafe):
			return bySize(in, PlanCategoryColumnChange, PlanReasonNarrowingChange, PlanStatusNeedsConfirm)
		case !columnChangeMarkedSafe(in.Issues):
			return needsManual(PlanCategoryNotProbed, PlanReasonNotProbed, PlanDetailColumnChangeUnknown)
		}
	}

	if stmt.kind != planStatementAlter {
		// CREATE INDEX / DROP INDEX are not probed; they run INPLACE without a rebuild.
		if stmt.kind == planStatementDropIndex {
			return confirmedNative(PlanCategoryInstant, PlanReasonMetadataOnly)
		}
		return nativeOrTool(in, stmt, PlanCategoryAddIndex, PlanReasonAddIndex)
	}

	switch {
	case instant:
		return confirmedNative(PlanCategoryInstant, PlanReasonInstant)
	case probe.algorithm == "COPY" || probe.lock == "SHARED":
		return toolOnly(in, stmt, PlanCategoryBlocksWrites, PlanReasonBlocksWrites)
	case probe.detail == "instant_limit":
		return toolOnly(in, stmt, PlanCategoryInplaceRebuild, PlanReasonInstantLimit)
	case probe.lock != "NONE":
		return needsManual(PlanCategoryUnclassified, PlanReasonUnclassified, "")
	case probe.detail == "rebuild":
		return nativeOrTool(in, stmt, PlanCategoryInplaceRebuild, PlanReasonInplaceRebuild)
	case probe.detail == "no_rebuild" && stmt.metadataOnly:
		return confirmedNative(PlanCategoryInstant, PlanReasonMetadataOnly)
	case probe.detail == "no_rebuild" && stmt.addsIndex && stmt.onlyIndexAndMetadata:
		return nativeOrTool(in, stmt, PlanCategoryAddIndex, PlanReasonAddIndex)
	}
	return needsManual(PlanCategoryUnclassified, PlanReasonUnclassified, "")
}

func confirmedNative(category int, reason string) PlanSuggestion {
	return PlanSuggestion{Category: category, Mode: ModeNative, Status: PlanStatusConfirmed, Reason: reason}
}

func needsManual(category int, reason, detail string) PlanSuggestion {
	return PlanSuggestion{Category: category, Status: PlanStatusNeedsManual, Reason: reason, Detail: detail}
}

// bySize runs small tables natively (a duplicate or unconvertible value makes the native ALTER fail and
// leaves the data untouched) and leaves large tables to the executor: a native run takes long, while the
// external tools copy rows with INSERT IGNORE and can silently drop or change them.
func bySize(in PlanInput, category int, reason, smallTableStatus string) PlanSuggestion {
	if in.Rows == nil {
		return needsManual(category, reason, PlanDetailRowsUnknown)
	}
	if *in.Rows > in.Threshold {
		return needsManual(category, reason, PlanDetailOverThreshold)
	}
	return PlanSuggestion{Category: category, Mode: ModeNative, Status: smallTableStatus, Reason: reason}
}

// nativeOrTool runs tables up to the threshold natively and larger ones with an external tool.
func nativeOrTool(in PlanInput, stmt planStatement, category int, reason string) PlanSuggestion {
	if in.Rows == nil {
		return needsManual(PlanCategoryNotProbed, PlanReasonNotProbed, PlanDetailRowsUnknown)
	}
	if *in.Rows <= in.Threshold {
		return confirmedNative(category, reason)
	}
	return toolOnly(in, stmt, category, reason)
}

// toolOnly suggests gh-ost, or pt-osc when gh-ost cannot be used, and confirms the suggestion itself: the
// statements that reach here cannot lose or change data (narrowing column changes and new unique keys are
// handled before), the plan shows which statement uses which tool before anyone presses Execute, and the
// tool's dry-run runs right before the statement. Only statements that can affect data wait for a person.
// The platform never swaps the tool later: if the dry-run fails, a person chooses another mode.
func toolOnly(in PlanInput, stmt planStatement, category int, reason string) PlanSuggestion {
	if stmt.toolUnsupported {
		return needsManual(category, reason, PlanDetailToolUnsupported)
	}
	var tools []string
	if in.GhostAvailable {
		tools = append(tools, ModeGhost)
	}
	if in.PTOSCAvailable {
		tools = append(tools, ModePTOSC)
	}
	if len(tools) == 0 {
		return needsManual(category, reason, PlanDetailToolsUnavailable)
	}
	return PlanSuggestion{Category: category, Mode: tools[0], Status: PlanStatusConfirmed, Reason: reason}
}

type planProbe struct {
	found     bool
	algorithm string // INSTANT | INPLACE | COPY
	lock      string // NONE | SHARED | DEFAULT
	detail    string
	advice    string
}

func readPlanProbe(issues []PlanIssue) planProbe {
	for _, issue := range issues {
		switch issue.Code {
		case IssueCodeRebuildCopy:
			return planProbe{found: true, algorithm: "COPY"}
		case IssueCodeRebuildInplace:
			return planProbe{
				found:     true,
				algorithm: "INPLACE",
				lock:      paramString(issue.Params, "lock"),
				detail:    paramString(issue.Params, "detail"),
				advice:    paramString(issue.Params, "advice"),
			}
		}
	}
	if hasIssue(issues, IssueCodeInstant) {
		return planProbe{found: true, algorithm: "INSTANT"}
	}
	return planProbe{}
}

// columnChangeMarkedSafe reports whether the review compared the columns and found the change safe. The
// separate safe issue is what reviews stored before the verdict moved onto the probe issue.
func columnChangeMarkedSafe(issues []PlanIssue) bool {
	if hasIssue(issues, IssueCodeColumnChangeSafe) {
		return true
	}
	for _, issue := range issues {
		switch issue.Code {
		case IssueCodeRebuildCopy, IssueCodeRebuildInplace, IssueCodeInstant:
			if paramString(issue.Params, IssueParamColumnChange) == ColumnChangeSafe {
				return true
			}
		}
	}
	return false
}

func hasIssue(issues []PlanIssue, code string) bool {
	for _, issue := range issues {
		if issue.Code == code {
			return true
		}
	}
	return false
}

func paramString(params map[string]any, key string) string {
	value, _ := params[key].(string)
	return value
}

const (
	planStatementOther = iota
	planStatementAlter
	planStatementCreateIndex
	planStatementDropIndex
)

type planStatement struct {
	kind int
	// addsUniqueKey: the statement adds a UNIQUE or PRIMARY KEY.
	addsUniqueKey bool
	// changesColumns: MODIFY / CHANGE COLUMN or a table-level CONVERT TO / default charset change.
	changesColumns bool
	// addsIndex: at least one non-unique ADD INDEX.
	addsIndex bool
	// metadataOnly: every spec only changes metadata (DROP / RENAME INDEX, RENAME COLUMN, defaults...).
	metadataOnly bool
	// onlyIndexAndMetadata: every spec is a non-unique ADD INDEX or a metadata-only change.
	onlyIndexAndMetadata bool
	// toolUnsupported: gh-ost and pt-osc cannot run the statement (RENAME TO, partition management).
	toolUnsupported bool
	// partitionOnly: every spec is partition management.
	partitionOnly bool
	// partitionNativeOnly: at least one spec works on existing partitions, which the tools cannot do.
	partitionNativeOnly bool
}

func parsePlanStatement(sqlText string) planStatement {
	parsed, err := sqlparse.ParseSQL(sqlparse.DialectMySQL, sqlText)
	if err != nil || len(parsed.Statements) != 1 {
		return planStatement{kind: planStatementOther}
	}
	switch node := parsed.Statements[0].AST.(type) {
	case *tidbast.CreateIndexStmt:
		return planStatement{
			kind:                 planStatementCreateIndex,
			addsUniqueKey:        node.KeyType == tidbast.IndexKeyTypeUnique,
			addsIndex:            node.KeyType != tidbast.IndexKeyTypeUnique,
			onlyIndexAndMetadata: node.KeyType != tidbast.IndexKeyTypeUnique,
		}
	case *tidbast.DropIndexStmt:
		return planStatement{kind: planStatementDropIndex, metadataOnly: true, onlyIndexAndMetadata: true}
	case *tidbast.AlterTableStmt:
		if node.Table == nil || len(node.Specs) == 0 {
			return planStatement{kind: planStatementOther}
		}
		return parsePlanAlter(node)
	}
	return planStatement{kind: planStatementOther}
}

func parsePlanAlter(alter *tidbast.AlterTableStmt) planStatement {
	stmt := planStatement{kind: planStatementAlter, metadataOnly: true, onlyIndexAndMetadata: true}
	partitionSpecs, otherSpecs := 0, 0
	for _, spec := range alter.Specs {
		if spec == nil {
			continue
		}
		metadata, index := false, false
		if SpecChangesColumnDefinitions(spec) {
			stmt.changesColumns = true
		}
		switch spec.Tp {
		case tidbast.AlterTableAlgorithm, tidbast.AlterTableLock:
			// ALGORITHM= / LOCK= clauses only steer how the other specs run.
			continue
		case tidbast.AlterTableDropIndex, tidbast.AlterTableRenameIndex, tidbast.AlterTableRenameColumn,
			tidbast.AlterTableAlterColumn, tidbast.AlterTableIndexInvisible:
			metadata = true
		case tidbast.AlterTableAddConstraint:
			if spec.Constraint != nil {
				switch spec.Constraint.Tp {
				case tidbast.ConstraintPrimaryKey, tidbast.ConstraintUniq, tidbast.ConstraintUniqKey, tidbast.ConstraintUniqIndex:
					stmt.addsUniqueKey = true
				case tidbast.ConstraintKey, tidbast.ConstraintIndex:
					index = true
					stmt.addsIndex = true
				}
			}
		case tidbast.AlterTableAddColumns:
			for _, column := range spec.NewColumns {
				if columnDefinesUniqueKey(column) {
					stmt.addsUniqueKey = true
				}
			}
		case tidbast.AlterTableModifyColumn, tidbast.AlterTableChangeColumn:
			// A column change only counts as metadata-only when the review marked it safe and the probe
			// reported no rebuild; SuggestPlan checks both before it reads metadataOnly.
			metadata = true
			for _, column := range spec.NewColumns {
				if columnDefinesUniqueKey(column) {
					stmt.addsUniqueKey = true
				}
			}
		case tidbast.AlterTableOption:
			// Table COMMENT, AUTO_INCREMENT and persistent-statistics options only change the data dictionary.
			// Other options (ENGINE, ROW_FORMAT, character set...) still need a person.
			metadata = onlyMetadataTableOptions(spec.Options)
		case tidbast.AlterTableRenameTable:
			stmt.toolUnsupported = true
		default:
			if isPartitionSpec(spec.Tp) && !isPartitionRebuildSpec(spec.Tp) {
				stmt.toolUnsupported = true
				stmt.partitionNativeOnly = true
			}
		}
		if isPartitionSpec(spec.Tp) {
			partitionSpecs++
		} else {
			otherSpecs++
		}
		if !metadata {
			stmt.metadataOnly = false
		}
		if !metadata && !index {
			stmt.onlyIndexAndMetadata = false
		}
	}
	stmt.partitionOnly = partitionSpecs > 0 && otherSpecs == 0
	return stmt
}

// MaxValueSplitPartition reports whether the statement is exactly one REORGANIZE PARTITION of a single
// partition into several, the last of which is again LESS THAN MAXVALUE, and returns that partition's name.
// That is how partitions are added to a table that ends in a MAXVALUE partition. Whether the named partition
// really is the MAXVALUE one, and empty, is for the caller to check on the table.
func MaxValueSplitPartition(sqlText string) (string, bool) {
	parsed, err := sqlparse.ParseSQL(sqlparse.DialectMySQL, sqlText)
	if err != nil || len(parsed.Statements) != 1 {
		return "", false
	}
	node, ok := parsed.Statements[0].AST.(*tidbast.AlterTableStmt)
	if !ok || len(node.Specs) != 1 {
		return "", false
	}
	spec := node.Specs[0]
	if spec.Tp != tidbast.AlterTableReorganizePartition || len(spec.PartitionNames) != 1 || len(spec.PartDefinitions) < 2 {
		return "", false
	}
	last, ok := spec.PartDefinitions[len(spec.PartDefinitions)-1].Clause.(*tidbast.PartitionDefinitionClauseLessThan)
	if !ok || len(last.Exprs) != 1 {
		return "", false
	}
	if _, isMaxValue := last.Exprs[0].(*tidbast.MaxValueExpr); !isMaxValue {
		return "", false
	}
	return spec.PartitionNames[0].O, true
}

// onlyMetadataTableOptions reports whether every table option only changes the data dictionary.
func onlyMetadataTableOptions(options []*tidbast.TableOption) bool {
	if len(options) == 0 {
		return false
	}
	for _, option := range options {
		if option == nil {
			continue
		}
		switch option.Tp {
		case tidbast.TableOptionComment, tidbast.TableOptionAutoIncrement, tidbast.TableOptionStatsPersistent,
			tidbast.TableOptionStatsAutoRecalc, tidbast.TableOptionStatsSamplePages:
		default:
			return false
		}
	}
	return true
}

// SpecChangesColumnDefinitions reports whether an ALTER spec can change the definition of existing columns:
// MODIFY / CHANGE COLUMN, or a table-level character set / collation change (including CONVERT TO).
// The SQL review compares the columns before and after such a statement and records whether data can be lost.
func SpecChangesColumnDefinitions(spec *tidbast.AlterTableSpec) bool {
	if spec == nil {
		return false
	}
	switch spec.Tp {
	case tidbast.AlterTableModifyColumn, tidbast.AlterTableChangeColumn:
		return true
	case tidbast.AlterTableOption:
		for _, option := range spec.Options {
			if option != nil && (option.Tp == tidbast.TableOptionCharset || option.Tp == tidbast.TableOptionCollate) {
				return true
			}
		}
	}
	return false
}

func columnDefinesUniqueKey(column *tidbast.ColumnDef) bool {
	if column == nil {
		return false
	}
	for _, option := range column.Options {
		if option != nil && (option.Tp == tidbast.ColumnOptionPrimaryKey || option.Tp == tidbast.ColumnOptionUniqKey) {
			return true
		}
	}
	return false
}

// PartitionNativeOnly reports whether the statement works on existing partitions and so must not be handed
// to gh-ost / pt-osc.
func PartitionNativeOnly(sqlText string) bool {
	return parsePlanStatement(sqlText).partitionNativeOnly
}

// isPartitionRebuildSpec lists the partition clauses that rewrite the whole table into a new layout. Applied
// to an empty copy they give the copy the new layout, and the copied rows land in the right partitions.
func isPartitionRebuildSpec(tp tidbast.AlterTableType) bool {
	switch tp {
	case tidbast.AlterTablePartition, tidbast.AlterTableRemovePartitioning, tidbast.AlterTableReorganizePartition,
		tidbast.AlterTableCoalescePartitions, tidbast.AlterTableRebuildPartition:
		return true
	}
	return false
}

func isPartitionSpec(tp tidbast.AlterTableType) bool {
	switch tp {
	case tidbast.AlterTableAddPartitions, tidbast.AlterTablePartitionAttributes, tidbast.AlterTablePartitionOptions,
		tidbast.AlterTableCoalescePartitions, tidbast.AlterTableDropPartition, tidbast.AlterTableTruncatePartition,
		tidbast.AlterTablePartition, tidbast.AlterTableRemovePartitioning, tidbast.AlterTableRebuildPartition,
		tidbast.AlterTableReorganizePartition, tidbast.AlterTableCheckPartitions, tidbast.AlterTableExchangePartition,
		tidbast.AlterTableOptimizePartition, tidbast.AlterTableRepairPartition,
		tidbast.AlterTableImportPartitionTablespace, tidbast.AlterTableDiscardPartitionTablespace:
		return true
	}
	return false
}
