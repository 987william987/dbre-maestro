package handler

import (
	"log/slog"
	"time"
)

type requestPhaseTimings struct {
	startedAt  time.Time
	phaseAt    time.Time
	attributes []any
}

func newRequestPhaseTimings() *requestPhaseTimings {
	now := time.Now()
	return &requestPhaseTimings{startedAt: now, phaseAt: now}
}

func (t *requestPhaseTimings) mark(name string) {
	now := time.Now()
	t.attributes = append(t.attributes, name+"_ms", now.Sub(t.phaseAt).Milliseconds())
	t.phaseAt = now
}

func (t *requestPhaseTimings) log(message, outcome string, attributes ...any) {
	fields := make([]any, 0, len(t.attributes)+len(attributes)+4)
	fields = append(fields, t.attributes...)
	fields = append(fields, attributes...)
	fields = append(fields, "outcome", outcome, "total_duration_ms", time.Since(t.startedAt).Milliseconds())
	slog.Info(message, fields...)
}
