package model

import (
	"encoding/json"
	"time"
)

// Slow query governance statuses stored in <schema>.slow_query_patterns.status.
// See docs/specs/active/slow-query-governance.md.
const (
	SlowQueryStatusNew        = "new"
	SlowQueryStatusOptimizing = "optimizing"
	SlowQueryStatusKnown      = "known"
	SlowQueryStatusResolved   = "resolved"
	SlowQueryStatusRegressed  = "regressed"

	// Display-only statuses derived from status + time range.
	SlowQueryDisplayUntriaged   = "untriaged"
	SlowQueryDisplayMuteExpired = "mute_expired"
)

// SlowQueryDisplayStatuses lists every display_status in UI order.
var SlowQueryDisplayStatuses = []string{
	SlowQueryStatusNew,
	SlowQueryDisplayUntriaged,
	SlowQueryStatusOptimizing,
	SlowQueryStatusKnown,
	SlowQueryDisplayMuteExpired,
	SlowQueryStatusResolved,
	SlowQueryStatusRegressed,
}

type SlowQuerySummary struct {
	Counts   map[string]int64 `json:"counts"`
	TotalCnt int64            `json:"total_cnt"`
	TotalSec float64          `json:"total_sec"`
}

type SlowQueryTrendPoint struct {
	BucketHour    time.Time `json:"bucket_hour" db:"bucket_hour"`
	DisplayStatus string    `json:"display_status" db:"display_status"`
	Cnt           int64     `json:"cnt" db:"cnt"`
	TotalSec      float64   `json:"total_sec" db:"total_sec"`
}

type SlowQueryDailyNew struct {
	Day   string `json:"day" db:"day"`
	Count int64  `json:"count" db:"count"`
}

type SlowQueryPattern struct {
	PatternHash    string     `json:"pattern_hash"`
	Engine         string     `json:"engine"`
	Status         string     `json:"status"`
	DisplayStatus  string     `json:"display_status"`
	Owner          string     `json:"owner"`
	TicketURL      string     `json:"ticket_url"`
	Note           string     `json:"note"`
	MuteUntil      *time.Time `json:"mute_until"`
	ResolvedAt     *time.Time `json:"resolved_at"`
	FirstSeen      time.Time  `json:"first_seen"`
	LastSeen       time.Time  `json:"last_seen"`
	Clusters       []string   `json:"clusters"`
	Users          []string   `json:"users"`
	Cnt            int64      `json:"cnt"`
	TotalSec       float64    `json:"total_sec"`
	AvgSec         float64    `json:"avg_sec"`
	MaxSec         float64    `json:"max_sec"`
	ActiveHours    int64      `json:"active_hours"`
	PersistencePct int64      `json:"persistence_pct"`
	QueryPreview   string     `json:"query_preview"`
}

type SlowQueryPatternDetail struct {
	SlowQueryPattern
	QueryPattern    string     `json:"query_pattern"`
	SampleQuery     string     `json:"sample_query"`
	StatusUpdatedAt *time.Time `json:"status_updated_at"`
	StatusUpdatedBy string     `json:"status_updated_by"`
}

type SlowQueryPatternTrendPoint struct {
	BucketHour time.Time `json:"bucket_hour" db:"bucket_hour"`
	Cnt        int64     `json:"cnt" db:"cnt"`
	TotalSec   float64   `json:"total_sec" db:"total_sec"`
	MaxSec     float64   `json:"max_sec" db:"max_sec"`
}

// Slow query governance jobs (docs/specs/active/20261126-slow-query-governance-migration-spec.md).
const (
	SlowQueryJobRollup       = "rollup"
	SlowQueryJobDailyDigest  = "daily_digest"
	SlowQueryJobWeeklyDigest = "weekly_digest"

	SlowQueryJobRunRunning = "running"
	SlowQueryJobRunSuccess = "success"
	SlowQueryJobRunFailed  = "failed"
)

// SlowQueryJobSettings are the slow query job toggles stored in platform_settings.
type SlowQueryJobSettings struct {
	RollupEnabled        bool     `json:"rollup_enabled"`
	DailyDigestEnabled   bool     `json:"daily_digest_enabled"`
	WeeklyDigestEnabled  bool     `json:"weekly_digest_enabled"`
	DailyChatID          string   `json:"daily_chat_id"`
	WeeklyChatID         string   `json:"weekly_chat_id"`
	ExcludedUsers        []string `json:"excluded_users"`
	ExcludedClusters     []string `json:"excluded_clusters"`
	GrafanaDatasourceUID string   `json:"grafana_datasource_uid"`
}

// SlowQueryDigestStat is one pattern's numbers for a digest window, ported from
// aurora_monitor's PatternStat ("Window" is the 24h / 7d window of the digest).
type SlowQueryDigestStat struct {
	PatternHash   string     `db:"pattern_hash"`
	Engine        string     `db:"engine"`
	Status        string     `db:"status"`
	Owner         string     `db:"owner"`
	TicketURL     string     `db:"ticket_url"`
	Note          string     `db:"note"`
	MuteUntil     *time.Time `db:"mute_until"`
	FirstSeen     time.Time  `db:"first_seen"`
	LastSeen      time.Time  `db:"last_seen"`
	QueryPattern  string     `db:"query_pattern"`
	Clusters      string     `db:"clusters"`
	Users         string     `db:"users"`
	WindowCnt     int64      `db:"cnt_window"`
	WindowSumMs   float64    `db:"sum_ms_window"`
	WindowMaxMs   float64    `db:"max_ms_window"`
	PrevWindowCnt int64      `db:"cnt_prev_window"`
	ActiveHours7d int        `db:"hours_7d"`
}

// SlowQueryJobRun is one execution recorded in slow_query_job_runs.
type SlowQueryJobRun struct {
	ID           uint64           `db:"id" json:"id"`
	Job          string           `db:"job" json:"job"`
	PeriodKey    string           `db:"period_key" json:"period_key"`
	Status       string           `db:"status" json:"status"`
	TriggeredBy  string           `db:"triggered_by" json:"triggered_by"`
	StartedAt    time.Time        `db:"started_at" json:"started_at"`
	FinishedAt   *time.Time       `db:"finished_at" json:"finished_at"`
	Result       *json.RawMessage `db:"result_json" json:"result"` // NULL while running
	ErrorMessage *string          `db:"error_message" json:"error_message"`
}

// SlowQueryRollupResult describes one rollup run (stored as result_json).
type SlowQueryRollupResult struct {
	From             time.Time `json:"from"`
	To               time.Time `json:"to"`
	PatternsAffected int64     `json:"patterns_affected"`
	HourlyAffected   int64     `json:"hourly_affected"`
	Regressed        []string  `json:"regressed"`
}

// SlowQueryDigestResult describes one daily / weekly digest run (stored as result_json).
type SlowQueryDigestResult struct {
	From        time.Time `json:"from"`
	To          time.Time `json:"to"`
	ChatID      string    `json:"chat_id,omitempty"`
	MessageID   string    `json:"message_id,omitempty"`
	TotalCount  int64     `json:"total_count"`
	Regressed   int       `json:"regressed"`
	New         int       `json:"new"`
	Untriaged   int       `json:"untriaged"`
	MuteExpired int       `json:"mute_expired"`
	Optimizing  int       `json:"optimizing"`
	Known       int       `json:"known"`
}
