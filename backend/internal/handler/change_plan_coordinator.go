package handler

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strings"
	"time"

	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/repository"
)

const changePlanCoordinatorInterval = 2 * time.Second

type ChangePlanCoordinator struct {
	recover        func(context.Context) error
	listActive     func(context.Context, uint) ([]model.ChangePlan, error)
	claim          func(context.Context, uint64, uint64, uint64, uint) (bool, error)
	needsAttention func(context.Context, uint64, uint64, uint64, string, string) error
	terminalize    func(context.Context, repository.ChangePlanTerminalizeInput) (*repository.ChangePlanTerminalizeResult, error)
	syncTerminal   func(context.Context, *repository.ChangePlanTerminalizeResult)
	completeStage  func(context.Context, uint64, uint64, uint, bool) error
	getTicket      func(context.Context, uint64) (*model.Ticket, error)
	getUser        func(context.Context, uint64) (*model.User, error)
	getPermissions func(context.Context, uint64) ([]string, error)
	createTicket   func(context.Context, createDDLOrDMLTicketCommand) (*createDDLOrDMLTicketResult, error)
	buildPreview   func(context.Context, uint64, repository.ChangePlanCreateInput, map[changePlanItemKey]bool) (*changePlanPreviewResult, *changePlanPreviewError)
	logAudit       func(context.Context, repository.AuditEntry) error
	autoExecute    func(context.Context, *model.Ticket) error
	notify         func(ctx context.Context, planID, submitterID uint64)
}

func NewChangePlanCoordinator(plans *repository.ChangePlanRepo, tickets *repository.TicketRepo, users *repository.UserRepo, creator *TicketHandler, preview *ChangePlanHandler, audit *repository.AuditRepo) *ChangePlanCoordinator {
	return &ChangePlanCoordinator{
		recover: plans.RecoverMaterializing, listActive: plans.ListActive, claim: plans.ClaimItem,
		needsAttention: plans.MarkNeedsAdminAttention, terminalize: plans.Terminalize, completeStage: plans.CompleteStage,
		getTicket: tickets.GetBySourceChangePlanItemID, getUser: users.GetByID, getPermissions: users.GetEffectivePermissionKeys,
		createTicket: creator.createDDLOrDMLTicket, buildPreview: preview.buildRunningPlanPreview, logAudit: audit.Log,
		autoExecute: creator.startEligibleChangePlanAutoExecution,
		notify:      creator.publishChangePlanUpdate,
		syncTerminal: func(ctx context.Context, result *repository.ChangePlanTerminalizeResult) {
			creator.syncChangePlanTerminalizedTickets(ctx, result)
		},
	}
}

func (c *ChangePlanCoordinator) Start(ctx context.Context) {
	_ = c.recover(ctx)
	c.runOnce(ctx)
	ticker := time.NewTicker(changePlanCoordinatorInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			c.runOnce(ctx)
		}
	}
}

func (c *ChangePlanCoordinator) runOnce(ctx context.Context) {
	plans, err := c.listActive(ctx, 20)
	if err != nil {
		return
	}
	for i := range plans {
		c.reconcile(ctx, &plans[i])
	}
}

func (c *ChangePlanCoordinator) reconcile(ctx context.Context, plan *model.ChangePlan) {
	stage := currentChangePlanStage(plan)
	if stage == nil {
		c.block(ctx, plan, nil, nil, "materialization_failed", "current stage is missing")
		return
	}
	user, err := c.getUser(ctx, plan.SubmitterID)
	if err != nil || user == nil || !user.IsActive {
		c.block(ctx, plan, stage, nil, "submitter_inactive", "change plan submitter is inactive")
		return
	}
	permissions, err := c.getPermissions(ctx, plan.SubmitterID)
	if err != nil || !changePlanHasPermission(permissions, "tickets.apply") {
		c.block(ctx, plan, stage, nil, "submitter_permission_revoked", "change plan submitter permission was revoked")
		return
	}
	if changePlanRequiresDeferredPreview(plan) {
		preview, previewErr := c.buildPreview(ctx, plan.SubmitterID, changePlanInputFromModel(plan), c.appliedItems(ctx, plan, stage))
		if previewErr != nil {
			c.block(ctx, plan, stage, nil, previewErr.code, previewErr.message)
			return
		}
		if preview.FullReviewStatus == "failed" {
			c.block(ctx, plan, stage, nil, "sql_review_failed", "change plan static review failed")
			return
		}
		if plan.PreviewHash == nil || *plan.PreviewHash != preview.PreviewHash {
			c.block(ctx, plan, stage, nil, "sql_changed", "change plan content no longer matches preview")
			return
		}
	}

	allCompleted := true
	for itemIndex := range stage.Items {
		item := &stage.Items[itemIndex]
		if fmt.Sprintf("%x", sha256.Sum256([]byte(item.SQLContent))) != item.SQLSHA256 {
			c.block(ctx, plan, stage, item, "sql_changed", "change plan item SQL hash changed")
			return
		}
		if item.Status == model.ChangePlanItemStatusTicketCreated {
			ticket, err := c.getTicket(ctx, item.ID)
			if err != nil || ticket == nil {
				c.block(ctx, plan, stage, item, "materialization_failed", "materialized ticket is missing")
				return
			}
			if changePlanBlockingTicketStatus(ticket.Status) {
				code := "upstream_ticket_blocked"
				if ticket.Status == model.TicketStatusNeedsAdminAttention {
					code = "upstream_ticket_needs_admin_attention"
				}
				c.block(ctx, plan, stage, item, code, "upstream ticket did not complete successfully")
				return
			}
			if ticket.Status == model.TicketStatusPendingExecution && c.autoExecute != nil {
				if err := c.autoExecute(ctx, ticket); err != nil {
					return
				}
			}
			if ticket.Status != model.TicketStatusCompleted {
				allCompleted = false
			}
			continue
		}
		allCompleted = false
		if item.Status != model.ChangePlanItemStatusWaitingDependency {
			continue
		}
		claimed, err := c.claim(ctx, plan.ID, stage.ID, item.ID, stage.Position)
		if err != nil || !claimed {
			continue
		}
		connectionID := item.DBConnectionID
		_, createErr := c.createTicket(ctx, createDDLOrDMLTicketCommand{Title: item.Title, Description: item.Description, SQLContent: item.SQLContent, TicketType: item.TicketType, DBConnectionID: &connectionID, DatabaseName: item.DatabaseName, SubmitterID: plan.SubmitterID, ActorName: user.Username, IPAddress: "system", SourceChangePlanItemID: &item.ID})
		if createErr != nil {
			if ticket, _ := c.getTicket(ctx, item.ID); ticket != nil {
				continue
			}
			code := "materialization_failed"
			if appErr, ok := createErr.(*createDDLOrDMLTicketError); ok {
				if appErr.Kind == createDDLOrDMLTicketForbidden {
					code = "connection_scope_revoked"
				}
				if appErr.Kind == createDDLOrDMLTicketInvalid {
					code = "sql_review_failed"
				}
			}
			c.block(ctx, plan, stage, item, code, createErr.Error())
			return
		}
		c.changed(ctx, plan)
	}
	if allCompleted {
		hasNext := stage.Position < uint(len(plan.Stages))
		if c.completeStage(ctx, plan.ID, stage.ID, stage.Position, hasNext) == nil {
			c.changed(ctx, plan)
			if !hasNext {
				c.log(ctx, plan, "change_plan_complete")
			}
		}
	}
}

// appliedItems lists the items whose SQL the re-check must not apply to a copy of the real schema again:
// every item of the stages already completed, and the current stage's items whose ticket has completed.
// While a ticket is running, or stopped part-way, some of its statements are applied and some are not, so
// neither replaying nor skipping it describes the schema: every item is left out for that pass.
func (c *ChangePlanCoordinator) appliedItems(ctx context.Context, plan *model.ChangePlan, current *model.ChangePlanStage) map[changePlanItemKey]bool {
	applied := map[changePlanItemKey]bool{}
	partlyApplied := false
	for stageIndex := range plan.Stages {
		stage := &plan.Stages[stageIndex]
		if stage.Position > current.Position {
			continue
		}
		for itemIndex := range stage.Items {
			item := &stage.Items[itemIndex]
			key := changePlanItemKey{stage.Position, item.Position}
			if stage.Position < current.Position {
				applied[key] = true
				continue
			}
			if item.Status != model.ChangePlanItemStatusTicketCreated {
				continue
			}
			ticket, err := c.getTicket(ctx, item.ID)
			if err != nil || ticket == nil {
				continue
			}
			switch ticket.Status {
			case model.TicketStatusCompleted:
				applied[key] = true
			case model.TicketStatusPendingReview, model.TicketStatusApproved, model.TicketStatusPendingExecution, model.TicketStatusRejected, model.TicketStatusWithdrawn:
			default:
				partlyApplied = true
			}
		}
	}
	if partlyApplied {
		for stageIndex := range plan.Stages {
			for itemIndex := range plan.Stages[stageIndex].Items {
				applied[changePlanItemKey{plan.Stages[stageIndex].Position, plan.Stages[stageIndex].Items[itemIndex].Position}] = true
			}
		}
	}
	return applied
}

func changePlanRequiresDeferredPreview(plan *model.ChangePlan) bool {
	for stageIndex := range plan.Stages {
		for itemIndex := range plan.Stages[stageIndex].Items {
			if plan.Stages[stageIndex].Items[itemIndex].ReviewSnapshotState != model.ChangePlanReviewSnapshotPersisted {
				return true
			}
		}
	}
	return false
}

func currentChangePlanStage(plan *model.ChangePlan) *model.ChangePlanStage {
	if plan == nil || plan.CurrentStagePosition == nil {
		return nil
	}
	for i := range plan.Stages {
		if plan.Stages[i].Position == *plan.CurrentStagePosition {
			return &plan.Stages[i]
		}
	}
	return nil
}

func changePlanBlockingTicketStatus(status model.TicketStatus) bool {
	switch status {
	case model.TicketStatusRejected, model.TicketStatusWithdrawn, model.TicketStatusFailed, model.TicketStatusStopped, model.TicketStatusInterrupted, model.TicketStatusNeedsAdminAttention:
		return true
	default:
		return false
	}
}

func changePlanHasPermission(items []string, expected string) bool {
	for _, item := range items {
		if item == expected {
			return true
		}
	}
	return false
}

func (c *ChangePlanCoordinator) block(ctx context.Context, plan *model.ChangePlan, stage *model.ChangePlanStage, item *model.ChangePlanItem, code, summary string) {
	stageID, itemID := uint64(0), uint64(0)
	if stage != nil {
		stageID = stage.ID
	}
	if item != nil {
		itemID = item.ID
	}
	summary = strings.TrimSpace(summary)
	if len(summary) > 512 {
		summary = summary[:512]
	}
	if changePlanFailureIsTerminal(code) {
		if c.terminalize == nil {
			return
		}
		var position *uint
		if stage != nil {
			value := stage.Position
			position = &value
		}
		result, err := c.terminalize(ctx, repository.ChangePlanTerminalizeInput{PlanID: plan.ID, TargetStatus: model.ChangePlanStatusFailed, FailedStagePosition: position, FailureItemID: itemID, StableErrorCode: code, ErrorSummary: summary})
		if err == nil {
			if c.syncTerminal != nil {
				c.syncTerminal(ctx, result)
			}
			c.changed(ctx, plan)
		}
		return
	}
	// needsAttention errors when the plan was already marked, so repeated
	// blocks on later ticks stay quiet.
	if c.needsAttention != nil && c.needsAttention(ctx, plan.ID, stageID, itemID, code, summary) == nil {
		c.changed(ctx, plan)
	}
}

func (c *ChangePlanCoordinator) changed(ctx context.Context, plan *model.ChangePlan) {
	if c.notify != nil {
		c.notify(ctx, plan.ID, plan.SubmitterID)
	}
}

func changePlanFailureIsTerminal(code string) bool {
	switch code {
	case "sql_review_failed", "execution_precheck_failed", "upstream_ticket_blocked", "sql_changed", "mixed_or_unknown_statement":
		return true
	default:
		return false
	}
}

func (c *ChangePlanCoordinator) log(ctx context.Context, plan *model.ChangePlan, action string) {
	if c.logAudit == nil || plan == nil {
		return
	}
	actorID := plan.SubmitterID
	_ = c.logAudit(ctx, repository.AuditEntry{ActorID: &actorID, ActionType: action, ResourceType: "change_plan", ResourceID: &plan.ID})
}
