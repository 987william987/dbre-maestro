package toolexec

import (
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A password with quotes, backslashes or newlines must not break out of its
// value and inject extra option lines into the defaults file the tool reads.
func TestRenderClientConfigEscapesValues(t *testing.T) {
	got := RenderClientConfig("db.example", 3306, "maestro", "p\"a\\ss\nhost=evil")
	want := "[client]\nhost=\"db.example\"\nport=3306\nuser=\"maestro\"\npassword=\"p\\\"a\\\\ss\\nhost=evil\"\n"
	if got != want {
		t.Fatalf("config=%q, want %q", got, want)
	}
	if strings.Count(got, "\nhost=") != 1 {
		t.Fatalf("password injected an extra host line: %q", got)
	}
}

// Tools inherit the server environment; secrets such as DB or AWS credentials must not leak into them.
func TestSanitizedEnvironmentDropsSecretLikeVariables(t *testing.T) {
	t.Setenv("MAESTRO_DB_PASSWORD", "x")
	t.Setenv("LARK_APP_SECRET", "x")
	t.Setenv("AWS_SESSION_TOKEN", "x")
	t.Setenv("MAESTRO_SAFE_SETTING", "kept")
	env := strings.Join(SanitizedEnvironment(), "\n")
	for _, key := range []string{"MAESTRO_DB_PASSWORD=", "LARK_APP_SECRET=", "AWS_SESSION_TOKEN="} {
		if strings.Contains(env, key) {
			t.Fatalf("%s leaked into tool environment", key)
		}
	}
	if !strings.Contains(env, "MAESTRO_SAFE_SETTING=kept") {
		t.Fatal("non-secret variable was dropped")
	}
}

// Tool output is persisted and shown in the UI; the connection password must never appear there.
func TestRedactRemovesPasswordAndKeepsOtherText(t *testing.T) {
	if got := Redact("DSN p=hunter2 failed; retry hunter2", "hunter2"); got != "DSN p=[REDACTED] failed; retry [REDACTED]" {
		t.Fatalf("redact=%q", got)
	}
	if got := Redact("no password configured", ""); got != "no password configured" {
		t.Fatalf("empty password changed output: %q", got)
	}
}

// Perl tools spawn children; terminating only the parent would leave a child still writing to the database.
func TestTerminateProcessGroupKillsChildren(t *testing.T) {
	cmd := exec.Command("sh", "-c", "sleep 30 & echo $!; wait")
	cmd.SysProcAttr = ProcessGroupAttr()
	out := NewTailBuffer(1024)
	cmd.Stdout = out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	deadline := time.Now().Add(2 * time.Second)
	for strings.TrimSpace(out.String()) == "" && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	childPID := strings.TrimSpace(out.String())
	if childPID == "" {
		t.Fatal("child pid was not reported")
	}
	// Grace is longer than the wait below, so the group must exit on SIGTERM itself, not on the SIGKILL fallback.
	if err := TerminateProcessGroup(cmd.Process.Pid, done, 10*time.Second); err != nil {
		t.Fatalf("terminate: %v", err)
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("process group did not exit")
	}
	var pid int
	for _, c := range childPID {
		pid = pid*10 + int(c-'0')
	}
	time.Sleep(100 * time.Millisecond)
	if err := syscall.Kill(pid, 0); err == nil {
		_ = syscall.Kill(pid, syscall.SIGKILL)
		t.Fatalf("child %d survived process group termination", pid)
	}
	// Terminating an already-exited group must not report an error.
	if err := TerminateProcessGroup(cmd.Process.Pid, done, time.Second); err != nil {
		t.Fatalf("terminate exited group: %v", err)
	}
}

// Long archive runs print far more than we store; the start (options) and the
// end (statistics, exit reason) are what an operator needs afterwards.
func TestHeadTailBufferKeepsStartAndEnd(t *testing.T) {
	small := NewHeadTailBuffer(16)
	_, _ = small.Write([]byte("short output"))
	if small.Head() != "short output" || small.Tail() != "" {
		t.Fatalf("small head=%q tail=%q", small.Head(), small.Tail())
	}
	big := NewHeadTailBuffer(16)
	_, _ = big.Write([]byte("Source: h=db,D=app\n"))
	for i := 0; i < 1000; i++ {
		_, _ = big.Write([]byte("progress line\n"))
	}
	_, _ = big.Write([]byte("Exiting because\n"))
	if big.Head() != "Source: h=db,D=a" || big.Tail() != "Exiting because\n" {
		t.Fatalf("big head=%q tail=%q", big.Head(), big.Tail())
	}
}
