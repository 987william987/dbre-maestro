package handler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/repository"
	"github.com/dbre-maestro/maestro/internal/sqlparse"
	"github.com/dbre-maestro/maestro/internal/sqlpolicy"
)

type changePlanPreviewStatement struct {
	Seq                int                          `json:"seq"`
	Kind               sqlparse.StatementKind       `json:"kind"`
	RawSQL             string                       `json:"raw_sql"`
	NormalizedSQL      string                       `json:"normalized_sql"`
	Status             string                       `json:"status"`
	Message            *string                      `json:"message,omitempty"`
	Issues             model.ReviewIssues           `json:"issues,omitempty"`
	ReviewMode         changePlanReviewMode         `json:"review_mode,omitempty"`
	ScanRowsConfidence changePlanScanRowsConfidence `json:"scan_rows_confidence,omitempty"`
	ReasonCode         string                       `json:"reason_code,omitempty"`
	ScanRows           *int64                       `json:"scan_rows"`
	Tables             []ticketReviewTableMetadata  `json:"tables,omitempty"`
}
type changePlanPreviewSource struct {
	blockPosition uint
	statementSeq  int
	startLine     int
}

type changePlanPreviewSources map[uint][]changePlanPreviewSource
type changePlanPreviewItem struct {
	repository.ChangePlanItemInput
	Statements       []changePlanPreviewStatement `json:"statements"`
	FullReviewStatus string                       `json:"full_review_status"`
}
type changePlanPreviewStage struct {
	Position uint                    `json:"position"`
	Name     string                  `json:"name"`
	Items    []changePlanPreviewItem `json:"items"`
}
type changePlanPreviewResult struct {
	Title            string                   `json:"title"`
	Description      string                   `json:"description,omitempty"`
	Stages           []changePlanPreviewStage `json:"stages"`
	PreviewHash      string                   `json:"preview_hash"`
	FullReviewStatus string                   `json:"full_review_status"`
	input            repository.ChangePlanCreateInput
}
type changePlanPreviewError struct {
	status        int
	code, message string
	blockPosition uint
}

func (e *changePlanPreviewError) Error() string { return e.message }

func previewError(status int, code, message string) *changePlanPreviewError {
	return &changePlanPreviewError{status: status, code: code, message: message}
}

func blockPreviewError(status int, code, message string, blockPosition uint) *changePlanPreviewError {
	return &changePlanPreviewError{status: status, code: code, message: message, blockPosition: blockPosition}
}

func (h *ChangePlanHandler) suggestPreviewInput(ctx context.Context, userID uint64, req changePlanRequest) (repository.ChangePlanCreateInput, changePlanPreviewSources, *changePlanPreviewError) {
	input := repository.ChangePlanCreateInput{Title: strings.TrimSpace(req.Title), Description: strings.TrimSpace(nullableStringValue(req.Description)), SubmitterID: userID}
	sources := make(changePlanPreviewSources)
	blocks := req.SQLBlocks
	if len(blocks) == 0 {
		blocks = []changePlanSQLBlock{{Position: 1, DBConnectionID: req.DefaultDBConnectionID, DatabaseName: req.DefaultDatabaseName, SQLContent: req.SQLContent}}
	}
	if len(blocks) > changePlanMaxItems {
		return input, sources, previewError(422, "change_plan_limit_exceeded", "change plan exceeds SQL block limit")
	}
	totalSQLBytes := 0
	for index, block := range blocks {
		if block.Position != uint(index+1) {
			return input, sources, previewError(422, "invalid_stage_order", "SQL block positions must be contiguous")
		}
		if block.DBConnectionID == 0 || strings.TrimSpace(block.DatabaseName) == "" || strings.TrimSpace(block.SQLContent) == "" {
			return input, sources, blockPreviewError(422, "invalid_change_plan", "each SQL block requires a target, database, and SQL", block.Position)
		}
		totalSQLBytes += len(block.SQLContent)
	}
	if totalSQLBytes > changePlanMaxTotalSQL {
		return input, sources, previewError(422, "change_plan_limit_exceeded", "change plan exceeds SQL size limit")
	}
	statementCount := 0
	for _, block := range blocks {
		block.DatabaseName = strings.TrimSpace(block.DatabaseName)
		allowed, err := h.canAccess(ctx, userID, block.DBConnectionID)
		if err != nil {
			return input, sources, blockPreviewError(500, "scope_check_failed", "database scope check failed", block.Position)
		}
		if !allowed {
			return input, sources, blockPreviewError(403, "connection_scope_revoked", "access to this connection is not allowed", block.Position)
		}
		connection, err := h.getConnection(ctx, block.DBConnectionID)
		if err != nil {
			return input, sources, blockPreviewError(500, "connection_load_failed", "load database connection failed", block.Position)
		}
		if connection == nil {
			return input, sources, blockPreviewError(422, "invalid_change_plan", "database connection not found", block.Position)
		}
		dialect := sqlparse.DialectFromDBType(connection.DBType)
		if dialect == sqlparse.DialectGeneric {
			return input, sources, blockPreviewError(422, "unsupported_change_plan_ticket_type", "change plans only support mysql and postgres", block.Position)
		}
		parsed, err := sqlparse.ParseSQL(dialect, block.SQLContent)
		if err != nil || len(parsed.Statements) == 0 {
			return input, sources, blockPreviewError(422, "mixed_or_unknown_statement", changePlanParseErrorMessage(err), block.Position)
		}
		statementCount += len(parsed.Statements)
		if statementCount > changePlanMaxItems*100 {
			return input, sources, blockPreviewError(422, "change_plan_limit_exceeded", "change plan exceeds statement limit", block.Position)
		}
		statementLines := changePlanStatementStartLines(block.SQLContent, parsed.Statements)
		for statementIndex, statement := range parsed.Statements {
			source := changePlanPreviewSource{blockPosition: block.Position, statementSeq: statement.Seq, startLine: statementLines[statementIndex]}
			rawSQL := strings.TrimSpace(statement.RawSQL)
			ticketType := model.TicketTypeDDL
			if sqlpolicy.CheckTicketStatementKinds(ticketType, []sqlparse.ParsedStatement{statement}) != nil {
				ticketType = model.TicketTypeDML
				if sqlpolicy.CheckTicketStatementKinds(ticketType, []sqlparse.ParsedStatement{statement}) != nil {
					return input, sources, blockPreviewError(422, "mixed_or_unknown_statement", "SQL contains a non-DDL/DML statement", block.Position)
				}
			}
			if len(input.Stages) > 0 {
				lastItem := &input.Stages[len(input.Stages)-1].Items[0]
				if lastItem.TicketType == ticketType && lastItem.DBConnectionID == block.DBConnectionID && lastItem.DatabaseName == block.DatabaseName {
					separator := ";\n"
					if strings.HasSuffix(strings.TrimSpace(lastItem.SQLContent), ";") {
						separator = "\n"
					}
					lastItem.SQLContent += separator + rawSQL
					sources[input.Stages[len(input.Stages)-1].Position] = append(sources[input.Stages[len(input.Stages)-1].Position], source)
					continue
				}
			}
			position := uint(len(input.Stages) + 1)
			input.Stages = append(input.Stages, repository.ChangePlanStageInput{Position: position, Name: fmt.Sprintf("Stage %d - %s", position, strings.ToUpper(string(ticketType))), Items: []repository.ChangePlanItemInput{{Position: 1, TicketType: ticketType, DBConnectionID: block.DBConnectionID, DatabaseName: block.DatabaseName, Title: fmt.Sprintf("Stage %d", position), SQLContent: rawSQL}}})
			sources[position] = append(sources[position], source)
		}
	}
	return input, sources, nil
}

func (h *ChangePlanHandler) buildPreview(ctx context.Context, userID uint64, input repository.ChangePlanCreateInput) (*changePlanPreviewResult, *changePlanPreviewError) {
	return h.buildPreviewWithSources(ctx, userID, input, nil, nil)
}

// changePlanItemKey names an item by its stage and item position.
type changePlanItemKey struct{ stage, item uint }

// buildRunningPlanPreview re-checks a submitted plan. The MySQL statements of the applied items are left out
// of the prospective review: they are already in the real schema, and applying them to a copy of it again
// fails (duplicate column, duplicate key). Static review and the preview hash still cover every item.
func (h *ChangePlanHandler) buildRunningPlanPreview(ctx context.Context, userID uint64, input repository.ChangePlanCreateInput, applied map[changePlanItemKey]bool) (*changePlanPreviewResult, *changePlanPreviewError) {
	return h.buildPreviewWithSources(ctx, userID, input, nil, applied)
}

type changePlanPreviewLocator struct {
	stage, item, statement int
	source                 changePlanPreviewSource
}

func (h *ChangePlanHandler) buildPreviewWithSources(ctx context.Context, userID uint64, input repository.ChangePlanCreateInput, sources changePlanPreviewSources, applied map[changePlanItemKey]bool) (*changePlanPreviewResult, *changePlanPreviewError) {
	if code, message := validateChangePlanInput(input); code != "" {
		return nil, previewError(422, code, message)
	}
	input.Title = strings.TrimSpace(input.Title)
	input.Description = strings.TrimSpace(input.Description)
	input.PreviewHash = ""
	result := &changePlanPreviewResult{Title: input.Title, Description: input.Description, Stages: make([]changePlanPreviewStage, 0, len(input.Stages)), FullReviewStatus: "deferred"}
	canonicalStages := make([]repository.ChangePlanStageInput, 0, len(input.Stages))
	// Each item is reviewed with the rules of its own database type.
	ruleMaps := map[string]map[string]bool{}
	ruleSeverities := map[string]map[string]string{}
	reviewConfig := make([]struct {
		Engine    string `json:"engine"`
		Name      string `json:"name"`
		Severity  string `json:"severity"`
		Threshold *int64 `json:"threshold,omitempty"`
	}, 0)
	ruleConfig := newReviewRuleConfig(nil)
	if h.listRules != nil {
		rules, err := h.listRules(ctx)
		if err != nil {
			return nil, previewError(500, "sql_review_rule_load_failed", "load SQL review rules failed")
		}
		mysqlRules := make([]model.SQLReviewRule, 0, len(rules))
		for _, rule := range rules {
			engine := rule.Engine
			if engine == "" {
				engine = model.SQLReviewEngineMySQL
			}
			if engine == model.SQLReviewEngineMySQL {
				mysqlRules = append(mysqlRules, rule)
			}
			if rule.Enabled {
				if ruleMaps[engine] == nil {
					ruleMaps[engine] = map[string]bool{}
					ruleSeverities[engine] = map[string]string{}
				}
				ruleMaps[engine][rule.RuleName] = true
				ruleSeverities[engine][rule.RuleName] = rule.Severity
				reviewConfig = append(reviewConfig, struct {
					Engine    string `json:"engine"`
					Name      string `json:"name"`
					Severity  string `json:"severity"`
					Threshold *int64 `json:"threshold,omitempty"`
				}{engine, rule.RuleName, rule.Severity, rule.Threshold})
			}
		}
		ruleConfig = newReviewRuleConfig(mysqlRules)
	}
	sort.Slice(reviewConfig, func(i, j int) bool {
		if reviewConfig[i].Engine != reviewConfig[j].Engine {
			return reviewConfig[i].Engine < reviewConfig[j].Engine
		}
		return reviewConfig[i].Name < reviewConfig[j].Name
	})
	statementCount := 0
	mysqlInputs := make([]changePlanReviewStatement, 0)
	mysqlLocators := make([]changePlanPreviewLocator, 0)
	hasNonMySQLStatements := false
	for stageIndex := range input.Stages {
		stage := &input.Stages[stageIndex]
		stage.Name = strings.TrimSpace(stage.Name)
		previewStage := changePlanPreviewStage{Position: stage.Position, Name: stage.Name, Items: make([]changePlanPreviewItem, 0, len(stage.Items))}
		canonicalStage := repository.ChangePlanStageInput{Position: stage.Position, Name: stage.Name, Items: make([]repository.ChangePlanItemInput, 0, len(stage.Items))}
		for itemIndex := range stage.Items {
			item := &stage.Items[itemIndex]
			item.DatabaseName = strings.TrimSpace(item.DatabaseName)
			item.Title = strings.TrimSpace(item.Title)
			item.Description = strings.TrimSpace(item.Description)
			allowed, err := h.canAccess(ctx, userID, item.DBConnectionID)
			if err != nil {
				return nil, previewError(500, "scope_check_failed", "database scope check failed")
			}
			if !allowed {
				return nil, previewError(403, "connection_scope_revoked", "access to this connection is not allowed")
			}
			connection, err := h.getConnection(ctx, item.DBConnectionID)
			if err != nil {
				return nil, previewError(500, "connection_load_failed", "load database connection failed")
			}
			if connection == nil {
				return nil, previewError(422, "invalid_change_plan", "database connection not found")
			}
			dialect := sqlparse.DialectFromDBType(connection.DBType)
			if dialect == sqlparse.DialectGeneric {
				return nil, previewError(422, "unsupported_change_plan_ticket_type", "change plans only support mysql and postgres")
			}
			parsed, err := sqlparse.ParseSQL(dialect, item.SQLContent)
			if err != nil || len(parsed.Statements) == 0 {
				return nil, previewError(422, "mixed_or_unknown_statement", changePlanParseErrorMessage(err))
			}
			if err := sqlpolicy.CheckTicketStatementKinds(item.TicketType, parsed.Statements); err != nil {
				return nil, previewError(422, "mixed_or_unknown_statement", err.Error())
			}
			engine := reviewRuleEngineForDialect(dialect)
			staticResults := buildStaticValidationItems(parsed.Statements, ruleMaps[engine], ruleSeverities[engine])
			if dialect == sqlparse.DialectPostgres && item.TicketType == model.TicketTypeDDL {
				staticResults = append(staticResults, buildPostgresDropDatabaseItems(parsed.Statements, item.DatabaseName)...)
			}
			statementCount += len(parsed.Statements)
			if len(parsed.Statements) > 100 {
				return nil, previewError(422, "change_plan_limit_exceeded", "change plan item exceeds statement limit")
			}
			statements := make([]changePlanPreviewStatement, 0, len(parsed.Statements))
			normalized := make([]string, 0, len(parsed.Statements))
			for statementIndex, statement := range parsed.Statements {
				for _, target := range reviewTableTargetsForStatement(dialect, statement, item.DatabaseName) {
					if dialect == sqlparse.DialectMySQL && !strings.EqualFold(target.database, item.DatabaseName) {
						return nil, previewError(422, "invalid_change_plan", "SQL target database differs from item database")
					}
				}
				normalizedSQL := strings.TrimSpace(statement.NormalizedSQL)
				normalized = append(normalized, normalizedSQL)
				status := "pass"
				var message *string
				var issues model.ReviewIssues
				if statementIndex < len(staticResults) && staticResults[statementIndex].Status != "pass" {
					status = staticResults[statementIndex].Status
					message = staticResults[statementIndex].Message
					issues = staticResults[statementIndex].Issues
					if status == "error" {
						result.FullReviewStatus = "failed"
					}
				}
				statements = append(statements, changePlanPreviewStatement{Seq: statement.Seq, Kind: statement.Kind, RawSQL: strings.TrimSpace(statement.RawSQL), NormalizedSQL: normalizedSQL, Status: status, Message: message, Issues: issues})
				if dialect == sqlparse.DialectMySQL && !applied[changePlanItemKey{stage.Position, item.Position}] {
					source := changePlanPreviewSource{blockPosition: stage.Position, statementSeq: statement.Seq, startLine: 1}
					if positions := sources[stage.Position]; statementIndex < len(positions) {
						source = positions[statementIndex]
					}
					mysqlInputs = append(mysqlInputs, changePlanReviewStatement{ConnectionID: item.DBConnectionID, DatabaseName: item.DatabaseName, Statement: statement})
					mysqlLocators = append(mysqlLocators, changePlanPreviewLocator{stage: stageIndex, item: itemIndex, statement: statementIndex, source: source})
				} else if dialect != sqlparse.DialectMySQL {
					hasNonMySQLStatements = true
				}
			}
			canonicalItem := *item
			canonicalItem.SQLContent = strings.Join(normalized, ";\n")
			canonicalStage.Items = append(canonicalStage.Items, canonicalItem)
			itemReviewStatus := "deferred"
			for _, statement := range statements {
				if statement.Status == "error" {
					itemReviewStatus = "failed"
					break
				}
			}
			previewStage.Items = append(previewStage.Items, changePlanPreviewItem{ChangePlanItemInput: *item, Statements: statements, FullReviewStatus: itemReviewStatus})
		}
		result.Stages = append(result.Stages, previewStage)
		canonicalStages = append(canonicalStages, canonicalStage)
	}
	if statementCount == 0 {
		return nil, previewError(422, "mixed_or_unknown_statement", "change plan has no SQL statements")
	}
	if len(mysqlInputs) > 0 && h.reviewSQL != nil && h.prospective != nil {
		plans, err := analyzeMySQLChangePlanReview(mysqlInputs)
		if err != nil {
			return nil, previewError(422, "change_plan_dependency_analysis_failed", "change plan SQL dependencies cannot be determined")
		}
		for index, plan := range plans {
			if plan.Mode == changePlanReviewBlocked {
				return nil, blockPreviewError(422, plan.ReasonCode, "change plan contains an unsupported or invalid object dependency", mysqlLocators[index].source.blockPosition)
			}
		}
		// Resolve real-schema table metadata first: prospective review rewrites the statement AST to the shadow schema.
		tablesByInput := make([][]ticketReviewTableMetadata, len(mysqlInputs))
		if h.reviewTables != nil {
			for index, input := range mysqlInputs {
				if plans[index].Mode != changePlanReviewReal || !isChangePlanDML(input.Statement.Kind) {
					tablesByInput[index] = h.reviewTables(ctx, input.ConnectionID, input.DatabaseName, input.Statement)
				}
			}
		}
		prospectiveResults, err := runMySQLProspectiveReview(ctx, mysqlInputs, plans, h.prospective, ruleConfig)
		if err != nil {
			index := 0
			var prospectiveErr *changePlanProspectiveError
			if errors.As(err, &prospectiveErr) && prospectiveErr.StatementIndex >= 0 && prospectiveErr.StatementIndex < len(mysqlLocators) {
				index = prospectiveErr.StatementIndex
			}
			locator := mysqlLocators[index]
			message := formatChangePlanProspectiveError(err, mysqlInputs[index], locator.source)
			return nil, blockPreviewError(422, "prospective_review_failed", message, locator.source.blockPosition)
		}
		if result.FullReviewStatus != "failed" && !hasNonMySQLStatements {
			result.FullReviewStatus = "passed"
		}
		for index, plan := range plans {
			locator := mysqlLocators[index]
			statement := &result.Stages[locator.stage].Items[locator.item].Statements[locator.statement]
			statement.ReviewMode = plan.Mode
			statement.ScanRowsConfidence = plan.ScanRowsConfidence
			statement.ReasonCode = plan.ReasonCode
			if findings := prospectiveResults[index].Findings; len(findings.issues) > 0 {
				statement.Status, statement.Issues = mergeReviewOutcome(statement.Status, statement.Issues, findings.status, findings.issues)
				statement.Message = statement.Issues.Message()
				if statement.Status == "error" {
					result.FullReviewStatus = "failed"
				}
			}
			if prospectiveResults[index].Status == changePlanProspectiveSkipped {
				database := mysqlInputs[index].DatabaseName
				reviewItems := h.reviewSQL(ctx, mysqlInputs[index].ConnectionID, model.TicketTypeDML, mysqlInputs[index].Statement.RawSQL, &database)
				var scanRows int64
				for _, reviewItem := range reviewItems {
					for _, table := range reviewItem.Tables {
						duplicate := false
						for _, existing := range statement.Tables {
							if existing.DatabaseName == table.DatabaseName && existing.SchemaName == table.SchemaName && existing.TableName == table.TableName {
								duplicate = true
								break
							}
						}
						if !duplicate {
							statement.Tables = append(statement.Tables, table)
						}
					}
					if reviewItem.ScanRows > scanRows {
						scanRows = reviewItem.ScanRows
					}
					// Keep every finding of the ordinary review (warnings included), merged the same way as
					// ticket results; lines already reported by the static rules above are not repeated.
					statement.Status, statement.Issues = mergeReviewOutcome(statement.Status, statement.Issues, reviewItem.Status, reviewItemIssues(reviewItem))
					statement.Message = statement.Issues.Message()
				}
				if statement.Status == "error" {
					result.FullReviewStatus = "failed"
				}
				statement.ScanRows = &scanRows
			} else {
				statement.Tables = withLiveTableStats(tablesByInput[index], prospectiveResults[index].Table)
			}
			sqlHash := sha256.Sum256([]byte(mysqlInputs[index].Statement.RawSQL))
			snapshot := model.ChangePlanReviewSnapshot{
				StatementSeq:              locator.statement + 1,
				SourceBlockPosition:       uintPtr(locator.source.blockPosition),
				SourceStatementSeq:        intPtr(locator.source.statementSeq),
				SourceStartLine:           intPtr(locator.source.startLine),
				ReviewedSQLSHA256:         hex.EncodeToString(sqlHash[:]),
				ReviewMode:                string(plan.Mode),
				ReviewStatus:              statement.Status,
				ScanRowsConfidence:        string(plan.ScanRowsConfidence),
				ScanRows:                  statement.ScanRows,
				RequiresExecutionPrecheck: plan.ScanRowsConfidence == changePlanScanRowsUntrusted,
			}
			if plan.ReasonCode != "" {
				snapshot.ReasonCode = stringPtr(plan.ReasonCode)
			}
			snapshot.ResultMessage = statement.Message
			input.Stages[locator.stage].Items[locator.item].ReviewSnapshots = append(input.Stages[locator.stage].Items[locator.item].ReviewSnapshots, snapshot)
		}
		for stageIndex := range result.Stages {
			for itemIndex := range result.Stages[stageIndex].Items {
				status := "passed"
				for _, statement := range result.Stages[stageIndex].Items[itemIndex].Statements {
					if statement.Status == "error" {
						status = "failed"
						break
					}
				}
				result.Stages[stageIndex].Items[itemIndex].FullReviewStatus = status
			}
		}
	}
	canonical, _ := json.Marshal(struct {
		Title        string                            `json:"title"`
		Description  string                            `json:"description"`
		Stages       []repository.ChangePlanStageInput `json:"stages"`
		ReviewConfig any                               `json:"review_config"`
	}{input.Title, input.Description, canonicalStages, reviewConfig})
	sum := sha256.Sum256(canonical)
	result.PreviewHash = hex.EncodeToString(sum[:])
	input.PreviewHash = result.PreviewHash
	result.input = input
	return result, nil
}

func uintPtr(value uint) *uint { return &value }

func intPtr(value int) *int { return &value }

func changePlanInputFromModel(plan *model.ChangePlan) repository.ChangePlanCreateInput {
	input := repository.ChangePlanCreateInput{Title: plan.Title, Description: nullableStringValue(plan.Description), SubmitterID: plan.SubmitterID}
	for _, stage := range plan.Stages {
		stageInput := repository.ChangePlanStageInput{Position: stage.Position, Name: stage.Name}
		for _, item := range stage.Items {
			stageInput.Items = append(stageInput.Items, repository.ChangePlanItemInput{Position: item.Position, TicketType: item.TicketType, DBConnectionID: item.DBConnectionID, DatabaseName: item.DatabaseName, Title: item.Title, Description: nullableStringValue(item.Description), SQLContent: item.SQLContent})
		}
		input.Stages = append(input.Stages, stageInput)
	}
	return input
}

// withLiveTableStats fills rows and size the snapshot lacked with the estimate the DDL rules read from the
// target, so the preview shows the same numbers as the rule message.
func withLiveTableStats(tables []ticketReviewTableMetadata, live *reviewTableMetadata) []ticketReviewTableMetadata {
	if live == nil {
		return tables
	}
	for index := range tables {
		table := &tables[index]
		if !strings.EqualFold(table.DatabaseName, live.databaseName) || !strings.EqualFold(table.TableName, live.tableName) {
			continue
		}
		if table.RowCount == nil {
			table.RowCount = live.rowCount
		}
		if table.DataSizeBytes == nil {
			table.DataSizeBytes = live.dataSizeBytes
		}
	}
	return tables
}

// changePlanParseErrorMessage shows the parser's location (line and column in the block editor) instead
// of a generic message, which left users guessing what to fix.
func changePlanParseErrorMessage(err error) string {
	var syntaxErr *sqlparse.SyntaxError
	if errors.As(err, &syntaxErr) && syntaxErr.Line > 0 {
		return syntaxErr.Error()
	}
	return "SQL contains an invalid or unknown statement"
}
