package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/jmoiron/sqlx"

	"github.com/dbre-maestro/maestro/internal/timeutil"
)

// AgentDisclosure is one hand-over of unmasked sensitive data to an agent account, to be passed on in a
// private chat and recalled by RecallDueAt.
type AgentDisclosure struct {
	ID               uint64     `db:"id" json:"id"`
	AgentID          uint64     `db:"agent_id" json:"agent_id"`
	RequesterID      uint64     `db:"requester_id" json:"requester_id"`
	Kind             string     `db:"kind" json:"kind"`
	DBConnectionID   *uint64    `db:"db_connection_id" json:"db_connection_id,omitempty"`
	ExportID         *uint64    `db:"export_id" json:"export_id,omitempty"`
	SensitiveColumns int        `db:"sensitive_columns" json:"sensitive_columns"`
	ChatID           string     `db:"chat_id" json:"chat_id"`
	MessageID        string     `db:"message_id" json:"message_id"`
	RecallDueAt      time.Time  `db:"recall_due_at" json:"recall_due_at"`
	RecalledAt       *time.Time `db:"recalled_at" json:"recalled_at,omitempty"`
	OverdueLoggedAt  *time.Time `db:"overdue_logged_at" json:"-"`
	CreatedAt        time.Time  `db:"created_at" json:"created_at"`
}

const (
	AgentDisclosureQuery  = "query"
	AgentDisclosureExport = "export"
)

type AgentDisclosureRepo struct{ db *sqlx.DB }

func NewAgentDisclosureRepo(db *sqlx.DB) *AgentDisclosureRepo { return &AgentDisclosureRepo{db: db} }

func (r *AgentDisclosureRepo) Create(ctx context.Context, d *AgentDisclosure) (*AgentDisclosure, error) {
	now := timeutil.NowUTC()
	res, err := r.db.ExecContext(ctx,
		`INSERT INTO agent_disclosures (agent_id, requester_id, kind, db_connection_id, export_id, sensitive_columns, chat_id, message_id, recall_due_at, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		d.AgentID, d.RequesterID, d.Kind, d.DBConnectionID, d.ExportID, d.SensitiveColumns, d.ChatID, d.MessageID, d.RecallDueAt, now)
	if err != nil {
		return nil, fmt.Errorf("create agent disclosure: %w", err)
	}
	id, _ := res.LastInsertId()
	created := *d
	created.ID, created.CreatedAt = uint64(id), now
	return &created, nil
}

func (r *AgentDisclosureRepo) GetForAgent(ctx context.Context, id, agentID uint64) (*AgentDisclosure, error) {
	var d AgentDisclosure
	err := r.db.GetContext(ctx, &d, `SELECT * FROM agent_disclosures WHERE id = ? AND agent_id = ?`, id, agentID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &d, err
}

// ListPending returns what the agent still has to recall, the soonest first.
func (r *AgentDisclosureRepo) ListPending(ctx context.Context, agentID uint64, limit int) ([]AgentDisclosure, error) {
	items := []AgentDisclosure{}
	err := r.db.SelectContext(ctx, &items,
		`SELECT * FROM agent_disclosures WHERE agent_id = ? AND recalled_at IS NULL ORDER BY recall_due_at ASC, id ASC LIMIT ?`, agentID, limit)
	return items, err
}

// MarkRecalled records that the agent recalled its message. It reports whether this call was the one that
// recorded it (false when it was already recorded).
func (r *AgentDisclosureRepo) MarkRecalled(ctx context.Context, id, agentID uint64, at time.Time) (bool, error) {
	res, err := r.db.ExecContext(ctx, `UPDATE agent_disclosures SET recalled_at = ? WHERE id = ? AND agent_id = ? AND recalled_at IS NULL`, at, id, agentID)
	if err != nil {
		return false, fmt.Errorf("mark agent disclosure recalled: %w", err)
	}
	changed, _ := res.RowsAffected()
	return changed > 0, nil
}

// ClaimOverdue returns disclosures that were due before now and are still not recalled, and marks them so
// each is returned once.
func (r *AgentDisclosureRepo) ClaimOverdue(ctx context.Context, now time.Time, limit int) ([]AgentDisclosure, error) {
	items := []AgentDisclosure{}
	if err := r.db.SelectContext(ctx, &items,
		`SELECT * FROM agent_disclosures WHERE recalled_at IS NULL AND overdue_logged_at IS NULL AND recall_due_at < ? ORDER BY recall_due_at ASC LIMIT ?`, now, limit); err != nil {
		return nil, err
	}
	claimed := items[:0]
	for _, item := range items {
		res, err := r.db.ExecContext(ctx, `UPDATE agent_disclosures SET overdue_logged_at = ? WHERE id = ? AND overdue_logged_at IS NULL AND recalled_at IS NULL`, now, item.ID)
		if err != nil {
			return nil, err
		}
		if changed, _ := res.RowsAffected(); changed > 0 {
			claimed = append(claimed, item)
		}
	}
	return claimed, nil
}
