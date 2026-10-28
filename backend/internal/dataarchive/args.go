package dataarchive

import (
	"fmt"
	"strconv"
	"strings"
)

type Mode string

const (
	ModePurge             Mode = "purge"
	ModeMoveSameInstance  Mode = "move_same_instance"
	ModeMoveCrossInstance Mode = "move_cross_instance"
)

func (m Mode) Valid() bool {
	return m == ModePurge || m == ModeMoveSameInstance || m == ModeMoveCrossInstance
}

func (m Mode) IsMove() bool { return m == ModeMoveSameInstance || m == ModeMoveCrossInstance }

const (
	InvalidMode       = "invalid_mode"
	InvalidIdentifier = "invalid_identifier"
	InvalidOption     = "invalid_option"
)

// Defaults follow the spot_order cleanup script this feature replaces.
const (
	DefaultLimit         = 5000
	DefaultSleepCoef     = 0.1
	DefaultProgressEvery = 10000
)

// Options are the user-tunable pt-archiver throttling knobs.
type Options struct {
	Limit          int      `json:"limit"`
	SleepCoef      *float64 `json:"sleep_coef,omitempty"`
	SleepSeconds   *int     `json:"sleep_seconds,omitempty"`
	ProgressEvery  int      `json:"progress_every"`
	RunTimeMinutes int      `json:"run_time_minutes,omitempty"`
}

// WithDefaults fills unset knobs; sleep_coef applies only when sleep is unset.
func (o Options) WithDefaults() Options {
	if o.Limit == 0 {
		o.Limit = DefaultLimit
	}
	if o.ProgressEvery == 0 {
		o.ProgressEvery = DefaultProgressEvery
	}
	if o.SleepCoef == nil && o.SleepSeconds == nil {
		coef := DefaultSleepCoef
		o.SleepCoef = &coef
	}
	return o
}

func (o Options) Validate() error {
	invalid := func(format string, args ...any) error {
		return &ValidationError{Code: InvalidOption, Message: fmt.Sprintf(format, args...)}
	}
	switch {
	case o.Limit < 1 || o.Limit > 20000:
		return invalid("limit must be between 1 and 20000")
	case o.SleepCoef != nil && o.SleepSeconds != nil:
		return invalid("set either sleep_coef or sleep_seconds, not both")
	case o.SleepCoef != nil && (*o.SleepCoef < 0 || *o.SleepCoef > 5):
		return invalid("sleep_coef must be between 0 and 5")
	case o.SleepSeconds != nil && (*o.SleepSeconds < 0 || *o.SleepSeconds > 60):
		return invalid("sleep_seconds must be between 0 and 60")
	case o.ProgressEvery < 1:
		return invalid("progress_every must be positive")
	case o.RunTimeMinutes < 0 || o.RunTimeMinutes > 1440:
		return invalid("run_time_minutes must be between 0 and 1440")
	}
	return nil
}

// Endpoint is one side of an archive run. DefaultsFile holds the credentials.
type Endpoint struct {
	Host         string
	Port         uint16
	Database     string
	Table        string
	Index        string
	DefaultsFile string
}

// Invocation describes one pt-archiver process.
type Invocation struct {
	Mode   Mode
	Source Endpoint
	Dest   *Endpoint
	Where  string // already normalized by NormalizeWhere
	// Columns, for purge only, replaces --primary-key-only when an index is
	// chosen; see PurgeColumns.
	Columns      []string
	Options      Options
	SentinelPath string
	PIDPath      string
	DryRun       bool
}

// validDSNValue rejects values that would split or extend a pt-archiver DSN,
// whose parts are separated by "," and "=".
func validDSNValue(value string) bool {
	return value != "" && !strings.ContainsAny(value, ",=\n\r\t ")
}

func dsn(endpoint Endpoint, localInfile bool) (string, error) {
	for _, value := range []string{endpoint.Host, endpoint.Database, endpoint.Table, endpoint.DefaultsFile} {
		if !validDSNValue(value) {
			return "", &ValidationError{Code: InvalidIdentifier, Message: fmt.Sprintf("%q cannot be used in a pt-archiver DSN", value)}
		}
	}
	parts := []string{"h=" + endpoint.Host, "P=" + strconv.Itoa(int(endpoint.Port)), "D=" + endpoint.Database, "t=" + endpoint.Table, "F=" + endpoint.DefaultsFile}
	if endpoint.Index != "" {
		if !validDSNValue(endpoint.Index) {
			return "", &ValidationError{Code: InvalidIdentifier, Message: fmt.Sprintf("%q cannot be used in a pt-archiver DSN", endpoint.Index)}
		}
		parts = append(parts, "i="+endpoint.Index)
	}
	if localInfile {
		parts = append(parts, "L=1")
	}
	return strings.Join(parts, ","), nil
}

// BuildArgs returns the pt-archiver argv. Credentials stay in the defaults
// files; nothing secret appears here.
func BuildArgs(inv Invocation) ([]string, error) {
	if !inv.Mode.Valid() {
		return nil, &ValidationError{Code: InvalidMode, Message: "unknown archive mode"}
	}
	if (inv.Dest != nil) != inv.Mode.IsMove() {
		return nil, &ValidationError{Code: InvalidMode, Message: "destination is required for move modes only"}
	}
	options := inv.Options.WithDefaults()
	if err := options.Validate(); err != nil {
		return nil, err
	}
	source, err := dsn(inv.Source, false)
	if err != nil {
		return nil, err
	}
	args := []string{"--source", source, "--where", inv.Where,
		"--limit", strconv.Itoa(options.Limit), "--commit-each", "--charset", "utf8mb4",
		"--statistics", "--why-quit", "--progress", strconv.Itoa(options.ProgressEvery),
		"--no-version-check", "--no-safe-auto-increment", "--no-buffer-stdout"}
	if options.SleepSeconds != nil {
		args = append(args, "--sleep", strconv.Itoa(*options.SleepSeconds))
	} else {
		args = append(args, "--sleep-coef", strconv.FormatFloat(*options.SleepCoef, 'f', -1, 64))
	}
	if options.RunTimeMinutes > 0 {
		args = append(args, "--run-time", strconv.Itoa(options.RunTimeMinutes)+"m")
	}
	if inv.SentinelPath != "" {
		args = append(args, "--sentinel", inv.SentinelPath)
	}
	if inv.PIDPath != "" {
		args = append(args, "--pid", inv.PIDPath)
	}
	if inv.Mode == ModePurge {
		args = append(args, "--purge")
		if len(inv.Columns) == 0 {
			args = append(args, "--primary-key-only")
		} else {
			for _, column := range inv.Columns {
				if !validDSNValue(column) {
					return nil, &ValidationError{Code: InvalidIdentifier, Message: fmt.Sprintf("%q cannot be used in --columns", column)}
				}
			}
			args = append(args, "--columns", strings.Join(inv.Columns, ","))
		}
		args = append(args, "--bulk-delete")
	} else {
		dest, err := dsn(*inv.Dest, true)
		if err != nil {
			return nil, err
		}
		// --bulk-insert implies --bulk-delete: rows leave the source only after
		// LOAD DATA into the destination succeeded.
		args = append(args, "--dest", dest, "--bulk-insert")
	}
	if inv.DryRun {
		args = append(args, "--dry-run")
	}
	return args, nil
}
