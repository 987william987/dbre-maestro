package handler

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// Per-user guards for SQL Editor /api/query. max_execution_time only caps a single statement;
// a client (e.g. a bot) sending many short-but-heavy queries back to back can still saturate a
// replica, so we also cap how many queries one user may run at once and per minute.
// Limits come from platform settings on every request so admins can tune them without a restart.
const (
	defaultSQLEditorMaxConcurrentQueriesPerUser = 2
	defaultSQLEditorQueriesPerMinutePerUser     = 10
	sqlEditorQueryRateWindow                    = time.Minute
)

type sqlEditorQueryLimits struct {
	MaxConcurrent int
	PerMinute     int
}

func (h *QueryHandler) loadSQLEditorQueryLimits(ctx context.Context) sqlEditorQueryLimits {
	limits := sqlEditorQueryLimits{
		MaxConcurrent: defaultSQLEditorMaxConcurrentQueriesPerUser,
		PerMinute:     defaultSQLEditorQueriesPerMinutePerUser,
	}
	if h.settings == nil {
		return limits
	}
	platformSettings, err := h.settings.Get(ctx)
	if err != nil || platformSettings == nil {
		return limits
	}
	if platformSettings.SQLEditorMaxConcurrentQueriesPerUser > 0 {
		limits.MaxConcurrent = platformSettings.SQLEditorMaxConcurrentQueriesPerUser
	}
	if platformSettings.SQLEditorQueriesPerMinutePerUser > 0 {
		limits.PerMinute = platformSettings.SQLEditorQueriesPerMinutePerUser
	}
	return limits
}

// userQueryLimiter tracks running queries and recent query starts per user, in memory per replica.
type userQueryLimiter struct {
	mu      sync.Mutex
	active  map[uint64]int
	history map[uint64][]time.Time
}

func newUserQueryLimiter() *userQueryLimiter {
	return &userQueryLimiter{active: make(map[uint64]int), history: make(map[uint64][]time.Time)}
}

// admit reserves a slot for userID under limits. On success the returned release must be called
// when the query finishes; on rejection it returns the audit reason and user-facing message.
func (l *userQueryLimiter) admit(userID uint64, limits sqlEditorQueryLimits, now time.Time) (release func(), reason string, message string) {
	if l == nil {
		return func() {}, "", ""
	}
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.active[userID] >= limits.MaxConcurrent {
		return nil, "query_concurrency_limit", fmt.Sprintf("Too many running queries: at most %d queries per user can run at the same time. Please wait for a running query to finish.", limits.MaxConcurrent)
	}

	cutoff := now.Add(-sqlEditorQueryRateWindow)
	recent := l.history[userID][:0]
	for _, startedAt := range l.history[userID] {
		if startedAt.After(cutoff) {
			recent = append(recent, startedAt)
		}
	}
	if len(recent) >= limits.PerMinute {
		l.history[userID] = recent
		return nil, "query_rate_limit", fmt.Sprintf("Query rate limit exceeded: at most %d queries per minute per user. Please try again later.", limits.PerMinute)
	}
	l.history[userID] = append(recent, now)
	l.active[userID]++

	var once sync.Once
	return func() {
		once.Do(func() {
			l.mu.Lock()
			defer l.mu.Unlock()
			if l.active[userID] <= 1 {
				delete(l.active, userID)
				return
			}
			l.active[userID]--
		})
	}, "", ""
}
