// Package dataarchive runs pt-archiver data archive tasks.
// See docs/specs/active/20261020-data-archive-spec.md.
package dataarchive

import (
	"context"
	"os/exec"
	"regexp"
	"strings"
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
