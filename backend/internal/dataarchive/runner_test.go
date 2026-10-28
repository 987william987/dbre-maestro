package dataarchive

import (
	"context"
	"database/sql"
	"encoding/json"
	"sync"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/repository"
	"github.com/dbre-maestro/maestro/internal/tableschema"
)

type memoryRunStore struct {
	mu      sync.Mutex
	runs    map[uint64]*model.DataArchiveRun
	results map[uint64]repository.DataArchiveRunResult
	events  map[uint64][]string
	claimed []uint64
}

func newMemoryRunStore(runs ...*model.DataArchiveRun) *memoryRunStore {
	store := &memoryRunStore{runs: map[uint64]*model.DataArchiveRun{}, results: map[uint64]repository.DataArchiveRunResult{}, events: map[uint64][]string{}}
	for _, run := range runs {
		store.runs[run.ID] = run
	}
	return store
}

func (s *memoryRunStore) InterruptActiveRuns(context.Context) (int64, error) { return 0, nil }
func (s *memoryRunStore) ListQueuedRuns(context.Context, uint) ([]model.DataArchiveRun, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var queued []model.DataArchiveRun
	for id := uint64(1); id <= uint64(len(s.runs)); id++ {
		if run := s.runs[id]; run != nil && run.Status == model.DataArchiveRunQueued {
			queued = append(queued, *run)
		}
	}
	return queued, nil
}
func (s *memoryRunStore) ClaimRun(_ context.Context, id uint64, _ string, _ *string, _ string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.runs[id].Status != model.DataArchiveRunQueued {
		return false, nil
	}
	s.runs[id].Status = model.DataArchiveRunRunning
	s.claimed = append(s.claimed, id)
	return true, nil
}
func (s *memoryRunStore) FinishRun(_ context.Context, id uint64, result repository.DataArchiveRunResult) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.runs[id].Status = result.Status
	s.results[id] = result
	return true, nil
}
func (s *memoryRunStore) GetRun(_ context.Context, id uint64) (*model.DataArchiveRun, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	run := *s.runs[id]
	return &run, nil
}
func (s *memoryRunStore) AddEvent(_ context.Context, id uint64, eventType string, _ *uint64, _ *string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events[id] = append(s.events[id], eventType)
	return nil
}
func (s *memoryRunStore) status(id uint64) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.runs[id].Status
}

type fakeRunProcess struct {
	done       chan struct{}
	result     ProcessResult
	stopCalls  int
	killCalls  int
	exitOnStop bool
	exitOnKill bool
	mu         sync.Mutex
}

func (p *fakeRunProcess) finish(result ProcessResult) {
	p.mu.Lock()
	defer p.mu.Unlock()
	select {
	case <-p.done:
	default:
		p.result = result
		close(p.done)
	}
}
func (p *fakeRunProcess) RequestStop() error {
	p.mu.Lock()
	p.stopCalls++
	exit := p.exitOnStop
	p.mu.Unlock()
	if exit {
		p.finish(ProcessResult{WhyQuit: "Exiting because sentinel file /w/sentinel exists."})
	}
	return nil
}
func (p *fakeRunProcess) Kill() error {
	p.mu.Lock()
	p.killCalls++
	exit := p.exitOnKill
	p.mu.Unlock()
	if exit {
		p.finish(ProcessResult{ExitCode: -1})
	}
	return nil
}
func (p *fakeRunProcess) Done() <-chan struct{} { return p.done }
func (p *fakeRunProcess) Result() ProcessResult { <-p.done; return p.result }

func purgeRun(id uint64, sourceConnection uint64) *model.DataArchiveRun {
	snapshot, _ := json.Marshal(model.DataArchiveTask{ID: id, Mode: "purge", SourceConnectionID: sourceConnection, SourceDatabase: "app", SourceTable: "orders", WhereClause: "`status`=5", ToolOptions: json.RawMessage(`{"limit":1000}`)})
	return &model.DataArchiveRun{ID: id, Status: model.DataArchiveRunQueued, TaskSnapshot: snapshot}
}

type runnerHarness struct {
	runner      *Runner
	store       *memoryRunStore
	processes   []*fakeRunProcess
	requests    []ProcessRequest
	mu          sync.Mutex
	newProc     func() *fakeRunProcess
	expectTable func(sqlmock.Sqlmock)
}

// newRunnerHarness maps connection IDs to server UUIDs, as if each connection
// were resolved against its writer.
func newRunnerHarness(t *testing.T, store *memoryRunStore, serverUUIDs map[uint64]string) *runnerHarness {
	t.Helper()
	h := &runnerHarness{store: store, newProc: func() *fakeRunProcess { return &fakeRunProcess{done: make(chan struct{})} }}
	r := NewRunner(store, "/usr/local/bin/pt-archiver",
		func(_ context.Context, id uint64) (*model.DBConnection, error) {
			return &model.DBConnection{ID: id, Name: "c", DBType: "mysql", Host: "writer.example", Port: 3306}, nil
		}, fakeRunnerResolver{})
	r.openReadwrite = func(_ context.Context, _ tableschema.CredentialResolver, conn *model.DBConnection) (*sql.DB, error) {
		db, mock, err := sqlmock.New()
		if err != nil {
			return nil, err
		}
		mock.ExpectQuery(`SELECT VERSION`).WillReturnRows(sqlmock.NewRows([]string{"v", "l", "u"}).AddRow("8.0.39", 1, serverUUIDs[conn.ID]))
		if h.expectTable != nil {
			h.expectTable(mock)
		}
		mock.ExpectClose()
		return db, nil
	}
	r.readiness = func(context.Context, string) Readiness { return Readiness{Available: true, Version: "3.7.1"} }
	r.start = func(req ProcessRequest) (runProcess, error) {
		h.mu.Lock()
		defer h.mu.Unlock()
		p := h.newProc()
		h.processes = append(h.processes, p)
		h.requests = append(h.requests, req)
		return p, nil
	}
	r.stopPoll, r.stopGrace = 10*time.Millisecond, time.Hour
	h.runner = r
	return h
}

type fakeRunnerResolver struct{}

func (fakeRunnerResolver) ResolveCredential(conn *model.DBConnection, _ string) (*model.DBConnection, string, error) {
	resolved := *conn
	resolved.Username = "rw"
	return &resolved, "pw", nil
}

func (h *runnerHarness) process(t *testing.T, i int) *fakeRunProcess {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		h.mu.Lock()
		if len(h.processes) > i {
			p := h.processes[i]
			h.mu.Unlock()
			return p
		}
		h.mu.Unlock()
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("process %d never started", i)
	return nil
}

func waitStatus(t *testing.T, store *memoryRunStore, id uint64, status string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if store.status(id) == status {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("run %d status=%s, want %s", id, store.status(id), status)
}

// A finished run records pt-archiver's statistics and exit reason, and its
// progress lines become events while it runs.
func TestRunnerCompletesRun(t *testing.T) {
	store := newMemoryRunStore(purgeRun(1, 10))
	h := newRunnerHarness(t, store, map[uint64]string{10: "uuid-a"})
	ctx := context.Background()
	h.runner.poll(ctx)
	p := h.process(t, 0)
	h.requests[0].OnLine("2026-10-21T08:00:01       0    1000")
	deleted := uint64(1000)
	p.finish(ProcessResult{WhyQuit: "Exiting because there are no more rows.", Statistics: Statistics{Deleted: &deleted}, Head: "Source: ..."})
	waitStatus(t, store, 1, model.DataArchiveRunSucceeded)
	h.runner.wg.Wait()
	req := h.requests[0]
	if req.Invocation.Source.Host != "writer.example" || req.Invocation.Options.Limit != 1000 || req.Source.Password != "pw" {
		t.Fatalf("request=%+v", req)
	}
	result := store.results[1]
	if *result.RowsDeleted != 1000 || *result.WhyQuit != "Exiting because there are no more rows." || result.ErrorCode != nil {
		t.Fatalf("result=%+v", result)
	}
	if got := store.events[1]; len(got) != 3 || got[0] != "phase" || got[1] != "progress" || got[2] != "phase" {
		t.Fatalf("events=%v", got)
	}
}

// Open pages refresh from these notifications, so every state change must
// produce one, while a fast stream of progress lines must not flood them.
func TestRunnerNotifiesRunChanges(t *testing.T) {
	queued := purgeRun(1, 10)
	queued.TaskID = 7
	store := newMemoryRunStore(queued)
	h := newRunnerHarness(t, store, map[uint64]string{10: "uuid-a"})
	var mu sync.Mutex
	var changes []uint64
	h.runner.OnRunChanged(func(_ context.Context, taskID, runID uint64) {
		mu.Lock()
		defer mu.Unlock()
		if taskID != 7 || runID != 1 {
			t.Errorf("changed task=%d run=%d", taskID, runID)
		}
		changes = append(changes, runID)
	})
	h.runner.poll(context.Background())
	p := h.process(t, 0)
	h.requests[0].OnLine("2026-10-21T08:00:01       0    1000")
	h.requests[0].OnLine("2026-10-21T08:00:01       0    2000")
	deleted := uint64(2000)
	p.finish(ProcessResult{WhyQuit: "Exiting because there are no more rows.", Statistics: Statistics{Deleted: &deleted}})
	waitStatus(t, store, 1, model.DataArchiveRunSucceeded)
	h.runner.wg.Wait()
	mu.Lock()
	defer mu.Unlock()
	// started, first progress (the second is within progressNotifyInterval), finished
	if len(changes) != 3 {
		t.Fatalf("changes=%d, want 3", len(changes))
	}
}

// Two connections that resolve to the same writer must not archive at the same
// time; the second run waits in the queue instead of failing.
func TestRunnerSerializesRunsOnSameServer(t *testing.T) {
	store := newMemoryRunStore(purgeRun(1, 10), purgeRun(2, 11), purgeRun(3, 12))
	h := newRunnerHarness(t, store, map[uint64]string{10: "uuid-a", 11: "uuid-a", 12: "uuid-b"})
	ctx := context.Background()
	h.runner.poll(ctx)
	h.process(t, 1)
	if store.status(1) != model.DataArchiveRunRunning || store.status(2) != model.DataArchiveRunQueued || store.status(3) != model.DataArchiveRunRunning {
		t.Fatalf("statuses=%s %s %s", store.status(1), store.status(2), store.status(3))
	}
	h.process(t, 0).finish(ProcessResult{WhyQuit: "Exiting because there are no more rows."})
	waitStatus(t, store, 1, model.DataArchiveRunSucceeded)
	h.runner.poll(ctx)
	// Still at the global limit of two (runs 3 and 2), so run 2 starts only now.
	waitStatus(t, store, 2, model.DataArchiveRunRunning)
	h.process(t, 1).finish(ProcessResult{WhyQuit: "Exiting because there are no more rows."})
	h.process(t, 2).finish(ProcessResult{WhyQuit: "Exiting because there are no more rows."})
	h.runner.wg.Wait()
}

func TestRunnerGlobalLimit(t *testing.T) {
	store := newMemoryRunStore(purgeRun(1, 10), purgeRun(2, 11), purgeRun(3, 12))
	h := newRunnerHarness(t, store, map[uint64]string{10: "a", 11: "b", 12: "c"})
	h.runner.poll(context.Background())
	h.process(t, 1)
	if store.status(3) != model.DataArchiveRunQueued {
		t.Fatalf("third run status=%s, want queued at the global limit", store.status(3))
	}
	for i := 0; i < 2; i++ {
		h.process(t, i).finish(ProcessResult{WhyQuit: "Exiting because there are no more rows."})
	}
	h.runner.wg.Wait()
}

// Stop lets pt-archiver finish its batch through the sentinel.
func TestRunnerStopViaSentinel(t *testing.T) {
	store := newMemoryRunStore(purgeRun(1, 10))
	h := newRunnerHarness(t, store, map[uint64]string{10: "a"})
	h.newProc = func() *fakeRunProcess { return &fakeRunProcess{done: make(chan struct{}), exitOnStop: true} }
	h.runner.poll(context.Background())
	p := h.process(t, 0)
	store.mu.Lock()
	store.runs[1].Status = model.DataArchiveRunStopRequested
	store.mu.Unlock()
	waitStatus(t, store, 1, model.DataArchiveRunStopped)
	h.runner.wg.Wait()
	if p.stopCalls != 1 || p.killCalls != 0 || store.results[1].ForcedKill {
		t.Fatalf("stop=%d kill=%d result=%+v", p.stopCalls, p.killCalls, store.results[1])
	}
}

// A run that does not stop within the grace period is killed and recorded as
// a forced stop, never as a success.
func TestRunnerForcedKillAfterGrace(t *testing.T) {
	store := newMemoryRunStore(purgeRun(1, 10))
	h := newRunnerHarness(t, store, map[uint64]string{10: "a"})
	h.runner.stopGrace = 30 * time.Millisecond
	h.newProc = func() *fakeRunProcess { return &fakeRunProcess{done: make(chan struct{}), exitOnKill: true} }
	h.runner.poll(context.Background())
	p := h.process(t, 0)
	store.mu.Lock()
	store.runs[1].Status = model.DataArchiveRunStopRequested
	store.mu.Unlock()
	waitStatus(t, store, 1, model.DataArchiveRunStopped)
	h.runner.wg.Wait()
	if p.killCalls != 1 || !store.results[1].ForcedKill {
		t.Fatalf("kill=%d result=%+v", p.killCalls, store.results[1])
	}
}

// A run that cannot be prepared is closed as failed so it does not keep its
// source table locked in the queue.
func TestRunnerFailsUnpreparableRun(t *testing.T) {
	bad := purgeRun(1, 10)
	bad.TaskSnapshot = json.RawMessage(`{"mode":"export_s3"}`)
	store := newMemoryRunStore(bad)
	h := newRunnerHarness(t, store, map[uint64]string{10: "a"})
	h.runner.poll(context.Background())
	if store.status(1) != model.DataArchiveRunFailed || *store.results[1].ErrorCode != prepareFailedCode {
		t.Fatalf("status=%s result=%+v", store.status(1), store.results[1])
	}
}

// On shutdown the process group is killed and the run left for the next
// start to mark interrupted, rather than recorded as a tool failure.
func TestRunnerShutdownKillsWithoutFinishing(t *testing.T) {
	store := newMemoryRunStore(purgeRun(1, 10))
	h := newRunnerHarness(t, store, map[uint64]string{10: "a"})
	h.newProc = func() *fakeRunProcess { return &fakeRunProcess{done: make(chan struct{}), exitOnKill: true} }
	ctx, cancel := context.WithCancel(context.Background())
	h.runner.poll(ctx)
	p := h.process(t, 0)
	cancel()
	h.runner.wg.Wait()
	if p.killCalls != 1 || store.status(1) != model.DataArchiveRunRunning {
		t.Fatalf("kill=%d status=%s", p.killCalls, store.status(1))
	}
	if _, finished := store.results[1]; finished {
		t.Fatal("run finished during shutdown")
	}
}

// The index columns are read from the live schema at run time, so the purge
// ascends the chosen index rather than PRIMARY.
func TestRunnerPurgeWithIndexSelectsIndexColumns(t *testing.T) {
	run := purgeRun(1, 10)
	index := "idx_ct"
	snapshot, _ := json.Marshal(model.DataArchiveTask{ID: 1, Mode: "purge", SourceConnectionID: 10, SourceDatabase: "app", SourceTable: "orders", SourceIndex: &index, WhereClause: "`status`=5"})
	run.TaskSnapshot = snapshot
	store := newMemoryRunStore(run)
	h := newRunnerHarness(t, store, map[uint64]string{10: "a"})
	h.expectTable = func(mock sqlmock.Sqlmock) {
		mock.ExpectQuery(`information_schema.COLUMNS`).WillReturnRows(sqlmock.NewRows([]string{"n", "dt", "ct", "cs", "co"}).AddRow("id", "bigint", "bigint", "", "").AddRow("created_time", "bigint", "bigint", "", ""))
		mock.ExpectQuery(`information_schema.STATISTICS`).WillReturnRows(sqlmock.NewRows([]string{"i", "c", "nu"}).AddRow("PRIMARY", "id", 0).AddRow("idx_ct", "created_time", 1).AddRow("idx_ct", "status", 1))
		mock.ExpectQuery("SHOW CREATE TABLE").WillReturnRows(sqlmock.NewRows([]string{"t", "d"}).AddRow("orders", "CREATE TABLE `orders` (`id` bigint) ENGINE=InnoDB"))
	}
	h.runner.poll(context.Background())
	h.process(t, 0).finish(ProcessResult{WhyQuit: "Exiting because there are no more rows."})
	h.runner.wg.Wait()
	if got := h.requests[0].Invocation.Columns; len(got) != 3 || got[0] != "id" || got[1] != "created_time" || got[2] != "status" {
		t.Fatalf("columns=%v", got)
	}
}
