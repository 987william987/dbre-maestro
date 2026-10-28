package dataarchive

import (
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func purgeProcessRequest(tool string, onLine func(string)) ProcessRequest {
	return ProcessRequest{
		ToolPath:   tool,
		Invocation: Invocation{Mode: ModePurge, Source: Endpoint{Host: "src.example", Port: 3306, Database: "app", Table: "orders"}, Where: "`status`=5"},
		Source:     Credential{Host: "src.example", Port: 3306, User: "rw", Password: "hunter2"},
		OnLine:     onLine,
	}
}

// fakeArchiver prints progress, waits for its sentinel or a fixed number of
// batches, then reports why it quit the way pt-archiver does.
const fakeArchiver = `
sentinel=""; prev=""
for arg in "$@"; do [ "$prev" = "--sentinel" ] && sentinel="$arg"; prev="$arg"; done
echo "$@" > "$TMPDIR/args"
echo "TIME                ELAPSED   COUNT"
i=0
while [ $i -lt ${FAKE_BATCHES:-3} ]; do
  if [ -f "$sentinel" ]; then echo "SELECT $i"; echo "INSERT 0"; echo "DELETE $i"; echo "Exiting because sentinel file $sentinel exists."; exit 0; fi
  i=$((i+1)); echo "2026-10-21T08:00:0$i       0    $((i*1000))"
  sleep ${FAKE_SLEEP:-0}
done
echo "connect password hunter2 ok" >&2
echo "SELECT $((i*1000))"; echo "INSERT 0"; echo "DELETE $((i*1000))"
echo "Exiting because there are no more rows."
`

// The runner records progress as it streams and the outcome afterwards; the
// password must never reach either, and the work directory must not survive.
func TestProcessRunsToCompletion(t *testing.T) {
	var mu sync.Mutex
	var lines []string
	p, err := StartProcess(purgeProcessRequest(writeFakeTool(t, fakeArchiver), func(line string) { mu.Lock(); lines = append(lines, line); mu.Unlock() }))
	if err != nil {
		t.Fatal(err)
	}
	result := p.Result()
	if result.ExitCode != 0 || result.WhyQuit != "Exiting because there are no more rows." || *result.Statistics.Deleted != 3000 {
		t.Fatalf("result=%+v", result)
	}
	if outcome := ClassifyExit(result.ExitCode, result.WhyQuit, result.NoRows); outcome.Status != "succeeded" {
		t.Fatalf("outcome=%+v", outcome)
	}
	mu.Lock()
	defer mu.Unlock()
	progress := 0
	for _, line := range lines {
		if _, ok := ParseProgressLine(line); ok {
			progress++
		}
	}
	if progress != 3 {
		t.Fatalf("progress lines=%d of %q", progress, lines)
	}
	if strings.Contains(result.Head+result.Tail+strings.Join(lines, "\n"), "hunter2") || !strings.Contains(result.Head, "[REDACTED]") {
		t.Fatalf("password not redacted: %q", result.Head)
	}
	if _, err := os.Stat(p.workDir); !os.IsNotExist(err) {
		t.Fatalf("work dir %s not removed", p.workDir)
	}
}

// Stop must let pt-archiver end on its own after the current batch, so the
// rows already deleted and the run's statistics stay consistent.
func TestProcessStopsViaSentinel(t *testing.T) {
	t.Setenv("FAKE_BATCHES", "100")
	t.Setenv("FAKE_SLEEP", "0.05")
	p, err := StartProcess(purgeProcessRequest(writeFakeTool(t, fakeArchiver), nil))
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(150 * time.Millisecond)
	if err := p.RequestStop(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-p.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("process did not stop on sentinel")
	}
	result := p.Result()
	if outcome := ClassifyExit(result.ExitCode, result.WhyQuit, result.NoRows); outcome.Status != "stopped" {
		t.Fatalf("outcome=%+v why=%q", outcome, result.WhyQuit)
	}
}

// A process that ignores the sentinel (e.g. stuck in a long batch) is killed
// with its whole process group and reported as a failure, not a success.
func TestProcessKill(t *testing.T) {
	p, err := StartProcess(purgeProcessRequest(writeFakeTool(t, `trap '' TERM; echo started; sleep 30 & wait`), nil))
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if err := p.Kill(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-p.Done():
	case <-time.After(15 * time.Second):
		t.Fatal("killed process did not exit")
	}
	result := p.Result()
	if outcome := ClassifyExit(result.ExitCode, result.WhyQuit, result.NoRows); outcome.Status != "failed" {
		t.Fatalf("killed run outcome=%+v exit=%d", outcome, result.ExitCode)
	}
}

func TestProcessReceivesArchiveArguments(t *testing.T) {
	tool := writeFakeTool(t, `for a in "$@"; do echo "ARG $a"; done; echo "Exiting because there are no more rows."`)
	var mu sync.Mutex
	var args []string
	p, err := StartProcess(purgeProcessRequest(tool, func(line string) {
		if strings.HasPrefix(line, "ARG ") {
			mu.Lock()
			args = append(args, strings.TrimPrefix(line, "ARG "))
			mu.Unlock()
		}
	}))
	if err != nil {
		t.Fatal(err)
	}
	p.Result()
	joined := strings.Join(args, " ")
	for _, want := range []string{"--sentinel " + p.workDir + "/sentinel", "--pid " + p.workDir + "/pt-archiver.pid", "F=" + p.workDir + "/source.cnf", "--no-buffer-stdout", "--purge"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("args missing %q: %s", want, joined)
		}
	}
	if strings.Contains(joined, "--dry-run") {
		t.Fatalf("real run passed --dry-run: %s", joined)
	}
}
