// Package dataarchive runs pt-archiver data archive tasks.
// See docs/specs/active/20261020-data-archive-spec.md.
package dataarchive

import (
	"context"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/dbre-maestro/maestro/internal/toolexec"
)

// BinaryPath is where the runtime image installs pt-archiver.
const BinaryPath = "/usr/local/bin/pt-archiver"

const versionTimeout = 10 * time.Second

var versionPattern = regexp.MustCompile(`^pt-archiver\s+(\d+(?:\.\d+)+)$`)

type Readiness struct {
	Available bool   `json:"available"`
	Version   string `json:"version,omitempty"`
}

// ToolReadiness reports whether the pt-archiver binary at path runs and which
// version it is. Raw output and the path are never returned to callers.
func ToolReadiness(ctx context.Context, path string) Readiness {
	if strings.TrimSpace(path) == "" {
		return Readiness{}
	}
	versionCtx, cancel := context.WithTimeout(ctx, versionTimeout)
	defer cancel()
	output := toolexec.NewTailBuffer(4096)
	cmd := exec.CommandContext(versionCtx, path, "--version")
	cmd.Env = toolexec.SanitizedEnvironment()
	cmd.Stdout, cmd.Stderr = output, output
	if err := cmd.Run(); err != nil {
		return Readiness{}
	}
	match := versionPattern.FindStringSubmatch(strings.TrimSpace(output.String()))
	if match == nil {
		return Readiness{}
	}
	return Readiness{Available: true, Version: match[1]}
}

// KnownReadiness returns a readiness check that does not start pt-archiver on
// every call. The tool is part of the image and cannot change while the
// process runs: when the image's Percona Toolkit version is given, that is the
// answer; otherwise (running outside the image) the tool is started once and
// the result kept for the life of the process.
func KnownReadiness(bundledVersion string) func(context.Context, string) Readiness {
	bundledVersion = strings.TrimSpace(bundledVersion)
	var (
		once  sync.Once
		value Readiness
	)
	return func(ctx context.Context, path string) Readiness {
		if strings.TrimSpace(path) == "" {
			return Readiness{}
		}
		if bundledVersion != "" {
			return Readiness{Available: true, Version: bundledVersion}
		}
		// Kept for the process lifetime, so it must not depend on whether the
		// first caller's request gets cancelled.
		once.Do(func() { value = ToolReadiness(context.WithoutCancel(ctx), path) })
		return value
	}
}
