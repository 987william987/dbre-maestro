package repository

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/jmoiron/sqlx"
)

// SlowQueryJobRunRepo records slow query job executions in maestro's own DB.
type SlowQueryJobRunRepo struct {
	db *sqlx.DB
}

func NewSlowQueryJobRunRepo(db *sqlx.DB) *SlowQueryJobRunRepo {
	return &SlowQueryJobRunRepo{db: db}
}

// Start records a running execution. started is false when (job, periodKey)
// already exists, which is how a scheduled period runs at most once.
func (r *SlowQueryJobRunRepo) Start(ctx context.Context, job, periodKey, triggeredBy string, startedAt time.Time) (uint64, bool, error) {
	res, err := r.db.ExecContext(ctx,
		`INSERT IGNORE INTO slow_query_job_runs (job, period_key, status, triggered_by, started_at)
		 VALUES (?, ?, ?, ?, ?)`,
		job, periodKey, model.SlowQueryJobRunRunning, triggeredBy, startedAt.UTC(),
	)
	if err != nil {
		return 0, false, fmt.Errorf("start slow query job run: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, false, fmt.Errorf("start slow query job run: %w", err)
	}
	if n == 0 {
		return 0, false, nil
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, false, fmt.Errorf("start slow query job run: %w", err)
	}
	return uint64(id), true, nil
}

// Finish stores the outcome of a run; result is encoded as JSON when not nil.
func (r *SlowQueryJobRunRepo) Finish(ctx context.Context, id uint64, status string, result any, errMsg string, finishedAt time.Time) error {
	var resultJSON any
	if result != nil {
		raw, err := json.Marshal(result)
		if err != nil {
			return fmt.Errorf("encode slow query job result: %w", err)
		}
		resultJSON = string(raw)
	}
	var errValue any
	if errMsg != "" {
		errValue = errMsg
	}
	if _, err := r.db.ExecContext(ctx,
		`UPDATE slow_query_job_runs SET status = ?, finished_at = ?, result_json = ?, error_message = ? WHERE id = ?`,
		status, finishedAt.UTC(), resultJSON, errValue, id,
	); err != nil {
		return fmt.Errorf("finish slow query job run %d: %w", id, err)
	}
	return nil
}

// ListRecent returns the latest runs, newest first.
func (r *SlowQueryJobRunRepo) ListRecent(ctx context.Context, limit int) ([]model.SlowQueryJobRun, error) {
	runs := []model.SlowQueryJobRun{}
	if err := r.db.SelectContext(ctx, &runs,
		`SELECT id, job, period_key, status, triggered_by, started_at, finished_at, result_json, error_message
		 FROM slow_query_job_runs ORDER BY started_at DESC, id DESC LIMIT ?`, limit,
	); err != nil {
		return nil, fmt.Errorf("list slow query job runs: %w", err)
	}
	return runs, nil
}
