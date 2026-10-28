package dataarchive

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"github.com/dbre-maestro/maestro/internal/toolexec"
)

const (
	runOutputLimit = 64 * 1024
	killGrace      = 10 * time.Second
)

// ProcessRequest starts one pt-archiver run.
type ProcessRequest struct {
	ToolPath   string
	Invocation Invocation
	Source     Credential
	Dest       *Credential
	// OnLine receives each output line as it is printed (already redacted).
	OnLine func(string)
}

// ProcessResult is what a finished pt-archiver process left behind.
type ProcessResult struct {
	ExitCode   int
	WhyQuit    string
	NoRows     bool
	Statistics Statistics
	Head, Tail string
}

// Process is a running pt-archiver. Its work directory holds only control
// files: defaults files (0600), the sentinel, the pid file and --bulk-insert
// chunk files via TMPDIR. It is removed when the process ends.
type Process struct {
	cmd          *exec.Cmd
	workDir      string
	sentinelPath string
	passwords    []string
	output       *toolexec.HeadTailBuffer
	done         chan struct{}
	result       ProcessResult
	stopOnce     sync.Once
}

func StartProcess(req ProcessRequest) (*Process, error) {
	workDir, err := os.MkdirTemp("", "maestro-data-archive-run-*")
	if err != nil {
		return nil, fmt.Errorf("create run work directory: %w", err)
	}
	started := false
	defer func() {
		if !started {
			_ = os.RemoveAll(workDir)
		}
	}()
	if err := os.Chmod(workDir, 0o700); err != nil {
		return nil, err
	}
	writeConfig := func(name string, c Credential) (string, error) {
		path := filepath.Join(workDir, name)
		return path, os.WriteFile(path, []byte(toolexec.RenderClientConfig(c.Host, c.Port, c.User, c.Password)), 0o600)
	}
	inv := req.Invocation
	passwords := []string{req.Source.Password}
	if inv.Source.DefaultsFile, err = writeConfig("source.cnf", req.Source); err != nil {
		return nil, err
	}
	if inv.Dest != nil {
		if req.Dest == nil {
			return nil, &ValidationError{Code: InvalidMode, Message: "destination credential is required"}
		}
		dest := *inv.Dest
		if dest.DefaultsFile, err = writeConfig("dest.cnf", *req.Dest); err != nil {
			return nil, err
		}
		inv.Dest = &dest
		passwords = append(passwords, req.Dest.Password)
	}
	inv.SentinelPath = filepath.Join(workDir, "sentinel")
	inv.PIDPath = filepath.Join(workDir, "pt-archiver.pid")
	inv.DryRun = false
	args, err := BuildArgs(inv)
	if err != nil {
		return nil, err
	}

	reader, writer, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(req.ToolPath, args...)
	cmd.Env = append(toolexec.SanitizedEnvironment(), "TMPDIR="+workDir)
	cmd.SysProcAttr = toolexec.ProcessGroupAttr()
	cmd.Stdout, cmd.Stderr = writer, writer
	if err := cmd.Start(); err != nil {
		reader.Close()
		writer.Close()
		return nil, fmt.Errorf("start pt-archiver: %w", err)
	}
	// The child holds its own copy; keeping ours open would block EOF forever.
	writer.Close()
	started = true

	p := &Process{cmd: cmd, workDir: workDir, sentinelPath: inv.SentinelPath, passwords: passwords,
		output: toolexec.NewHeadTailBuffer(runOutputLimit), done: make(chan struct{})}
	go p.collect(reader, req.OnLine)
	return p, nil
}

func (p *Process) redact(value string) string {
	for _, password := range p.passwords {
		value = toolexec.Redact(value, password)
	}
	return value
}

func (p *Process) collect(reader *os.File, onLine func(string)) {
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := p.redact(scanner.Text())
		_, _ = p.output.Write([]byte(line + "\n"))
		if onLine != nil {
			onLine(line)
		}
	}
	reader.Close()
	exitCode := 0
	if err := p.cmd.Wait(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			exitCode = -1
		}
	}
	head, tail := p.output.Head(), p.output.Tail()
	all := head + tail
	p.result = ProcessResult{ExitCode: exitCode, WhyQuit: ParseWhyQuit(all), Statistics: ParseStatistics(all), Head: head, Tail: tail}
	if p.result.WhyQuit == "" && IsNoRowsExit(all) {
		var zero uint64
		p.result.NoRows = true
		p.result.Statistics = Statistics{Selected: &zero, Inserted: &zero, Deleted: &zero}
	}
	_ = os.RemoveAll(p.workDir)
	close(p.done)
}

// RequestStop creates the sentinel; pt-archiver finishes the current batch and exits.
func (p *Process) RequestStop() error {
	var err error
	p.stopOnce.Do(func() {
		var file *os.File
		file, err = os.OpenFile(p.sentinelPath, os.O_WRONLY|os.O_CREATE, 0o600)
		if err == nil {
			err = file.Close()
		}
	})
	return err
}

// Kill terminates the whole process group, for a stop that did not finish in time.
func (p *Process) Kill() error {
	return toolexec.TerminateProcessGroup(p.cmd.Process.Pid, p.done, killGrace)
}

// Done is closed once the process exited and its output was collected.
func (p *Process) Done() <-chan struct{} { return p.done }

func (p *Process) Result() ProcessResult { <-p.done; return p.result }
