package handler

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"testing"

	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/repository"
)

func coordinatorPlan(itemStatuses ...model.ChangePlanItemStatus) *model.ChangePlan {
	hash := "plan-hash"
	position := uint(1)
	items := make([]model.ChangePlanItem, 0, len(itemStatuses))
	for index, status := range itemStatuses {
		sql := fmt.Sprintf("CREATE TABLE t%d(id INT)", index+1)
		items = append(items, model.ChangePlanItem{ID: uint64(index + 10), ChangePlanStageID: 2, Position: uint(index + 1), TicketType: model.TicketTypeDDL, DBConnectionID: 3, DatabaseName: "app", Title: "change", SQLContent: sql, SQLSHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(sql))), Status: status})
	}
	return &model.ChangePlan{ID: 1, SubmitterID: 7, Status: model.ChangePlanStatusActive, CurrentStagePosition: &position, PreviewHash: &hash, Stages: []model.ChangePlanStage{{ID: 2, ChangePlanID: 1, Position: 1, Status: model.ChangePlanStageStatusActive, Items: items}}}
}

func baseCoordinator() *ChangePlanCoordinator {
	c := &ChangePlanCoordinator{
		getUser: func(context.Context, uint64) (*model.User, error) {
			return &model.User{ID: 7, Username: "owner", IsActive: true}, nil
		},
		getPermissions: func(context.Context, uint64) ([]string, error) { return []string{"tickets.apply"}, nil },
		buildPreview: func(context.Context, uint64, repository.ChangePlanCreateInput) (*changePlanPreviewResult, *changePlanPreviewError) {
			return &changePlanPreviewResult{PreviewHash: "plan-hash"}, nil
		},
		getTicket:     func(context.Context, uint64) (*model.Ticket, error) { return nil, nil },
		claim:         func(context.Context, uint64, uint64, uint64, uint) (bool, error) { return true, nil },
		blockPlan:     func(context.Context, uint64, uint64, uint64, string, string) error { return nil },
		completeStage: func(context.Context, uint64, uint64, uint, bool) error { return nil },
		resumeBlocked: func(context.Context, uint64, uint64) (bool, error) { return true, nil },
	}
	c.needsAttention = func(ctx context.Context, planID, stageID, itemID uint64, code, summary string) error {
		return c.blockPlan(ctx, planID, stageID, itemID, code, summary)
	}
	c.terminalize = func(ctx context.Context, input repository.ChangePlanTerminalizeInput) (*repository.ChangePlanTerminalizeResult, error) {
		if err := c.blockPlan(ctx, input.PlanID, 0, input.FailureItemID, input.StableErrorCode, input.ErrorSummary); err != nil {
			return nil, err
		}
		return &repository.ChangePlanTerminalizeResult{PlanID: input.PlanID, TargetStatus: input.TargetStatus}, nil
	}
	return c
}

func TestChangePlanCoordinatorMaterializesEveryIndependentItemInCurrentStage(t *testing.T) {
	c := baseCoordinator()
	created := []uint64{}
	c.createTicket = func(_ context.Context, command createDDLOrDMLTicketCommand) (*createDDLOrDMLTicketResult, error) {
		created = append(created, *command.SourceChangePlanItemID)
		return &createDDLOrDMLTicketResult{}, nil
	}
	c.reconcile(context.Background(), coordinatorPlan(model.ChangePlanItemStatusWaitingDependency, model.ChangePlanItemStatusWaitingDependency))
	if len(created) != 2 || created[0] != 10 || created[1] != 11 {
		t.Fatalf("created items=%v, want [10 11]", created)
	}
}

func TestChangePlanCoordinatorDoesNotCreateWhenConditionalClaimLoses(t *testing.T) {
	c := baseCoordinator()
	c.claim = func(context.Context, uint64, uint64, uint64, uint) (bool, error) { return false, nil }
	created := 0
	c.createTicket = func(context.Context, createDDLOrDMLTicketCommand) (*createDDLOrDMLTicketResult, error) {
		created++
		return nil, nil
	}
	c.reconcile(context.Background(), coordinatorPlan(model.ChangePlanItemStatusWaitingDependency))
	if created != 0 {
		t.Fatalf("created=%d, want 0 after lost claim", created)
	}
}

func TestChangePlanCoordinatorBlocksOnDeferredReviewFailure(t *testing.T) {
	c := baseCoordinator()
	blockedCode := ""
	c.createTicket = func(context.Context, createDDLOrDMLTicketCommand) (*createDDLOrDMLTicketResult, error) {
		return nil, &createDDLOrDMLTicketError{Kind: createDDLOrDMLTicketInvalid, Message: "review failed"}
	}
	c.blockPlan = func(_ context.Context, _, _, _ uint64, code, _ string) error { blockedCode = code; return nil }
	c.reconcile(context.Background(), coordinatorPlan(model.ChangePlanItemStatusWaitingDependency))
	if blockedCode != "sql_review_failed" {
		t.Fatalf("blocked code=%q, want sql_review_failed", blockedCode)
	}
}

func TestChangePlanCoordinatorDoesNotDuplicateTicketAfterPostCreateFailure(t *testing.T) {
	c := baseCoordinator()
	blocked := false
	c.createTicket = func(context.Context, createDDLOrDMLTicketCommand) (*createDDLOrDMLTicketResult, error) {
		return nil, errors.New("notification failed")
	}
	c.getTicket = func(context.Context, uint64) (*model.Ticket, error) {
		return &model.Ticket{ID: 99, SourceChangePlanItemID: uint64Pointer(10)}, nil
	}
	c.blockPlan = func(context.Context, uint64, uint64, uint64, string, string) error { blocked = true; return nil }
	c.reconcile(context.Background(), coordinatorPlan(model.ChangePlanItemStatusWaitingDependency))
	if blocked {
		t.Fatal("existing source ticket must be reconciled instead of blocking or recreating")
	}
}

func TestChangePlanCoordinatorBlocksDownstreamAfterTerminalTicketFailure(t *testing.T) {
	c := baseCoordinator()
	blockedCode := ""
	c.getTicket = func(context.Context, uint64) (*model.Ticket, error) {
		return &model.Ticket{Status: model.TicketStatusFailed}, nil
	}
	c.blockPlan = func(_ context.Context, _, _, _ uint64, code, _ string) error { blockedCode = code; return nil }
	c.reconcile(context.Background(), coordinatorPlan(model.ChangePlanItemStatusTicketCreated))
	if blockedCode != "upstream_ticket_blocked" {
		t.Fatalf("blocked code=%q", blockedCode)
	}
}

func TestChangePlanCoordinatorRoutesRecoverableFailuresToAdminAttention(t *testing.T) {
	c := baseCoordinator()
	c.getPermissions = func(context.Context, uint64) ([]string, error) { return nil, nil }
	gotCode := ""
	c.needsAttention = func(_ context.Context, _, _, _ uint64, code, _ string) error { gotCode = code; return nil }
	c.terminalize = func(context.Context, repository.ChangePlanTerminalizeInput) (*repository.ChangePlanTerminalizeResult, error) {
		t.Fatal("recoverable failure must not terminalize the plan")
		return nil, nil
	}
	c.reconcile(context.Background(), coordinatorPlan(model.ChangePlanItemStatusWaitingDependency))
	if gotCode != "submitter_permission_revoked" {
		t.Fatalf("admin-attention code=%q", gotCode)
	}
}

func TestChangePlanCoordinatorTreatsUnknownStableCodeAsAdminAttention(t *testing.T) {
	tests := []struct {
		code     string
		terminal bool
	}{
		{code: "sql_review_failed", terminal: true},
		{code: "execution_precheck_failed", terminal: true},
		{code: "upstream_ticket_blocked", terminal: true},
		{code: "sql_changed", terminal: true},
		{code: "mixed_or_unknown_statement", terminal: true},
		{code: "submitter_inactive"},
		{code: "submitter_permission_revoked"},
		{code: "connection_scope_revoked"},
		{code: "materialization_failed"},
		{code: "upstream_ticket_needs_admin_attention"},
		{code: "future_unknown_failure"},
	}
	for _, tt := range tests {
		if got := changePlanFailureIsTerminal(tt.code); got != tt.terminal {
			t.Errorf("changePlanFailureIsTerminal(%q) = %v, want %v", tt.code, got, tt.terminal)
		}
	}
}

func TestChangePlanCoordinatorStartsEligibleWorkflowAutoTicket(t *testing.T) {
	c := baseCoordinator()
	c.getTicket = func(context.Context, uint64) (*model.Ticket, error) {
		return &model.Ticket{ID: 99, Status: model.TicketStatusPendingExecution}, nil
	}
	started := 0
	c.autoExecute = func(context.Context, *model.Ticket) error { started++; return nil }
	c.reconcile(context.Background(), coordinatorPlan(model.ChangePlanItemStatusTicketCreated))
	if started != 1 {
		t.Fatalf("auto starts=%d, want 1", started)
	}
}

func TestChangePlanCoordinatorAdvancesOnlyAfterEveryTicketCompletes(t *testing.T) {
	c := baseCoordinator()
	advanced := false
	c.getTicket = func(context.Context, uint64) (*model.Ticket, error) {
		return &model.Ticket{Status: model.TicketStatusCompleted}, nil
	}
	c.completeStage = func(_ context.Context, _, _ uint64, _ uint, hasNext bool) error {
		advanced = true
		if hasNext {
			t.Fatal("single stage plan must complete instead of advancing")
		}
		return nil
	}
	c.reconcile(context.Background(), coordinatorPlan(model.ChangePlanItemStatusTicketCreated, model.ChangePlanItemStatusTicketCreated))
	if !advanced {
		t.Fatal("completed stage was not advanced")
	}
}

func TestChangePlanCoordinatorWaitsForDDLStageBeforeMaterializingDependentDML(t *testing.T) {
	c := baseCoordinator()
	position := uint(1)
	hash := "plan-hash"
	ddlSQL := "CREATE TABLE t(id INT)"
	dmlSQL := "INSERT INTO t VALUES (1)"
	plan := &model.ChangePlan{ID: 1, SubmitterID: 7, Status: model.ChangePlanStatusActive, CurrentStagePosition: &position, PreviewHash: &hash, Stages: []model.ChangePlanStage{
		{ID: 2, Position: 1, Status: model.ChangePlanStageStatusActive, Items: []model.ChangePlanItem{{ID: 10, ChangePlanStageID: 2, Position: 1, TicketType: model.TicketTypeDDL, DBConnectionID: 3, DatabaseName: "app", Title: "ddl", SQLContent: ddlSQL, SQLSHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(ddlSQL))), Status: model.ChangePlanItemStatusTicketCreated}}},
		{ID: 3, Position: 2, Status: model.ChangePlanStageStatusWaiting, Items: []model.ChangePlanItem{{ID: 11, ChangePlanStageID: 3, Position: 1, TicketType: model.TicketTypeDML, DBConnectionID: 3, DatabaseName: "app", Title: "dml", SQLContent: dmlSQL, SQLSHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(dmlSQL))), Status: model.ChangePlanItemStatusWaitingDependency}}},
	}}
	c.getTicket = func(context.Context, uint64) (*model.Ticket, error) {
		return &model.Ticket{Status: model.TicketStatusCompleted}, nil
	}
	advanced := false
	c.completeStage = func(_ context.Context, _, _ uint64, _ uint, hasNext bool) error { advanced = hasNext; return nil }
	created := 0
	c.createTicket = func(context.Context, createDDLOrDMLTicketCommand) (*createDDLOrDMLTicketResult, error) {
		created++
		return &createDDLOrDMLTicketResult{}, nil
	}
	c.reconcile(context.Background(), plan)
	if !advanced || created != 0 {
		t.Fatalf("after DDL reconcile: advanced=%v created=%d", advanced, created)
	}
	position = 2
	plan.CurrentStagePosition = &position
	plan.Stages[0].Status = model.ChangePlanStageStatusCompleted
	plan.Stages[1].Status = model.ChangePlanStageStatusActive
	c.reconcile(context.Background(), plan)
	if created != 1 {
		t.Fatalf("dependent DML created=%d, want 1 after DDL stage completion", created)
	}
}

func TestChangePlanCoordinatorResumesBlockedPlanOnlyAfterExistingTicketRecovers(t *testing.T) {
	c := baseCoordinator()
	plan := coordinatorPlan(model.ChangePlanItemStatusTicketCreated)
	plan.Status = model.ChangePlanStatusBlocked
	plan.Stages[0].Status = model.ChangePlanStageStatusBlocked
	c.getTicket = func(context.Context, uint64) (*model.Ticket, error) {
		return &model.Ticket{Status: model.TicketStatusPendingExecution}, nil
	}
	resumed := false
	c.resumeBlocked = func(_ context.Context, planID, stageID uint64) (bool, error) {
		resumed = planID == 1 && stageID == 2
		return true, nil
	}
	c.reconcile(context.Background(), plan)
	if !resumed {
		t.Fatal("blocked plan with recovered existing ticket was not resumed")
	}
}

func TestChangePlanCoordinatorBlocksBeforeClaimWhenPermissionIsRevoked(t *testing.T) {
	c := baseCoordinator()
	c.getPermissions = func(context.Context, uint64) ([]string, error) { return nil, nil }
	claimed := false
	c.claim = func(context.Context, uint64, uint64, uint64, uint) (bool, error) { claimed = true; return true, nil }
	blockedCode := ""
	c.blockPlan = func(_ context.Context, _, _, _ uint64, code, _ string) error { blockedCode = code; return nil }
	c.reconcile(context.Background(), coordinatorPlan(model.ChangePlanItemStatusWaitingDependency))
	if claimed || blockedCode != "submitter_permission_revoked" {
		t.Fatalf("claimed=%v blocked=%q", claimed, blockedCode)
	}
}

func TestChangePlanCoordinatorBlocksBeforeClaimWhenScopeIsRevoked(t *testing.T) {
	c := baseCoordinator()
	c.buildPreview = func(context.Context, uint64, repository.ChangePlanCreateInput) (*changePlanPreviewResult, *changePlanPreviewError) {
		return nil, previewError(403, "connection_scope_revoked", "scope revoked")
	}
	claimed := false
	c.claim = func(context.Context, uint64, uint64, uint64, uint) (bool, error) { claimed = true; return true, nil }
	blockedCode := ""
	c.blockPlan = func(_ context.Context, _, _, _ uint64, code, _ string) error { blockedCode = code; return nil }
	c.reconcile(context.Background(), coordinatorPlan(model.ChangePlanItemStatusWaitingDependency))
	if claimed || blockedCode != "connection_scope_revoked" {
		t.Fatalf("claimed=%v blocked=%q", claimed, blockedCode)
	}
}

func TestChangePlanCoordinatorDoesNotRebuildPreviewForSnapshottedPlan(t *testing.T) {
	for _, status := range []model.TicketStatus{model.TicketStatusPendingReview, model.TicketStatusPendingExecution} {
		t.Run(string(status), func(t *testing.T) {
			c := baseCoordinator()
			previewCalls := 0
			c.buildPreview = func(context.Context, uint64, repository.ChangePlanCreateInput) (*changePlanPreviewResult, *changePlanPreviewError) {
				previewCalls++
				return &changePlanPreviewResult{PreviewHash: "plan-hash"}, nil
			}
			c.getTicket = func(context.Context, uint64) (*model.Ticket, error) {
				return &model.Ticket{Status: status}, nil
			}
			plan := coordinatorPlan(model.ChangePlanItemStatusTicketCreated)
			plan.Stages[0].Items[0].ReviewSnapshotState = model.ChangePlanReviewSnapshotPersisted

			c.reconcile(context.Background(), plan)
			c.reconcile(context.Background(), plan)

			if previewCalls != 0 {
				t.Fatalf("snapshotted plan rebuilt preview %d times while waiting for %s", previewCalls, status)
			}
		})
	}
}

func TestChangePlanCoordinatorRetainsPreviewForLegacyDeferredPlan(t *testing.T) {
	c := baseCoordinator()
	previewCalls := 0
	c.buildPreview = func(context.Context, uint64, repository.ChangePlanCreateInput) (*changePlanPreviewResult, *changePlanPreviewError) {
		previewCalls++
		return &changePlanPreviewResult{PreviewHash: "plan-hash"}, nil
	}
	c.createTicket = func(context.Context, createDDLOrDMLTicketCommand) (*createDDLOrDMLTicketResult, error) {
		return &createDDLOrDMLTicketResult{}, nil
	}
	plan := coordinatorPlan(model.ChangePlanItemStatusWaitingDependency)
	plan.Stages[0].Items[0].ReviewSnapshotState = model.ChangePlanReviewSnapshotLegacyDeferred

	c.reconcile(context.Background(), plan)

	if previewCalls != 1 {
		t.Fatalf("legacy deferred plan preview calls=%d, want 1", previewCalls)
	}
}

func TestChangePlanCoordinatorDoesNotReviewBlockedLegacyFailure(t *testing.T) {
	c := baseCoordinator()
	previewCalls := 0
	c.buildPreview = func(context.Context, uint64, repository.ChangePlanCreateInput) (*changePlanPreviewResult, *changePlanPreviewError) {
		previewCalls++
		return &changePlanPreviewResult{PreviewHash: "plan-hash"}, nil
	}
	plan := coordinatorPlan(model.ChangePlanItemStatusReviewFailed)
	plan.Status = model.ChangePlanStatusBlocked
	plan.Stages[0].Status = model.ChangePlanStageStatusBlocked
	plan.Stages[0].Items[0].ReviewSnapshotState = model.ChangePlanReviewSnapshotLegacyDeferred

	c.reconcile(context.Background(), plan)
	c.reconcile(context.Background(), plan)

	if previewCalls != 0 {
		t.Fatalf("blocked legacy failure rebuilt preview %d times", previewCalls)
	}
}

func uint64Pointer(value uint64) *uint64 { return &value }
