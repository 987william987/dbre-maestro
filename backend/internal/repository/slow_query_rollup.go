package repository

import (
	"context"
	"fmt"
	"time"

	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/jmoiron/sqlx"
)

// Hourly rollup ported from aurora_monitor's slow_query_rollup.py. Buckets are
// whole hours and every statement is GROUP BY + upsert, so re-running a window
// (or running it alongside the Lambda during the migration) yields the same rows.
// Rows without a pattern_hash are skipped; the collector computes it on insert.
const slowQueryRollupPatternsSQL = `INSERT INTO slow_query_patterns (pattern_hash, engine, query_pattern, sample_query, first_seen, last_seen)
SELECT pattern_hash, ANY_VALUE(engine), ANY_VALUE(query_pattern), ANY_VALUE(slow_query), MIN(log_time), MAX(log_time)
FROM slow_queries
WHERE log_time >= ? AND log_time < ? AND pattern_hash <> ''
GROUP BY pattern_hash
ON DUPLICATE KEY UPDATE
    first_seen = LEAST(first_seen, VALUES(first_seen)),
    last_seen = GREATEST(last_seen, VALUES(last_seen))`

const slowQueryRollupHourlySQL = `INSERT INTO slow_query_hourly
    (bucket_hour, cluster_identifier, db_instance, dbname, db_user, pattern_hash, engine,
     cnt, sum_duration_ms, max_duration_ms)
SELECT
    DATE_FORMAT(log_time, '%Y-%m-%d %H:00:00') AS bucket_hour,
    cluster_identifier, db_instance, dbname, db_user, pattern_hash,
    ANY_VALUE(engine), COUNT(*), SUM(duration_ms), MAX(duration_ms)
FROM slow_queries
WHERE log_time >= ? AND log_time < ? AND pattern_hash <> ''
GROUP BY bucket_hour, cluster_identifier, db_instance, dbname, db_user, pattern_hash
ON DUPLICATE KEY UPDATE
    engine = VALUES(engine),
    cnt = VALUES(cnt),
    sum_duration_ms = VALUES(sum_duration_ms),
    max_duration_ms = VALUES(max_duration_ms)`

// DBNow returns the meta DB's UTC clock; rollup windows follow it, not maestro's host clock.
func (r *SlowQueryRepo) DBNow(ctx context.Context) (time.Time, error) {
	var now time.Time
	if err := r.db.GetContext(ctx, &now, "SELECT UTC_TIMESTAMP(3)"); err != nil {
		return time.Time{}, fmt.Errorf("slow query db now: %w", err)
	}
	return now.UTC(), nil
}

// Rollup recomputes slow_query_patterns and slow_query_hourly for [from, to).
func (r *SlowQueryRepo) Rollup(ctx context.Context, from, to time.Time) (patternsAffected, hourlyAffected int64, err error) {
	res, err := r.db.ExecContext(ctx, slowQueryRollupPatternsSQL, from.UTC(), to.UTC())
	if err != nil {
		return 0, 0, fmt.Errorf("rollup slow_query_patterns: %w", err)
	}
	patternsAffected, _ = res.RowsAffected()
	res, err = r.db.ExecContext(ctx, slowQueryRollupHourlySQL, from.UTC(), to.UTC())
	if err != nil {
		return patternsAffected, 0, fmt.Errorf("rollup slow_query_hourly: %w", err)
	}
	hourlyAffected, _ = res.RowsAffected()
	return patternsAffected, hourlyAffected, nil
}

// MarkRegressed turns resolved patterns that showed up again (last_seen after
// resolved_at) into regressed and returns their hashes.
func (r *SlowQueryRepo) MarkRegressed(ctx context.Context) ([]string, error) {
	hashes := []string{}
	if err := r.db.SelectContext(ctx, &hashes,
		`SELECT pattern_hash FROM slow_query_patterns WHERE status = ? AND last_seen > resolved_at`,
		model.SlowQueryStatusResolved,
	); err != nil {
		return nil, fmt.Errorf("find regressed slow query patterns: %w", err)
	}
	if len(hashes) == 0 {
		return hashes, nil
	}
	query, args, err := sqlx.In(
		`UPDATE slow_query_patterns
		 SET status = ?, status_updated_at = UTC_TIMESTAMP(), status_updated_by = 'auto'
		 WHERE status = ? AND last_seen > resolved_at AND pattern_hash IN (?)`,
		model.SlowQueryStatusRegressed, model.SlowQueryStatusResolved, hashes,
	)
	if err != nil {
		return nil, fmt.Errorf("build regressed update: %w", err)
	}
	if _, err := r.db.ExecContext(ctx, r.db.Rebind(query), args...); err != nil {
		return nil, fmt.Errorf("mark slow query patterns regressed: %w", err)
	}
	return hashes, nil
}
