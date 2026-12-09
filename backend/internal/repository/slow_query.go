package repository

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"regexp"
	"strings"
	"time"

	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/jmoiron/sqlx"
)

// SlowQueryRepo reads aurora_monitor's slow query tables through the dedicated
// SLOW_QUERY_DSN pool (docs/specs/active/slow-query-governance.md). maestro never
// creates these tables; it only selects and updates governance columns.
type SlowQueryRepo struct {
	db *sqlx.DB
}

// SlowQueryHashPrefixPattern decides when a search term is a pattern_hash prefix.
var SlowQueryHashPrefixPattern = regexp.MustCompile(`^[0-9a-f]{4,32}$`)

// ErrSlowQueryPatternNotFound is returned when an update targets a missing pattern.
var ErrSlowQueryPatternNotFound = errors.New("slow query pattern not found")

// NewSlowQueryRepo returns nil when db is nil (SLOW_QUERY_DSN not configured),
// which disables slow query governance.
func NewSlowQueryRepo(db *sqlx.DB) *SlowQueryRepo {
	if db == nil {
		return nil
	}
	return &SlowQueryRepo{db: db}
}

// SlowQueryRange is a [From, To) window on bucket_hour; Now drives mute expiry.
type SlowQueryRange struct {
	From time.Time
	To   time.Time
	Now  time.Time
	// ExcludedUsers and ExcludedClusters are the DB accounts and clusters the governance settings leave out
	// (maintenance accounts, clusters nobody triages). Slow queries from them are ignored everywhere the
	// range is used: the list, the counts, the trends and the cluster filter, the same as in the digests.
	ExcludedUsers    []string
	ExcludedClusters []string
}

type SlowQueryPatternFilter struct {
	DisplayStatuses []string
	Cluster         string
	Query           string
	Sort            string
	Limit           int
	Offset          int
}

type SlowQueryStatusUpdate struct {
	Status    string
	Owner     *string
	TicketURL *string
	Note      *string
	MuteUntil *time.Time
	UpdatedBy string
	Now       time.Time
}

// SlowQuerySortColumns whitelists list sort keys (always DESC).
var SlowQuerySortColumns = map[string]string{
	"total_sec": "x.total_sec",
	"cnt":       "x.cnt",
	"avg_sec":   "x.avg_sec",
	"max_sec":   "x.max_sec",
	"last_seen": "x.last_seen",
}

// slowQueryDisplayStatusSQL classifies a pattern row (alias p) into
// display_status. Placeholders: range start, now.
const slowQueryDisplayStatusSQL = `CASE
	WHEN p.status = 'new' AND p.first_seen >= ? THEN 'new'
	WHEN p.status = 'new' THEN 'untriaged'
	WHEN p.status = 'known' AND p.mute_until IS NOT NULL AND p.mute_until < ? THEN 'mute_expired'
	ELSE p.status END`

func displayStatusArgs(rng SlowQueryRange) []any {
	return []any{rng.From.UTC(), rng.Now.UTC()}
}

func (r *SlowQueryRepo) hourlyRangeWhere(alias string, rng SlowQueryRange) (string, []any) {
	where := alias + ".bucket_hour >= ? AND " + alias + ".bucket_hour < ?"
	args := []any{rng.From.UTC(), rng.To.UTC()}
	exclusion, exclusionArgs := slowQueryExclusionWhere(alias, rng)
	return where + exclusion, append(args, exclusionArgs...)
}

// slowQueryExclusionWhere returns " AND ..." clauses that drop the hourly rows of excluded accounts and
// clusters, or nothing when none are configured.
func slowQueryExclusionWhere(alias string, rng SlowQueryRange) (string, []any) {
	userClause, userArgs := notInClause(alias+".db_user", rng.ExcludedUsers)
	clusterClause, clusterArgs := notInClause(alias+".cluster_identifier", rng.ExcludedClusters)
	return userClause + clusterClause, append(userArgs, clusterArgs...)
}

// Summary counts patterns per display_status. new/untriaged/mute_expired only
// count patterns seen in the range; the governed statuses count all patterns.
func (r *SlowQueryRepo) Summary(ctx context.Context, rng SlowQueryRange) (*model.SlowQuerySummary, error) {
	rangeWhere, rangeArgs := r.hourlyRangeWhere("h", rng)
	query := `SELECT x.display_status, COUNT(*) AS cnt FROM (
		SELECT ` + slowQueryDisplayStatusSQL + ` AS display_status, s.pattern_hash IS NOT NULL AS appeared
		FROM slow_query_patterns p
		LEFT JOIN (SELECT DISTINCT h.pattern_hash FROM slow_query_hourly h WHERE ` + rangeWhere + `) s
			ON s.pattern_hash = p.pattern_hash
	) x
	WHERE x.appeared OR x.display_status IN ('optimizing', 'known', 'resolved', 'regressed')
	GROUP BY x.display_status`
	args := append(displayStatusArgs(rng), rangeArgs...)

	var rows []struct {
		DisplayStatus string `db:"display_status"`
		Cnt           int64  `db:"cnt"`
	}
	if err := r.db.SelectContext(ctx, &rows, query, args...); err != nil {
		return nil, err
	}
	summary := &model.SlowQuerySummary{Counts: map[string]int64{}}
	for _, status := range model.SlowQueryDisplayStatuses {
		summary.Counts[status] = 0
	}
	for _, row := range rows {
		summary.Counts[row.DisplayStatus] = row.Cnt
	}

	var totals struct {
		Cnt int64   `db:"total_cnt"`
		Sec float64 `db:"total_sec"`
	}
	err := r.db.GetContext(ctx, &totals, `SELECT COALESCE(SUM(h.cnt), 0) AS total_cnt, COALESCE(SUM(h.sum_duration_ms), 0) / 1000 AS total_sec
		FROM slow_query_hourly h WHERE `+rangeWhere, rangeArgs...)
	if err != nil {
		return nil, err
	}
	summary.TotalCnt = totals.Cnt
	summary.TotalSec = roundSlowQuerySec(totals.Sec)
	return summary, nil
}

// Trend returns hourly totals grouped by display_status; hashPrefix (already
// validated) narrows it to matching patterns.
func (r *SlowQueryRepo) Trend(ctx context.Context, rng SlowQueryRange, hashPrefix string) ([]model.SlowQueryTrendPoint, error) {
	rangeWhere, rangeArgs := r.hourlyRangeWhere("h", rng)
	query := `SELECT h.bucket_hour, ` + slowQueryDisplayStatusSQL + ` AS display_status,
		SUM(h.cnt) AS cnt, SUM(h.sum_duration_ms) / 1000 AS total_sec
		FROM slow_query_hourly h
		INNER JOIN slow_query_patterns p ON p.pattern_hash = h.pattern_hash
		WHERE ` + rangeWhere
	args := append(displayStatusArgs(rng), rangeArgs...)
	if hashPrefix != "" {
		query += ` AND h.pattern_hash LIKE ?`
		args = append(args, hashPrefix+"%")
	}
	query += ` GROUP BY h.bucket_hour, display_status ORDER BY h.bucket_hour, display_status`

	var items []model.SlowQueryTrendPoint
	if err := r.db.SelectContext(ctx, &items, query, args...); err != nil {
		return nil, err
	}
	for i := range items {
		items[i].BucketHour = items[i].BucketHour.UTC()
		items[i].TotalSec = roundSlowQuerySec(items[i].TotalSec)
	}
	return nonNilSlice(items), nil
}

// DailyNew counts patterns first seen per UTC+8 day within the range.
func (r *SlowQueryRepo) DailyNew(ctx context.Context, rng SlowQueryRange) ([]model.SlowQueryDailyNew, error) {
	// A pattern that only excluded accounts or clusters produced is not a new pattern anyone has to look at.
	exclusion, exclusionArgs := slowQueryExclusionWhere("h", rng)
	seenElsewhere := ""
	if exclusion != "" {
		seenElsewhere = ` AND EXISTS (SELECT 1 FROM slow_query_hourly h WHERE h.pattern_hash = p.pattern_hash` + exclusion + `)`
	}
	query := `SELECT DATE_FORMAT(p.first_seen + INTERVAL 8 HOUR, '%Y-%m-%d') AS day, COUNT(*) AS count
		FROM slow_query_patterns p
		WHERE p.first_seen >= ? AND p.first_seen < ?` + seenElsewhere + `
		GROUP BY day ORDER BY day`
	var items []model.SlowQueryDailyNew
	if err := r.db.SelectContext(ctx, &items, query, append([]any{rng.From.UTC(), rng.To.UTC()}, exclusionArgs...)...); err != nil {
		return nil, err
	}
	return nonNilSlice(items), nil
}

// Clusters lists clusters with slow queries in the range.
func (r *SlowQueryRepo) Clusters(ctx context.Context, rng SlowQueryRange) ([]string, error) {
	rangeWhere, rangeArgs := r.hourlyRangeWhere("h", rng)
	var items []string
	err := r.db.SelectContext(ctx, &items, `SELECT DISTINCT h.cluster_identifier FROM slow_query_hourly h
		WHERE `+rangeWhere+` ORDER BY h.cluster_identifier`, rangeArgs...)
	if err != nil {
		return nil, err
	}
	return nonNilSlice(items), nil
}

type slowQueryPatternRow struct {
	PatternHash     string         `db:"pattern_hash"`
	Engine          string         `db:"engine"`
	Status          string         `db:"status"`
	DisplayStatus   string         `db:"display_status"`
	Owner           string         `db:"owner"`
	TicketURL       string         `db:"ticket_url"`
	Note            string         `db:"note"`
	MuteUntil       sql.NullTime   `db:"mute_until"`
	ResolvedAt      sql.NullTime   `db:"resolved_at"`
	FirstSeen       time.Time      `db:"first_seen"`
	LastSeen        time.Time      `db:"last_seen"`
	Cnt             int64          `db:"cnt"`
	TotalSec        float64        `db:"total_sec"`
	AvgSec          float64        `db:"avg_sec"`
	MaxSec          float64        `db:"max_sec"`
	ActiveHours     int64          `db:"active_hours"`
	Clusters        string         `db:"clusters"`
	Users           string         `db:"users"`
	Appeared        bool           `db:"appeared"`
	QueryPreview    string         `db:"query_preview"`
	QueryPattern    sql.NullString `db:"query_pattern"`
	SampleQuery     sql.NullString `db:"sample_query"`
	StatusUpdatedAt sql.NullTime   `db:"status_updated_at"`
	StatusUpdatedBy sql.NullString `db:"status_updated_by"`
}

// patternBaseSQL selects patterns (alias p) joined with their range stats
// (alias s). cluster narrows the stats to one cluster; detail adds full SQL.
func (r *SlowQueryRepo) patternBaseSQL(rng SlowQueryRange, cluster string, detail bool) (string, []any) {
	rangeWhere, rangeArgs := r.hourlyRangeWhere("h", rng)
	stats := `SELECT h.pattern_hash, SUM(h.cnt) AS cnt, SUM(h.sum_duration_ms) / 1000 AS total_sec,
			MAX(h.max_duration_ms) / 1000 AS max_sec, COUNT(DISTINCT h.bucket_hour) AS active_hours,
			GROUP_CONCAT(DISTINCT h.cluster_identifier ORDER BY h.cluster_identifier SEPARATOR ',') AS clusters,
			GROUP_CONCAT(DISTINCT h.db_user ORDER BY h.db_user SEPARATOR ',') AS users
		FROM slow_query_hourly h WHERE ` + rangeWhere
	statsArgs := rangeArgs
	if cluster != "" {
		stats += ` AND h.cluster_identifier = ?`
		statsArgs = append(statsArgs, cluster)
	}
	stats += ` GROUP BY h.pattern_hash`

	detailCols := ""
	if detail {
		detailCols = `, p.query_pattern, p.sample_query, p.status_updated_at, p.status_updated_by`
	}
	query := `SELECT p.pattern_hash, COALESCE(p.engine, '') AS engine, p.status,
		` + slowQueryDisplayStatusSQL + ` AS display_status,
		COALESCE(p.owner, '') AS owner, COALESCE(p.ticket_url, '') AS ticket_url, COALESCE(p.note, '') AS note,
		p.mute_until, p.resolved_at, p.first_seen, p.last_seen,
		COALESCE(s.cnt, 0) AS cnt, COALESCE(s.total_sec, 0) AS total_sec,
		CASE WHEN COALESCE(s.cnt, 0) > 0 THEN s.total_sec / s.cnt ELSE 0 END AS avg_sec,
		COALESCE(s.max_sec, 0) AS max_sec, COALESCE(s.active_hours, 0) AS active_hours,
		COALESCE(s.clusters, '') AS clusters, COALESCE(s.users, '') AS users,
		s.pattern_hash IS NOT NULL AS appeared,
		LEFT(COALESCE(p.query_pattern, ''), 300) AS query_preview` + detailCols + `
		FROM slow_query_patterns p
		LEFT JOIN (` + stats + `) s ON s.pattern_hash = p.pattern_hash`
	return query, append(displayStatusArgs(rng), statsArgs...)
}

// buildPatternListSQL returns the count and page queries for ListPatterns.
// Patterns must appear in the range, except optimizing/regressed ones which
// stay visible with zero stats (unless a cluster filter is applied, because a
// pattern without rows cannot be attributed to any cluster).
func (r *SlowQueryRepo) buildPatternListSQL(rng SlowQueryRange, f SlowQueryPatternFilter) (countSQL string, listSQL string, args []any, pageArgs []any) {
	base, args := r.patternBaseSQL(rng, f.Cluster, false)
	if f.Cluster != "" {
		base += ` WHERE s.pattern_hash IS NOT NULL`
	} else {
		base += ` WHERE (s.pattern_hash IS NOT NULL OR p.status IN ('optimizing', 'regressed'))`
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		if SlowQueryHashPrefixPattern.MatchString(q) {
			base += ` AND p.pattern_hash LIKE ?`
			args = append(args, q+"%")
		} else {
			base += ` AND p.query_pattern LIKE ?`
			args = append(args, "%"+escapeSlowQueryLike(q)+"%")
		}
	}
	outerWhere := ""
	if len(f.DisplayStatuses) > 0 {
		outerWhere = ` WHERE x.display_status IN (?` + strings.Repeat(", ?", len(f.DisplayStatuses)-1) + `)`
		for _, status := range f.DisplayStatuses {
			args = append(args, status)
		}
	}
	sortCol, ok := SlowQuerySortColumns[f.Sort]
	if !ok {
		sortCol = SlowQuerySortColumns["total_sec"]
	}
	countSQL = `SELECT COUNT(*) FROM (` + base + `) x` + outerWhere
	listSQL = `SELECT * FROM (` + base + `) x` + outerWhere + ` ORDER BY ` + sortCol + ` DESC, x.pattern_hash LIMIT ? OFFSET ?`
	return countSQL, listSQL, args, []any{f.Limit, f.Offset}
}

func (r *SlowQueryRepo) ListPatterns(ctx context.Context, rng SlowQueryRange, f SlowQueryPatternFilter) ([]model.SlowQueryPattern, int64, error) {
	countSQL, listSQL, args, pageArgs := r.buildPatternListSQL(rng, f)
	var total int64
	if err := r.db.GetContext(ctx, &total, countSQL, args...); err != nil {
		return nil, 0, err
	}
	var rows []slowQueryPatternRow
	if err := r.db.SelectContext(ctx, &rows, listSQL, append(append([]any{}, args...), pageArgs...)...); err != nil {
		return nil, 0, err
	}
	items := make([]model.SlowQueryPattern, 0, len(rows))
	for _, row := range rows {
		items = append(items, row.toModel(rng))
	}
	return items, total, nil
}

// GetPattern returns nil when the pattern does not exist.
func (r *SlowQueryRepo) GetPattern(ctx context.Context, rng SlowQueryRange, hash string) (*model.SlowQueryPatternDetail, error) {
	query, args := r.patternBaseSQL(rng, "", true)
	query += ` WHERE p.pattern_hash = ?`
	args = append(args, hash)
	var row slowQueryPatternRow
	if err := r.db.GetContext(ctx, &row, query, args...); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return &model.SlowQueryPatternDetail{
		SlowQueryPattern: row.toModel(rng),
		QueryPattern:     row.QueryPattern.String,
		SampleQuery:      row.SampleQuery.String,
		StatusUpdatedAt:  nullTimeUTC(row.StatusUpdatedAt),
		StatusUpdatedBy:  row.StatusUpdatedBy.String,
	}, nil
}

func (r *SlowQueryRepo) PatternTrend(ctx context.Context, rng SlowQueryRange, hash string) ([]model.SlowQueryPatternTrendPoint, error) {
	rangeWhere, rangeArgs := r.hourlyRangeWhere("h", rng)
	query := `SELECT h.bucket_hour, SUM(h.cnt) AS cnt, SUM(h.sum_duration_ms) / 1000 AS total_sec, MAX(h.max_duration_ms) / 1000 AS max_sec
		FROM slow_query_hourly h
		WHERE h.pattern_hash = ? AND ` + rangeWhere + `
		GROUP BY h.bucket_hour ORDER BY h.bucket_hour`
	var items []model.SlowQueryPatternTrendPoint
	if err := r.db.SelectContext(ctx, &items, query, append([]any{hash}, rangeArgs...)...); err != nil {
		return nil, err
	}
	for i := range items {
		items[i].BucketHour = items[i].BucketHour.UTC()
		items[i].TotalSec = roundSlowQuerySec(items[i].TotalSec)
		items[i].MaxSec = roundSlowQuerySec(items[i].MaxSec)
	}
	return nonNilSlice(items), nil
}

// UpdateStatus applies a governance change and returns the previous status.
// Callers enforce the status rules (see slowQueryStatusUpdate in handler).
func (r *SlowQueryRepo) UpdateStatus(ctx context.Context, hash string, u SlowQueryStatusUpdate) (string, error) {
	var oldStatus string
	err := r.db.GetContext(ctx, &oldStatus, `SELECT status FROM slow_query_patterns WHERE pattern_hash = ?`, hash)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrSlowQueryPatternNotFound
	}
	if err != nil {
		return "", err
	}
	query, args := r.buildStatusUpdateSQL(hash, u)
	if _, err := r.db.ExecContext(ctx, query, args...); err != nil {
		return "", err
	}
	return oldStatus, nil
}

func (r *SlowQueryRepo) buildStatusUpdateSQL(hash string, u SlowQueryStatusUpdate) (string, []any) {
	now := u.Now.UTC()
	sets := []string{"status = ?", "status_updated_at = ?", "status_updated_by = ?", "mute_until = ?"}
	var muteUntil any
	if u.MuteUntil != nil {
		muteUntil = u.MuteUntil.UTC()
	}
	args := []any{u.Status, now, u.UpdatedBy, muteUntil}
	if u.Status == model.SlowQueryStatusResolved {
		sets = append(sets, "resolved_at = ?")
		args = append(args, now)
	}
	if u.Owner != nil {
		sets = append(sets, "owner = ?")
		args = append(args, *u.Owner)
	}
	if u.TicketURL != nil {
		sets = append(sets, "ticket_url = ?")
		args = append(args, *u.TicketURL)
	}
	if u.Note != nil {
		sets = append(sets, "note = ?")
		args = append(args, *u.Note)
	}
	args = append(args, hash)
	return `UPDATE slow_query_patterns SET ` + strings.Join(sets, ", ") + ` WHERE pattern_hash = ?`, args
}

func (row slowQueryPatternRow) toModel(rng SlowQueryRange) model.SlowQueryPattern {
	return model.SlowQueryPattern{
		PatternHash:    row.PatternHash,
		Engine:         row.Engine,
		Status:         row.Status,
		DisplayStatus:  row.DisplayStatus,
		Owner:          row.Owner,
		TicketURL:      row.TicketURL,
		Note:           row.Note,
		MuteUntil:      nullTimeUTC(row.MuteUntil),
		ResolvedAt:     nullTimeUTC(row.ResolvedAt),
		FirstSeen:      row.FirstSeen.UTC(),
		LastSeen:       row.LastSeen.UTC(),
		Clusters:       splitSlowQueryList(row.Clusters),
		Users:          splitSlowQueryList(row.Users),
		Cnt:            row.Cnt,
		TotalSec:       roundSlowQuerySec(row.TotalSec),
		AvgSec:         roundSlowQuerySec(row.AvgSec),
		MaxSec:         roundSlowQuerySec(row.MaxSec),
		ActiveHours:    row.ActiveHours,
		PersistencePct: SlowQueryPersistencePct(row.ActiveHours, rng.To.Sub(rng.From)),
		QueryPreview:   row.QueryPreview,
	}
}

// SlowQueryPersistencePct = round(active_hours / max(range hours, 1) * 100), capped at 100.
func SlowQueryPersistencePct(activeHours int64, window time.Duration) int64 {
	hours := math.Max(window.Hours(), 1)
	pct := int64(math.Round(float64(activeHours) / hours * 100))
	if pct > 100 {
		return 100
	}
	return pct
}

func roundSlowQuerySec(v float64) float64 {
	return math.Round(v*100) / 100
}

func nullTimeUTC(v sql.NullTime) *time.Time {
	if !v.Valid {
		return nil
	}
	t := v.Time.UTC()
	return &t
}

func splitSlowQueryList(v string) []string {
	if v == "" {
		return []string{}
	}
	return strings.Split(v, ",")
}

func escapeSlowQueryLike(v string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(v)
}

func nonNilSlice[T any](items []T) []T {
	if items == nil {
		return []T{}
	}
	return items
}
