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

// RestartFailed reruns a failed (job, periodKey) whose last attempt finished
// at or before failedBefore, so a scheduled digest can be retried within its
// send window. started is false when the run is not failed (or failed too recently).
func (r *SlowQueryJobRunRepo) RestartFailed(ctx context.Context, job, periodKey, triggeredBy string, startedAt, failedBefore time.Time) (uint64, bool, error) {
	res, err := r.db.ExecContext(ctx,
		`UPDATE slow_query_job_runs
		 SET status = ?, triggered_by = ?, started_at = ?, finished_at = NULL, result_json = NULL, error_message = NULL
		 WHERE job = ? AND period_key = ? AND status = ? AND finished_at <= ?`,
		model.SlowQueryJobRunRunning, triggeredBy, startedAt.UTC(),
		job, periodKey, model.SlowQueryJobRunFailed, failedBefore.UTC(),
	)
	if err != nil {
		return 0, false, fmt.Errorf("restart slow query job run: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return 0, false, err
	}
	var id uint64
	if err := r.db.GetContext(ctx, &id, `SELECT id FROM slow_query_job_runs WHERE job = ? AND period_key = ?`, job, periodKey); err != nil {
		return 0, false, fmt.Errorf("restart slow query job run: %w", err)
	}
	return id, true, nil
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

// ListRecent returns the latest runs of the given jobs (all jobs when empty), newest first.
func (r *SlowQueryJobRunRepo) ListRecent(ctx context.Context, jobs []string, limit int) ([]model.SlowQueryJobRun, error) {
	query, args := `SELECT id, job, period_key, status, triggered_by, started_at, finished_at, result_json, error_message
		 FROM slow_query_job_runs`, []any{}
	if len(jobs) > 0 {
		q, a, err := sqlx.In(` WHERE job IN (?)`, jobs)
		if err != nil {
			return nil, fmt.Errorf("list slow query job runs: %w", err)
		}
		query, args = query+q, a
	}
	runs := []model.SlowQueryJobRun{}
	if err := r.db.SelectContext(ctx, &runs, query+` ORDER BY started_at DESC, id DESC LIMIT ?`, append(args, limit)...); err != nil {
		return nil, fmt.Errorf("list slow query job runs: %w", err)
	}
	return runs, nil
}

// DeleteBefore removes runs of job that started before the given time.
func (r *SlowQueryJobRunRepo) DeleteBefore(ctx context.Context, job string, before time.Time) (int64, error) {
	res, err := r.db.ExecContext(ctx, `DELETE FROM slow_query_job_runs WHERE job = ? AND started_at < ?`, job, before.UTC())
	if err != nil {
		return 0, fmt.Errorf("delete old slow query job runs: %w", err)
	}
	return res.RowsAffected()
}
