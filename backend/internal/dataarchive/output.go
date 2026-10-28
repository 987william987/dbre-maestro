package dataarchive

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/dbre-maestro/maestro/internal/model"
)

// Error codes for runs that ended without archiving everything.
const (
	RunRetriesExceeded   = "retries_exceeded"
	RunUnknownExitReason = "unknown_exit_reason"
	RunToolExitNonzero   = "tool_exit_nonzero"
)

var (
	// pt-archiver --progress: printf("%19s %7d %7d\n", time, elapsed, count)
	progressLine   = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\s+\d+\s+(\d+)$`)
	progressHeader = regexp.MustCompile(`^TIME\s+ELAPSED\s+COUNT$`)
	statisticsLine = regexp.MustCompile(`(?m)^(SELECT|INSERT|DELETE) (\d+)$`)
)

// ParseProgressLine returns the archived row count from a --progress line.
func ParseProgressLine(line string) (uint64, bool) {
	match := progressLine.FindStringSubmatch(strings.TrimSpace(line))
	if match == nil {
		return 0, false
	}
	count, err := strconv.ParseUint(match[1], 10, 64)
	return count, err == nil
}

// Statistics holds the --statistics row counts.
type Statistics struct {
	Selected, Inserted, Deleted *uint64
}

func ParseStatistics(output string) Statistics {
	var stats Statistics
	for _, match := range statisticsLine.FindAllStringSubmatch(output, -1) {
		count, err := strconv.ParseUint(match[2], 10, 64)
		if err != nil {
			continue
		}
		switch match[1] {
		case "SELECT":
			stats.Selected = &count
		case "INSERT":
			stats.Inserted = &count
		case "DELETE":
			stats.Deleted = &count
		}
	}
	return stats
}

// ParseWhyQuit returns the --why-quit line, or "" when there is none.
func ParseWhyQuit(output string) string {
	lines := strings.Split(output, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if line := strings.TrimSpace(lines[i]); strings.HasPrefix(line, "Exiting because ") {
			return line
		}
	}
	return ""
}

// IsNoRowsExit reports pt-archiver 3.7.1's early return when the first SELECT
// matches nothing: it prints only the --progress header and a zero count and
// skips --statistics and --why-quit. Any other output is not this case.
func IsNoRowsExit(output string) bool {
	sawZero := false
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || progressHeader.MatchString(line) {
			continue
		}
		count, ok := ParseProgressLine(line)
		if !ok || count != 0 {
			return false
		}
		sawZero = true
	}
	return sawZero
}

// Outcome is the terminal status of a run derived from pt-archiver's exit.
type Outcome struct {
	Status    string
	ErrorCode string
}

// ClassifyExit maps pt-archiver's exit to a run status. pt-archiver 3.7.1
// returns 0 for "no more rows", "time exceeded", "sentinel" and "retries
// exceeded" alike, so the --why-quit line decides; anything unrecognised is a
// failure rather than a silent success. noRows is IsNoRowsExit, the one exit
// that legitimately prints no --why-quit line.
func ClassifyExit(exitCode int, whyQuit string, noRows bool) Outcome {
	if exitCode != 0 {
		return Outcome{Status: model.DataArchiveRunFailed, ErrorCode: RunToolExitNonzero}
	}
	switch {
	case whyQuit == "Exiting because there are no more rows.", whyQuit == "" && noRows:
		return Outcome{Status: model.DataArchiveRunSucceeded}
	case whyQuit == "Exiting because time exceeded.":
		return Outcome{Status: model.DataArchiveRunTimeLimitReached}
	case strings.HasPrefix(whyQuit, "Exiting because sentinel file ") && strings.HasSuffix(whyQuit, " exists."):
		return Outcome{Status: model.DataArchiveRunStopped}
	case whyQuit == "Exiting because retries exceeded.":
		return Outcome{Status: model.DataArchiveRunFailed, ErrorCode: RunRetriesExceeded}
	default:
		return Outcome{Status: model.DataArchiveRunFailed, ErrorCode: RunUnknownExitReason}
	}
}
