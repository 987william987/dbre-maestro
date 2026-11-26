package repository

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/dbre-maestro/maestro/internal/model"
)

// Digest statistics ported from aurora_monitor's slow_query_governance.py
// (STATS_SQL / DIGEST_TOTAL_SQL). Per pattern, from slow_query_hourly: count,
// total and max duration in the window, count in the previous window of the
// same length, and active hours in the last 7 days. Optimizing / regressed
// patterns are listed even without activity (they may be fixed and due to be
// marked resolved). Excluded users / clusters only filter the hourly rows.
const slowQueryDigestStatsSQL = `SELECT
    p.pattern_hash, p.engine, p.status, p.owner, p.ticket_url, p.note, p.mute_until,
    p.first_seen, p.last_seen, p.query_pattern,
    COALESCE(GROUP_CONCAT(DISTINCT h.cluster_identifier ORDER BY h.cluster_identifier), '') AS clusters,
    COALESCE(GROUP_CONCAT(DISTINCT h.db_user ORDER BY h.db_user), '') AS users,
    COALESCE(SUM(CASE WHEN h.bucket_hour >= ? THEN h.cnt END), 0) AS cnt_window,
    COALESCE(SUM(CASE WHEN h.bucket_hour >= ? THEN h.sum_duration_ms END), 0) AS sum_ms_window,
    COALESCE(MAX(CASE WHEN h.bucket_hour >= ? THEN h.max_duration_ms END), 0) AS max_ms_window,
    COALESCE(SUM(CASE WHEN h.bucket_hour >= ? AND h.bucket_hour < ? THEN h.cnt END), 0) AS cnt_prev_window,
    COUNT(DISTINCT CASE WHEN h.bucket_hour >= ? THEN h.bucket_hour END) AS hours_7d
FROM slow_query_patterns p
LEFT JOIN slow_query_hourly h
    ON h.pattern_hash = p.pattern_hash AND h.bucket_hour >= ?%s
WHERE (h.pattern_hash IS NOT NULL OR p.status IN ('optimizing', 'regressed'))
GROUP BY p.pattern_hash`

const slowQueryDigestTotalsSQL = `SELECT COALESCE(SUM(cnt), 0), COALESCE(SUM(sum_duration_ms), 0) / 1000
FROM slow_query_hourly h
WHERE h.bucket_hour >= ?%s`

func notInClause(column string, values []string) (string, []any) {
	if len(values) == 0 {
		return "", nil
	}
	args := make([]any, len(values))
	for i, v := range values {
		args[i] = v
	}
	return fmt.Sprintf(" AND %s NOT IN (%s)", column, strings.TrimSuffix(strings.Repeat("?, ", len(values)), ", ")), args
}

func digestHourlyFilters(excludedUsers, excludedClusters []string) (string, []any) {
	userClause, userArgs := notInClause("h.db_user", excludedUsers)
	clusterClause, clusterArgs := notInClause("h.cluster_identifier", excludedClusters)
	return userClause + clusterClause, append(userArgs, clusterArgs...)
}

// DigestStats returns per-pattern statistics for the window ending at now.
func (r *SlowQueryRepo) DigestStats(ctx context.Context, now time.Time, window time.Duration, excludedUsers, excludedClusters []string) ([]model.SlowQueryDigestStat, error) {
	d1, d2, d7 := now.Add(-window), now.Add(-2*window), now.Add(-7*24*time.Hour)
	// Scan far enough back for the previous window (7–14 days ago for the
	// weekly digest); active hours still only count the last 7 days.
	join := now.Add(-2 * window)
	if d7.Before(join) {
		join = d7
	}
	filters, filterArgs := digestHourlyFilters(excludedUsers, excludedClusters)
	args := append([]any{d1, d1, d1, d2, d1, d7, join}, filterArgs...)
	stats := []model.SlowQueryDigestStat{}
	if err := r.db.SelectContext(ctx, &stats, fmt.Sprintf(slowQueryDigestStatsSQL, filters), args...); err != nil {
		return nil, fmt.Errorf("slow query digest stats: %w", err)
	}
	return stats, nil
}

// DigestTotals returns the total count and seconds since the window start.
func (r *SlowQueryRepo) DigestTotals(ctx context.Context, since time.Time, excludedUsers, excludedClusters []string) (int64, float64, error) {
	filters, filterArgs := digestHourlyFilters(excludedUsers, excludedClusters)
	var cnt int64
	var sec float64
	row := r.db.QueryRowxContext(ctx, fmt.Sprintf(slowQueryDigestTotalsSQL, filters), append([]any{since}, filterArgs...)...)
	if err := row.Scan(&cnt, &sec); err != nil {
		return 0, 0, fmt.Errorf("slow query digest totals: %w", err)
	}
	return cnt, sec, nil
}
