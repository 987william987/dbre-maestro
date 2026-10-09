package repository

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/timeutil"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
)

type ChangePlanRepo struct{ db *sqlx.DB }

type ChangePlanTicketInput struct {
	ItemID        uint64
	Ticket        model.Ticket
	ReviewResults []model.TicketReviewResult
	Workflow      *model.WorkflowResolution
	InitialStatus model.TicketStatus
}

type ChangePlanListFilter struct {
	OwnerID   *uint64
	PlanNo    string
	Title     string
	Submitter string
	Status    model.ChangePlanStatus
	From      *time.Time
	To        *time.Time
}

var ErrInvalidChangePlan = errors.New("invalid change plan")
var ErrChangePlanTerminalConflict = errors.New("change plan terminal transition conflict")
var ErrChangePlanExecutingChild = errors.New("change plan has an executing child ticket")

type ChangePlanTerminalizeInput struct {
	PlanID              uint64
	TargetStatus        model.ChangePlanStatus
	FailedStagePosition *uint
	FailureItemID       uint64
	StableErrorCode     string
	ErrorSummary        string
}

type ChangePlanTerminalizedTicket struct {
	ID         uint64
	TicketNo   string
	FromStatus model.TicketStatus
	ToStatus   model.TicketStatus
}

type ChangePlanTerminalizeResult struct {
	PlanID         uint64
	PlanNo         string
	TargetStatus   model.ChangePlanStatus
	ChangedTickets []ChangePlanTerminalizedTicket
}

type ChangePlanCreateInput struct {
	Title, Description, PreviewHash string
	SubmitterID                     uint64
	SourceChangePlanID              *uint64
	Stages                          []ChangePlanStageInput
}
type ChangePlanStageInput struct {
	Position uint                  `json:"position"`
	Name     string                `json:"name"`
	Items    []ChangePlanItemInput `json:"items"`
}
type ChangePlanItemInput struct {
	Position        uint                             `json:"position"`
	TicketType      model.TicketType                 `json:"ticket_type"`
	DBConnectionID  uint64                           `json:"db_connection_id"`
	DatabaseName    string                           `json:"database_name"`
	Title           string                           `json:"title"`
	Description     string                           `json:"description"`
	SQLContent      string                           `json:"sql_content"`
	ReviewSnapshots []model.ChangePlanReviewSnapshot `json:"-"`
}

func NewChangePlanRepo(db *sqlx.DB) *ChangePlanRepo { return &ChangePlanRepo{db: db} }

func (r *ChangePlanRepo) Create(ctx context.Context, input ChangePlanCreateInput) (*model.ChangePlan, error) {
	if err := validateChangePlanCreateInput(input); err != nil {
		return nil, err
	}
	tx, err := r.db.BeginTxx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	now := timeutil.NowUTC()
	planNo := fmt.Sprintf("CP-%s-%s", now.Format("20060102-150405000"), uuid.NewString()[:6])
	result, err := tx.ExecContext(ctx, `INSERT INTO change_plans (plan_no,title,description,submitter_id,source_change_plan_id,status,preview_hash,created_at,updated_at) VALUES (?,?,?,?,?,'draft',?,?,?)`, planNo, input.Title, nullableText(input.Description), input.SubmitterID, input.SourceChangePlanID, nullableText(input.PreviewHash), now, now)
	if err != nil {
		return nil, err
	}
	planID, err := result.LastInsertId()
	if err != nil {
		return nil, err
	}
	if err := insertChangePlanStages(ctx, tx, uint64(planID), input.Stages, now); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return r.GetOwnedByID(ctx, uint64(planID), input.SubmitterID)
}

func insertChangePlanStages(ctx context.Context, tx *sqlx.Tx, planID uint64, stages []ChangePlanStageInput, now time.Time) error {
	for _, stage := range stages {
		result, err := tx.ExecContext(ctx, `INSERT INTO change_plan_stages (change_plan_id,position,name,status,created_at,updated_at) VALUES (?,?,?,'waiting',?,?)`, planID, stage.Position, stage.Name, now, now)
		if err != nil {
			return err
		}
		stageID, err := result.LastInsertId()
		if err != nil {
			return err
		}
		for _, item := range stage.Items {
			hash := fmt.Sprintf("%x", sha256.Sum256([]byte(item.SQLContent)))
			snapshotState := model.ChangePlanReviewSnapshotDeferred
			precheckStatus := "not_required"
			if len(item.ReviewSnapshots) > 0 {
				snapshotState = model.ChangePlanReviewSnapshotPersisted
			}
			for _, snapshot := range item.ReviewSnapshots {
				if snapshot.RequiresExecutionPrecheck {
					precheckStatus = "pending"
					break
				}
			}
			itemResult, err := tx.ExecContext(ctx, `INSERT INTO change_plan_items (change_plan_stage_id,position,ticket_type,db_connection_id,database_name,title,description,sql_content,sql_sha256,review_snapshot_state,execution_precheck_status,status,materialization_key,created_at,updated_at) VALUES (?,?,?,?,?,?,?,?,?,?,?,'draft',?,?,?)`, stageID, item.Position, item.TicketType, item.DBConnectionID, item.DatabaseName, item.Title, nullableText(item.Description), item.SQLContent, hash, snapshotState, precheckStatus, uuid.NewString(), now, now)
			if err != nil {
				return err
			}
			itemID, err := itemResult.LastInsertId()
			if err != nil {
				return err
			}
			for _, snapshot := range item.ReviewSnapshots {
				_, err = tx.ExecContext(ctx, `INSERT INTO change_plan_review_snapshots (change_plan_item_id,statement_seq,source_block_position,source_statement_seq,source_start_line,reviewed_sql_sha256,review_mode,review_status,scan_rows_confidence,scan_rows,reason_code,result_message,requires_execution_precheck,reviewed_at) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, itemID, snapshot.StatementSeq, snapshot.SourceBlockPosition, snapshot.SourceStatementSeq, snapshot.SourceStartLine, snapshot.ReviewedSQLSHA256, snapshot.ReviewMode, snapshot.ReviewStatus, snapshot.ScanRowsConfidence, snapshot.ScanRows, snapshot.ReasonCode, snapshot.ResultMessage, snapshot.RequiresExecutionPrecheck, now)
				if err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func validateChangePlanCreateInput(input ChangePlanCreateInput) error {
	if input.Title == "" || len(input.Stages) == 0 {
		return ErrInvalidChangePlan
	}
	for stageIndex, stage := range input.Stages {
		if stage.Position != uint(stageIndex+1) || len(stage.Items) != 1 {
			return ErrInvalidChangePlan
		}
		for itemIndex, item := range stage.Items {
			if item.Position != uint(itemIndex+1) || (item.TicketType != model.TicketTypeDDL && item.TicketType != model.TicketTypeDML) || item.DBConnectionID == 0 || item.DatabaseName == "" || item.Title == "" || item.SQLContent == "" {
				return ErrInvalidChangePlan
			}
			for snapshotIndex, snapshot := range item.ReviewSnapshots {
				validMode := snapshot.ReviewMode == "real" || snapshot.ReviewMode == "prospective"
				validStatus := snapshot.ReviewStatus == "passed" || snapshot.ReviewStatus == "warning" || snapshot.ReviewStatus == "error"
				validConfidence := snapshot.ScanRowsConfidence == "trusted" || snapshot.ScanRowsConfidence == "untrusted" || snapshot.ScanRowsConfidence == "not_applicable"
				if snapshot.StatementSeq != snapshotIndex+1 || len(snapshot.ReviewedSQLSHA256) != 64 || !validMode || !validStatus || !validConfidence || snapshot.RequiresExecutionPrecheck != (snapshot.ScanRowsConfidence == "untrusted") {
					return ErrInvalidChangePlan
				}
			}
		}
	}
	return nil
}

func nullableText(value string) any {
	if value == "" {
		return nil
	}
	return value
}

func (r *ChangePlanRepo) GetOwnedByID(ctx context.Context, id, ownerID uint64) (*model.ChangePlan, error) {
	return r.getVisibleByID(ctx, id, &ownerID)
}

func (r *ChangePlanRepo) GetByID(ctx context.Context, id uint64) (*model.ChangePlan, error) {
	return r.getVisibleByID(ctx, id, nil)
}

func (r *ChangePlanRepo) getVisibleByID(ctx context.Context, id uint64, ownerID *uint64) (*model.ChangePlan, error) {
	var plan model.ChangePlan
	query := `SELECT p.*,u.username AS submitter_name,
		(SELECT source.plan_no FROM change_plans source WHERE source.id=p.source_change_plan_id) AS source_plan_no,
		(SELECT child.id FROM change_plans child WHERE child.source_change_plan_id=p.id ORDER BY child.id DESC LIMIT 1) AS continued_by_plan_id,
		(SELECT child.plan_no FROM change_plans child WHERE child.source_change_plan_id=p.id ORDER BY child.id DESC LIMIT 1) AS continued_by_plan_no
		FROM change_plans p JOIN users u ON u.id=p.submitter_id WHERE p.id=?`
	args := []any{id}
	if ownerID != nil {
		query += ` AND p.submitter_id=?`
		args = append(args, *ownerID)
	}
	if err := r.db.GetContext(ctx, &plan, query, args...); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	stages := []model.ChangePlanStage{}
	if err := r.db.SelectContext(ctx, &stages, `SELECT * FROM change_plan_stages WHERE change_plan_id=? ORDER BY position`, id); err != nil {
		return nil, err
	}
	for i := range stages {
		stages[i].Items = []model.ChangePlanItem{}
		if err := r.db.SelectContext(ctx, &stages[i].Items, `SELECT i.*,c.name AS db_connection_name,t.ticket_no AS child_ticket_no,t.status AS child_ticket_status,
			(SELECT e.error_msg FROM ticket_executions e WHERE e.ticket_id=i.ticket_id AND e.error_msg IS NOT NULL AND e.error_msg<>'' ORDER BY e.seq DESC,e.id DESC LIMIT 1) AS child_ticket_error
			FROM change_plan_items i JOIN db_connections c ON c.id=i.db_connection_id LEFT JOIN tickets t ON t.id=i.ticket_id WHERE i.change_plan_stage_id=? ORDER BY i.position`, stages[i].ID); err != nil {
			return nil, err
		}
		for itemIndex := range stages[i].Items {
			stages[i].Items[itemIndex].ReviewSnapshots = []model.ChangePlanReviewSnapshot{}
			if err := r.db.SelectContext(ctx, &stages[i].Items[itemIndex].ReviewSnapshots, `SELECT * FROM change_plan_review_snapshots WHERE change_plan_item_id=? ORDER BY statement_seq`, stages[i].Items[itemIndex].ID); err != nil {
				return nil, err
			}
		}
	}
	plan.Stages = stages
	relations := []model.ChangePlanRelation{}
	if err := r.db.SelectContext(ctx, &relations, `WITH RECURSIVE ancestors AS (
		SELECT id,source_change_plan_id FROM change_plans WHERE id=?
		UNION ALL
		SELECT p.id,p.source_change_plan_id FROM change_plans p JOIN ancestors a ON a.source_change_plan_id=p.id
	), root AS (
		SELECT id FROM ancestors WHERE source_change_plan_id IS NULL LIMIT 1
	), family AS (
		SELECT p.id,p.plan_no,p.title,p.status,p.source_change_plan_id,0 AS depth FROM change_plans p JOIN root ON root.id=p.id
		UNION ALL
		SELECT child.id,child.plan_no,child.title,child.status,child.source_change_plan_id,family.depth+1 FROM change_plans child JOIN family ON child.source_change_plan_id=family.id
	)
	SELECT id,plan_no,title,status,source_change_plan_id,depth FROM family ORDER BY depth,id`, id); err != nil {
		return nil, err
	}
	plan.RelatedPlans = relations
	return &plan, nil
}

func (r *ChangePlanRepo) List(ctx context.Context, filter ChangePlanListFilter, limit, offset uint) ([]model.ChangePlan, uint64, error) {
	where, args := ` WHERE 1=1`, []any{}
	if filter.OwnerID != nil {
		where += ` AND p.submitter_id=?`
		args = append(args, *filter.OwnerID)
	}
	if value := strings.TrimSpace(filter.PlanNo); value != "" {
		where += ` AND p.plan_no LIKE ?`
		args = append(args, "%"+value+"%")
	}
	if value := strings.TrimSpace(filter.Title); value != "" {
		where += ` AND p.title LIKE ?`
		args = append(args, "%"+value+"%")
	}
	if value := strings.TrimSpace(filter.Submitter); value != "" {
		where += ` AND u.username LIKE ?`
		args = append(args, "%"+value+"%")
	}
	if filter.Status != "" {
		where += ` AND p.status=?`
		args = append(args, filter.Status)
	}
	if filter.From != nil {
		where += ` AND p.created_at>=?`
		args = append(args, *filter.From)
	}
	if filter.To != nil {
		where += ` AND p.created_at<=?`
		args = append(args, *filter.To)
	}
	var total uint64
	base := ` FROM change_plans p JOIN users u ON u.id=p.submitter_id` + where
	if err := r.db.GetContext(ctx, &total, `SELECT COUNT(*)`+base, args...); err != nil {
		return nil, 0, err
	}
	plans := []model.ChangePlan{}
	listArgs := append(append([]any{}, args...), limit, offset)
	err := r.db.SelectContext(ctx, &plans, `SELECT p.*,u.username AS submitter_name`+base+` ORDER BY p.created_at DESC,p.id DESC LIMIT ? OFFSET ?`, listArgs...)
	return plans, total, err
}

func (r *ChangePlanRepo) UpdateDraft(ctx context.Context, id, ownerID uint64, input ChangePlanCreateInput) (bool, error) {
	if err := validateChangePlanCreateInput(input); err != nil {
		return false, err
	}
	tx, err := r.db.BeginTxx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	now := timeutil.NowUTC()
	changed, err := execChanged(tx.ExecContext(ctx, `UPDATE change_plans SET title=?,description=?,preview_hash=?,updated_at=? WHERE id=? AND submitter_id=? AND status='draft'`, input.Title, nullableText(input.Description), nullableText(input.PreviewHash), now, id, ownerID))
	if err != nil || !changed {
		return changed, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM change_plan_stages WHERE change_plan_id=?`, id); err != nil {
		return false, err
	}
	if err := insertChangePlanStages(ctx, tx, id, input.Stages, now); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

func (r *ChangePlanRepo) Submit(ctx context.Context, id, ownerID uint64, previewHash string) (bool, error) {
	now := timeutil.NowUTC()
	tx, err := r.db.BeginTxx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	changed, err := execChanged(tx.ExecContext(ctx, `UPDATE change_plans SET status='active',current_stage_position=1,submitted_at=?,updated_at=? WHERE id=? AND submitter_id=? AND status='draft' AND preview_hash=?`, now, now, id, ownerID, previewHash))
	if err != nil || !changed {
		return changed, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE change_plan_stages SET status=CASE WHEN position=1 THEN 'active' ELSE 'waiting' END,updated_at=? WHERE change_plan_id=?`, now, id); err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE change_plan_items i JOIN change_plan_stages s ON s.id=i.change_plan_stage_id SET i.status='waiting_dependency',i.updated_at=? WHERE s.change_plan_id=? AND i.status='draft'`, now, id); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

func (r *ChangePlanRepo) SubmitWithTickets(ctx context.Context, id, ownerID uint64, previewHash string, inputs []ChangePlanTicketInput) (bool, []model.Ticket, error) {
	tx, err := r.db.BeginTxx(ctx, nil)
	if err != nil {
		return false, nil, err
	}
	defer tx.Rollback()
	var status model.ChangePlanStatus
	var storedHash *string
	if err := tx.QueryRowxContext(ctx, `SELECT status,preview_hash FROM change_plans WHERE id=? AND submitter_id=? FOR UPDATE`, id, ownerID).Scan(&status, &storedHash); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil, nil
		}
		return false, nil, err
	}
	if status != model.ChangePlanStatusDraft || storedHash == nil || *storedHash != previewHash {
		return false, nil, nil
	}
	var itemCount int
	if err := tx.GetContext(ctx, &itemCount, `SELECT COUNT(*) FROM change_plan_items i JOIN change_plan_stages s ON s.id=i.change_plan_stage_id WHERE s.change_plan_id=? AND i.status='draft' AND i.ticket_id IS NULL`, id); err != nil {
		return false, nil, err
	}
	if itemCount != len(inputs) {
		return false, nil, fmt.Errorf("change plan ticket input count mismatch")
	}
	now := timeutil.NowUTC()
	created := make([]model.Ticket, 0, len(inputs))
	for _, input := range inputs {
		ticketNo, err := generateTicketNo()
		if err != nil {
			return false, nil, err
		}
		t := input.Ticket
		var reviewerID, reviewComment, approvedAt, pendingExecutionAt any
		switch input.InitialStatus {
		case model.TicketStatusPendingExecution:
			reviewerID, reviewComment, approvedAt, pendingExecutionAt = t.SubmitterID, "Auto-approved because workflow rule approval is disabled.", now, now
		case model.TicketStatusNeedsAdminAttention:
			reviewComment = "Workflow resolution failed."
			if input.Workflow != nil && input.Workflow.ErrorMessage != "" {
				reviewComment = input.Workflow.ErrorMessage
			}
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO tickets (ticket_no,title,description,sql_content,ticket_type,contains_sensitive,db_connection_id,database_name,schema_name,status,submitter_id,source_change_plan_item_id,reviewer_id,review_comment,approved_at,pending_execution_at,created_at,updated_at) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, ticketNo, t.Title, t.Description, t.SQLContent, t.TicketType, t.ContainsSensitive, t.DBConnectionID, t.DatabaseName, t.SchemaName, input.InitialStatus, t.SubmitterID, input.ItemID, reviewerID, reviewComment, approvedAt, pendingExecutionAt, now, now)
		if err != nil {
			return false, nil, err
		}
		ticketID, err := res.LastInsertId()
		if err != nil {
			return false, nil, err
		}
		for _, review := range input.ReviewResults {
			if _, err := tx.ExecContext(ctx, `INSERT INTO ticket_review_results (ticket_id,seq,sql_stmt,phase,validation_stage,statement_kind,object_type,tables_json,validation_method,scan_rows,status,message,created_at) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`, ticketID, review.Seq, review.SQLStmt, review.Phase, review.ValidationStage, review.StatementKind, review.ObjectType, review.Tables, review.ValidationMethod, review.ScanRows, review.Status, review.Message, now); err != nil {
				return false, nil, err
			}
		}
		if err := insertChangePlanWorkflowSnapshot(ctx, tx, uint64(ticketID), input.Workflow, now); err != nil {
			return false, nil, err
		}
		linked, err := execChanged(tx.ExecContext(ctx, `UPDATE change_plan_items i JOIN change_plan_stages s ON s.id=i.change_plan_stage_id SET i.ticket_id=?,i.status='ticket_created',i.updated_at=? WHERE i.id=? AND s.change_plan_id=? AND i.status='draft' AND i.ticket_id IS NULL`, ticketID, now, input.ItemID, id))
		if err != nil || !linked {
			if err == nil {
				err = fmt.Errorf("change plan item changed concurrently")
			}
			return false, nil, err
		}
		t.ID = uint64(ticketID)
		t.TicketNo = ticketNo
		t.Status = input.InitialStatus
		t.SourceChangePlanItemID = &input.ItemID
		t.CreatedAt = now
		t.UpdatedAt = now
		created = append(created, t)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE change_plan_stages SET status=CASE WHEN position=1 THEN 'active' ELSE 'waiting' END,updated_at=? WHERE change_plan_id=?`, now, id); err != nil {
		return false, nil, err
	}
	changed, err := execChanged(tx.ExecContext(ctx, `UPDATE change_plans SET status='active',current_stage_position=1,submitted_at=?,updated_at=? WHERE id=? AND submitter_id=? AND status='draft' AND preview_hash=?`, now, now, id, ownerID, previewHash))
	if err != nil || !changed {
		return false, nil, err
	}
	if err := tx.Commit(); err != nil {
		return false, nil, err
	}
	return true, created, nil
}

func insertChangePlanWorkflowSnapshot(ctx context.Context, tx *sqlx.Tx, ticketID uint64, resolution *model.WorkflowResolution, now time.Time) error {
	if resolution == nil {
		resolution = &model.WorkflowResolution{}
	}
	approval, err := json.Marshal(resolution.ApprovalUserIDs)
	if err != nil {
		return err
	}
	executors, err := json.Marshal(resolution.ExecutorUserIDs)
	if err != nil {
		return err
	}
	admins, err := json.Marshal(resolution.AdminUserIDs)
	if err != nil {
		return err
	}
	trace, err := json.Marshal(resolution)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO ticket_workflow_snapshots (ticket_id,workflow_rule_id,workflow_rule_name,approval_enabled,execution_mode,approval_user_ids,executor_user_ids,admin_user_ids,error_code,error_message,resolution_trace,resolved_at,created_at,updated_at) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, ticketID, resolution.RuleID, resolution.RuleName, resolution.ApprovalEnabled, normalizeWorkflowExecutionMode(resolution.ExecutionMode), string(approval), string(executors), string(admins), resolution.ErrorCode, resolution.ErrorMessage, string(trace), now, now, now)
	return err
}

func (r *ChangePlanRepo) ListActive(ctx context.Context, limit uint) ([]model.ChangePlan, error) {
	plans := []model.ChangePlan{}
	if err := r.db.SelectContext(ctx, &plans, `SELECT * FROM change_plans WHERE status IN ('active','blocked') ORDER BY submitted_at,id LIMIT ?`, limit); err != nil {
		return nil, err
	}
	for i := range plans {
		loaded, err := r.getByID(ctx, plans[i].ID)
		if err != nil {
			return nil, err
		}
		if loaded != nil {
			plans[i] = *loaded
		}
	}
	return plans, nil
}

func (r *ChangePlanRepo) ResumeBlocked(ctx context.Context, planID, stageID uint64) (bool, error) {
	tx, err := r.db.BeginTxx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	resumed, err := execChanged(tx.ExecContext(ctx, `UPDATE change_plans SET status='active',stable_error_code=NULL,error_summary=NULL,updated_at=? WHERE id=? AND status='blocked'`, timeutil.NowUTC(), planID))
	if err != nil || !resumed {
		return resumed, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE change_plan_stages SET status='active',updated_at=? WHERE id=? AND change_plan_id=? AND status='blocked'`, timeutil.NowUTC(), stageID, planID); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

// RetryNeedsAdminAttention is the lifecycle transition used by the future
// administrator retry endpoint. It intentionally does not accept legacy blocked plans.
func (r *ChangePlanRepo) RetryNeedsAdminAttention(ctx context.Context, planID, stageID uint64) (bool, error) {
	tx, err := r.db.BeginTxx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	now := timeutil.NowUTC()
	retried, err := execChanged(tx.ExecContext(ctx, `UPDATE change_plans SET status='active',stable_error_code=NULL,error_summary=NULL,updated_at=? WHERE id=? AND status='needs_admin_attention'`, now, planID))
	if err != nil || !retried {
		return retried, err
	}
	stageChanged, err := execChanged(tx.ExecContext(ctx, `UPDATE change_plan_stages SET status='active',updated_at=? WHERE id=? AND change_plan_id=? AND status='needs_admin_attention'`, now, stageID, planID))
	if err != nil {
		return false, err
	}
	if !stageChanged {
		return false, nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE change_plan_items SET status=CASE WHEN ticket_id IS NULL THEN 'waiting_dependency' ELSE 'ticket_created' END,stable_error_code=NULL,error_summary=NULL,updated_at=? WHERE change_plan_stage_id=? AND status='blocked'`, now, stageID); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

func (r *ChangePlanRepo) Terminalize(ctx context.Context, input ChangePlanTerminalizeInput) (*ChangePlanTerminalizeResult, error) {
	if input.PlanID == 0 || (input.TargetStatus != model.ChangePlanStatusFailed && input.TargetStatus != model.ChangePlanStatusWithdrawn) {
		return nil, ErrInvalidChangePlan
	}
	tx, err := r.db.BeginTxx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	result, err := terminalizeChangePlanTx(ctx, tx, input)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return result, nil
}

func terminalizeChangePlanTx(ctx context.Context, tx *sqlx.Tx, input ChangePlanTerminalizeInput) (*ChangePlanTerminalizeResult, error) {
	var plan struct {
		ID     uint64                 `db:"id"`
		PlanNo string                 `db:"plan_no"`
		Status model.ChangePlanStatus `db:"status"`
	}
	if err := tx.GetContext(ctx, &plan, `SELECT id,plan_no,status FROM change_plans WHERE id=? FOR UPDATE`, input.PlanID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrChangePlanTerminalConflict
		}
		return nil, err
	}
	if plan.Status == input.TargetStatus {
		return &ChangePlanTerminalizeResult{PlanID: plan.ID, PlanNo: plan.PlanNo, TargetStatus: input.TargetStatus}, nil
	}
	if plan.Status == model.ChangePlanStatusCompleted || plan.Status == model.ChangePlanStatusFailed || plan.Status == model.ChangePlanStatusWithdrawn || plan.Status == model.ChangePlanStatusCancelled {
		return nil, ErrChangePlanTerminalConflict
	}
	if input.TargetStatus == model.ChangePlanStatusFailed && plan.Status == model.ChangePlanStatusDraft {
		return nil, ErrChangePlanTerminalConflict
	}
	type childRow struct {
		ID       uint64             `db:"id"`
		TicketNo string             `db:"ticket_no"`
		Status   model.TicketStatus `db:"status"`
	}
	children := []childRow{}
	if err := tx.SelectContext(ctx, &children, `SELECT t.id,t.ticket_no,t.status FROM tickets t JOIN change_plan_items i ON i.id=t.source_change_plan_item_id JOIN change_plan_stages s ON s.id=i.change_plan_stage_id WHERE s.change_plan_id=? ORDER BY s.position,i.position FOR UPDATE`, input.PlanID); err != nil {
		return nil, err
	}
	if input.TargetStatus == model.ChangePlanStatusWithdrawn {
		for _, child := range children {
			if child.Status == model.TicketStatusExecuting {
				return nil, ErrChangePlanExecutingChild
			}
		}
	}
	now := timeutil.NowUTC()
	result := &ChangePlanTerminalizeResult{PlanID: plan.ID, PlanNo: plan.PlanNo, TargetStatus: input.TargetStatus, ChangedTickets: []ChangePlanTerminalizedTicket{}}
	if input.TargetStatus == model.ChangePlanStatusFailed && input.FailureItemID != 0 {
		if _, err := tx.ExecContext(ctx, `UPDATE change_plan_items i JOIN change_plan_stages s ON s.id=i.change_plan_stage_id SET i.status='review_failed',i.stable_error_code=?,i.error_summary=?,i.updated_at=? WHERE i.id=? AND s.change_plan_id=? AND i.status IN ('draft','waiting_dependency','reviewing','materializing','ticket_created','blocked')`, nullableText(input.StableErrorCode), nullableText(input.ErrorSummary), now, input.FailureItemID, input.PlanID); err != nil {
			return nil, err
		}
	}
	for _, child := range children {
		to := model.TicketStatus("")
		switch child.Status {
		case model.TicketStatusPendingReview:
			to = model.TicketStatusWithdrawn
		case model.TicketStatusApproved, model.TicketStatusPendingExecution:
			to = model.TicketStatusRejected
		default:
			continue
		}
		reason := changePlanTerminalReason(plan.PlanNo, input.TargetStatus, input.FailedStagePosition, to)
		query := `UPDATE tickets SET status=?,updated_at=?,review_comment=?`
		args := []any{to, now, reason}
		if to == model.TicketStatusWithdrawn {
			query += `,withdrawn_at=?`
		} else {
			query += `,rejection_reason=?,execution_rejected_at=?`
			args = append(args, reason)
		}
		args = append(args, now, child.ID, child.Status, input.PlanID)
		query += ` WHERE id=? AND status=? AND source_change_plan_item_id IN (SELECT i.id FROM change_plan_items i JOIN change_plan_stages s ON s.id=i.change_plan_stage_id WHERE s.change_plan_id=?)`
		changed, err := execChanged(tx.ExecContext(ctx, query, args...))
		if err != nil {
			return nil, err
		}
		if !changed {
			return nil, ErrChangePlanTerminalConflict
		}
		details, _ := json.Marshal(map[string]any{"change_plan_id": plan.ID, "change_plan_no": plan.PlanNo, "from_status": child.Status, "to_status": to, "reason": reason})
		auditAction := "ticket_withdraw"
		if to == model.TicketStatusRejected {
			auditAction = "ticket_reject"
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO audit_logs (actor_id,actor_name,action_type,resource_type,resource_id,details,created_at) VALUES (NULL,'system',?,'ticket',?,?,?)`, auditAction, child.ID, details, now); err != nil {
			return nil, err
		}
		result.ChangedTickets = append(result.ChangedTickets, ChangePlanTerminalizedTicket{ID: child.ID, TicketNo: child.TicketNo, FromStatus: child.Status, ToStatus: to})
	}
	allowed := "('active','blocked','needs_admin_attention')"
	if input.TargetStatus == model.ChangePlanStatusWithdrawn {
		allowed = "('draft','active','blocked','needs_admin_attention')"
	}
	changed, err := execChanged(tx.ExecContext(ctx, `UPDATE change_plans SET status=?,stable_error_code=?,error_summary=?,updated_at=? WHERE id=? AND status IN `+allowed, input.TargetStatus, nullableText(input.StableErrorCode), nullableText(input.ErrorSummary), now, input.PlanID))
	if err != nil || !changed {
		if err == nil {
			err = ErrChangePlanTerminalConflict
		}
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE change_plan_stages SET status=?,updated_at=? WHERE change_plan_id=? AND status IN ('waiting','active','blocked','needs_admin_attention')`, input.TargetStatus, now, input.PlanID); err != nil {
		return nil, err
	}
	planDetails, _ := json.Marshal(map[string]any{"change_plan_no": plan.PlanNo, "target_status": input.TargetStatus, "failed_stage_position": input.FailedStagePosition})
	if _, err := tx.ExecContext(ctx, `INSERT INTO audit_logs (actor_id,actor_name,action_type,resource_type,resource_id,details,created_at) VALUES (NULL,'system',?,'change_plan',?,?,?)`, "change_plan_"+string(input.TargetStatus), input.PlanID, planDetails, now); err != nil {
		return nil, err
	}
	return result, nil
}

func (r *ChangePlanRepo) MarkNeedsAdminAttention(ctx context.Context, planID, stageID, itemID uint64, code, summary string) error {
	tx, err := r.db.BeginTxx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := timeutil.NowUTC()
	if itemID != 0 {
		if _, err := tx.ExecContext(ctx, `UPDATE change_plan_items i JOIN change_plan_stages s ON s.id=i.change_plan_stage_id SET i.status='blocked',i.stable_error_code=?,i.error_summary=?,i.updated_at=? WHERE i.id=? AND s.change_plan_id=? AND i.status IN ('draft','waiting_dependency','reviewing','materializing','ticket_created','review_failed','blocked')`, code, summary, now, itemID, planID); err != nil {
			return err
		}
	}
	if stageID != 0 {
		stageChanged, err := execChanged(tx.ExecContext(ctx, `UPDATE change_plan_stages SET status='needs_admin_attention',updated_at=? WHERE id=? AND change_plan_id=? AND status IN ('active','blocked')`, now, stageID, planID))
		if err != nil || !stageChanged {
			if err == nil {
				err = ErrChangePlanTerminalConflict
			}
			return err
		}
	}
	planChanged, err := execChanged(tx.ExecContext(ctx, `UPDATE change_plans SET status='needs_admin_attention',stable_error_code=?,error_summary=?,updated_at=? WHERE id=? AND status IN ('active','blocked')`, code, summary, now, planID))
	if err != nil || !planChanged {
		if err == nil {
			err = ErrChangePlanTerminalConflict
		}
		return err
	}
	details, _ := json.Marshal(map[string]any{"stable_error_code": code, "error_summary": summary})
	if _, err := tx.ExecContext(ctx, `INSERT INTO audit_logs (actor_id,actor_name,action_type,resource_type,resource_id,details,created_at) VALUES (NULL,'system','change_plan_needs_admin_attention','change_plan',?,?,?)`, planID, details, now); err != nil {
		return err
	}
	return tx.Commit()
}

func changePlanTerminalReason(planNo string, target model.ChangePlanStatus, stage *uint, ticketStatus model.TicketStatus) string {
	action := "withdrawn"
	if ticketStatus == model.TicketStatusRejected {
		action = "rejected"
	}
	if target == model.ChangePlanStatusFailed && stage != nil {
		return fmt.Sprintf("Automatically %s because Change Plan %s failed at Stage %d.", action, planNo, *stage)
	}
	return fmt.Sprintf("Automatically %s because Change Plan %s was %s.", action, planNo, target)
}

func (r *ChangePlanRepo) getByID(ctx context.Context, id uint64) (*model.ChangePlan, error) {
	var ownerID uint64
	if err := r.db.GetContext(ctx, &ownerID, `SELECT submitter_id FROM change_plans WHERE id=?`, id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return r.GetOwnedByID(ctx, id, ownerID)
}

func (r *ChangePlanRepo) ClaimItem(ctx context.Context, planID, stageID, itemID uint64, stagePosition uint) (bool, error) {
	return execChanged(r.db.ExecContext(ctx, `UPDATE change_plan_items i JOIN change_plan_stages s ON s.id=i.change_plan_stage_id JOIN change_plans p ON p.id=s.change_plan_id SET i.status='materializing',i.updated_at=? WHERE i.id=? AND s.id=? AND p.id=? AND s.position=? AND p.current_stage_position=? AND p.status='active' AND s.status='active' AND i.status='waiting_dependency' AND i.ticket_id IS NULL`, timeutil.NowUTC(), itemID, stageID, planID, stagePosition, stagePosition))
}

func (r *ChangePlanRepo) RecoverMaterializing(ctx context.Context) error {
	_, err := r.db.ExecContext(ctx, `UPDATE change_plan_items i LEFT JOIN tickets t ON t.source_change_plan_item_id=i.id SET i.status=CASE WHEN t.id IS NULL THEN 'waiting_dependency' ELSE 'ticket_created' END,i.ticket_id=COALESCE(i.ticket_id,t.id),i.updated_at=? WHERE i.status IN ('reviewing','materializing')`, timeutil.NowUTC())
	return err
}

func (r *ChangePlanRepo) Block(ctx context.Context, planID, stageID, itemID uint64, code, summary string) error {
	tx, err := r.db.BeginTxx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := timeutil.NowUTC()
	if itemID != 0 {
		if _, err := tx.ExecContext(ctx, `UPDATE change_plan_items SET status='review_failed',stable_error_code=?,error_summary=?,updated_at=? WHERE id=? AND status IN ('waiting_dependency','reviewing','materializing')`, code, summary, now, itemID); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE change_plan_stages SET status='blocked',updated_at=? WHERE id=? AND change_plan_id=? AND status='active'`, now, stageID, planID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE change_plans SET status='blocked',stable_error_code=?,error_summary=?,updated_at=? WHERE id=? AND status='active'`, code, summary, now, planID); err != nil {
		return err
	}
	return tx.Commit()
}

func (r *ChangePlanRepo) CompleteStage(ctx context.Context, planID, stageID uint64, position uint, hasNext bool) error {
	tx, err := r.db.BeginTxx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := timeutil.NowUTC()
	completed, err := execChanged(tx.ExecContext(ctx, `UPDATE change_plan_stages SET status='completed',updated_at=? WHERE id=? AND change_plan_id=? AND position=? AND status='active'`, now, stageID, planID, position))
	if err != nil {
		return err
	}
	if !completed {
		return fmt.Errorf("change plan stage is no longer active")
	}
	if hasNext {
		if _, err := tx.ExecContext(ctx, `UPDATE change_plan_stages SET status='active',updated_at=? WHERE change_plan_id=? AND position=? AND status='waiting'`, now, planID, position+1); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE change_plans SET current_stage_position=?,updated_at=? WHERE id=? AND status='active' AND current_stage_position=?`, position+1, now, planID, position); err != nil {
			return err
		}
	} else {
		if _, err := tx.ExecContext(ctx, `UPDATE change_plans SET status='completed',completed_at=?,updated_at=? WHERE id=? AND status='active' AND current_stage_position=?`, now, now, planID, position); err != nil {
			return err
		}
	}
	return tx.Commit()
}
