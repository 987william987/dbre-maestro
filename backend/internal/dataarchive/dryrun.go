package dataarchive

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/dbre-maestro/maestro/internal/toolexec"
)

const (
	DryRunFailed  = "dry_run_failed"
	dryRunTimeout = 30 * time.Second
	dryRunOutput  = 64 * 1024
)

// Credential is a resolved connection endpoint with its password.
type Credential struct {
	Host     string
	Port     uint16
	User     string
	Password string
}

// DryRun runs pt-archiver --dry-run and returns the SQL statements it would
// execute: the first-batch SELECT, the next-batch SELECT, then DELETE and,
// for move modes, the LOAD DATA statement. pt-archiver connects to both sides
// to build them but changes nothing.
func DryRun(ctx context.Context, toolPath string, inv Invocation, source Credential, dest *Credential) ([]string, error) {
	workDir, err := os.MkdirTemp("", "maestro-data-archive-preview-*")
	if err != nil {
		return nil, fmt.Errorf("create dry-run work directory: %w", err)
	}
	defer os.RemoveAll(workDir)
	if err := os.Chmod(workDir, 0o700); err != nil {
		return nil, err
	}
	writeConfig := func(name string, c Credential) (string, error) {
		path := filepath.Join(workDir, name)
		return path, os.WriteFile(path, []byte(toolexec.RenderClientConfig(c.Host, c.Port, c.User, c.Password)), 0o600)
	}
	if inv.Source.DefaultsFile, err = writeConfig("source.cnf", source); err != nil {
		return nil, err
	}
	if inv.Dest != nil {
		if dest == nil {
			return nil, &ValidationError{Code: InvalidMode, Message: "destination credential is required"}
		}
		destEndpoint := *inv.Dest
		if destEndpoint.DefaultsFile, err = writeConfig("dest.cnf", *dest); err != nil {
			return nil, err
		}
		inv.Dest = &destEndpoint
	}
	inv.DryRun = true
	args, err := BuildArgs(inv)
	if err != nil {
		return nil, err
	}

	runCtx, cancel := context.WithTimeout(ctx, dryRunTimeout)
	defer cancel()
	stdout, stderr := toolexec.NewTailBuffer(dryRunOutput), toolexec.NewTailBuffer(dryRunOutput)
	cmd := exec.CommandContext(runCtx, toolPath, args...)
	cmd.Env = append(toolexec.SanitizedEnvironment(), "TMPDIR="+workDir)
	cmd.SysProcAttr = toolexec.ProcessGroupAttr()
	cmd.Stdout, cmd.Stderr = stdout, stderr
	if err := cmd.Run(); err != nil {
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
			return nil, &ValidationError{Code: DryRunFailed, Message: "pt-archiver is not available"}
		}
		passwords := []string{source.Password}
		if dest != nil {
			passwords = append(passwords, dest.Password)
		}
		return nil, &ValidationError{Code: DryRunFailed, Message: "pt-archiver --dry-run failed: " + lastLine(redactAll(stderr.String(), passwords))}
	}
	var statements []string
	for _, line := range strings.Split(stdout.String(), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			statements = append(statements, line)
		}
	}
	if len(statements) == 0 || !strings.HasPrefix(strings.ToUpper(statements[0]), "SELECT") {
		return nil, &ValidationError{Code: DryRunFailed, Message: "pt-archiver --dry-run returned no SELECT statement"}
	}
	return statements, nil
}

func redactAll(value string, passwords []string) string {
	for _, password := range passwords {
		value = toolexec.Redact(value, password)
	}
	return value
}

func lastLine(value string) string {
	lines := strings.Split(strings.TrimSpace(value), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}
