package dataarchive

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/repository"
	"github.com/dbre-maestro/maestro/internal/tableschema"
)

const (
	runnerPollInterval = time.Second
	stopPollInterval   = 2 * time.Second
	// progressNotifyInterval caps live progress notifications per run.
	progressNotifyInterval = time.Second
	// StopGrace is how long a stop-requested run may take to finish its batch
	// before its process group is killed.
	StopGrace         = 120 * time.Second
	maxConcurrentRuns = 2
	runnerQueuedBatch = 20
	prepareFailedCode = "prepare_failed"
	serverStoppedCode = "server_stopping"
)

// RunStore is the part of the repository the runner uses.
type RunStore interface {
	InterruptActiveRuns(context.Context) (int64, error)
	ListQueuedRuns(context.Context, uint) ([]model.DataArchiveRun, error)
	ClaimRun(context.Context, uint64, string, *string, string) (bool, error)
	FinishRun(context.Context, uint64, repository.DataArchiveRunResult) (bool, error)
	GetRun(context.Context, uint64) (*model.DataArchiveRun, error)
	AddEvent(context.Context, uint64, string, *uint64, *string) error
}

// Endpoint resolution for one side of a run.
type resolvedSide struct {
	credential Credential
	serverUUID string
}

// Runner executes queued archive runs. It assumes a single application
// replica: instance and global concurrency are tracked in memory.
type Runner struct {
	store         RunStore
	toolPath      string
	getConnection func(context.Context, uint64) (*model.DBConnection, error)
	resolver      tableschema.CredentialResolver
	openReadwrite func(context.Context, tableschema.CredentialResolver, *model.DBConnection) (*sql.DB, error)
	readiness     func(context.Context, string) Readiness
	start         func(ProcessRequest) (runProcess, error)
	now           func() time.Time
	stopGrace     time.Duration
	pollInterval  time.Duration
	stopPoll      time.Duration
	onChange      func(ctx context.Context, taskID, runID uint64)

	mu        sync.Mutex
	running   int
	instances map[string]struct{}
	wg        sync.WaitGroup
}

// runProcess is the subset of *Process the runner drives; tests substitute it.
type runProcess interface {
	RequestStop() error
	Kill() error
	Done() <-chan struct{}
	Result() ProcessResult
}

func NewRunner(store RunStore, toolPath string, getConnection func(context.Context, uint64) (*model.DBConnection, error), resolver tableschema.CredentialResolver) *Runner {
	return &Runner{
		store: store, toolPath: toolPath, getConnection: getConnection, resolver: resolver,
		openReadwrite: tableschema.OpenReadwrite, readiness: ToolReadiness,
		start:     func(req ProcessRequest) (runProcess, error) { return StartProcess(req) },
		now:       time.Now,
		stopGrace: StopGrace, pollInterval: runnerPollInterval, stopPoll: stopPollInterval,
		instances: map[string]struct{}{},
	}
}

// OnRunChanged registers a callback for run status and progress changes, so
// open pages can refresh without polling. Progress is reported at most once
// per progressNotifyInterval per run.
func (r *Runner) OnRunChanged(fn func(ctx context.Context, taskID, runID uint64)) {
	r.onChange = fn
}

// UseToolReadiness replaces how the runner learns pt-archiver's version. The
// default starts the tool each time a run begins.
func (r *Runner) UseToolReadiness(readiness func(context.Context, string) Readiness) {
	r.readiness = readiness
}

func (r *Runner) changed(ctx context.Context, taskID, runID uint64) {
	if r.onChange != nil {
		r.onChange(ctx, taskID, runID)
	}
}

// Start closes runs left by a previous process, then claims queued runs until
// ctx is cancelled. Running processes are killed on shutdown; their runs are
// marked interrupted on the next start.
func (r *Runner) Start(ctx context.Context) {
	if count, err := r.store.InterruptActiveRuns(ctx); err != nil {
		slog.Error("data archive startup interrupt failed", "err", err)
	} else if count > 0 {
		slog.Warn("data archive runs interrupted by restart", "count", count)
	}
	ticker := time.NewTicker(r.pollInterval)
	defer ticker.Stop()
	for {
		r.poll(ctx)
		select {
		case <-ctx.Done():
			r.wg.Wait()
			return
		case <-ticker.C:
		}
	}
}

func (r *Runner) poll(ctx context.Context) {
	r.mu.Lock()
	free := maxConcurrentRuns - r.running
	r.mu.Unlock()
	if free <= 0 {
		return
	}
	runs, err := r.store.ListQueuedRuns(ctx, runnerQueuedBatch)
	if err != nil {
		slog.Warn("data archive list queued runs failed", "err", err)
		return
	}
	for _, run := range runs {
		r.mu.Lock()
		full := r.running >= maxConcurrentRuns
		r.mu.Unlock()
		if full {
			return
		}
		r.tryStart(ctx, run)
	}
}

func (r *Runner) tryStart(ctx context.Context, run model.DataArchiveRun) {
	var task model.DataArchiveTask
	if err := json.Unmarshal(run.TaskSnapshot, &task); err != nil {
		r.failUnclaimed(ctx, run.TaskID, run.ID, fmt.Sprintf("decode task snapshot: %v", err))
		return
	}
	inv, err := invocationFromTask(task)
	if err != nil {
		r.failUnclaimed(ctx, run.TaskID, run.ID, err.Error())
		return
	}
	// A purge on a chosen index fetches the key and index columns; they are
	// read from the live schema so a changed index cannot go unnoticed.
	inspectSource := func(*sql.DB) error { return nil }
	if inv.Mode == ModePurge && inv.Source.Index != "" {
		inspectSource = func(db *sql.DB) error {
			table, err := InspectTable(ctx, db, inv.Source.Database, inv.Source.Table)
			if err != nil {
				return err
			}
			if table == nil {
				return fmt.Errorf("source table no longer exists")
			}
			inv.Columns, err = PurgeColumns(table, inv.Source.Index)
			return err
		}
	}
	source, err := r.resolve(ctx, task.SourceConnectionID, inspectSource)
	if err != nil {
		r.failUnclaimed(ctx, run.TaskID, run.ID, "source: "+err.Error())
		return
	}
	var dest *resolvedSide
	if task.DestConnectionID != nil {
		side, err := r.resolve(ctx, *task.DestConnectionID, func(*sql.DB) error { return nil })
		if err != nil {
			r.failUnclaimed(ctx, run.TaskID, run.ID, "destination: "+err.Error())
			return
		}
		dest = &side
	}
	// Lock every MySQL server the run writes to; a busy one leaves the run queued.
	uuids := []string{source.serverUUID}
	if dest != nil && dest.serverUUID != source.serverUUID {
		uuids = append(uuids, dest.serverUUID)
	}
	if !r.acquire(uuids) {
		return
	}
	var destUUID *string
	if dest != nil {
		destUUID = &dest.serverUUID
	}
	version := r.readiness(ctx, r.toolPath).Version
	claimed, err := r.store.ClaimRun(ctx, run.ID, source.serverUUID, destUUID, version)
	if err != nil || !claimed {
		r.release(uuids)
		return
	}
	inv.Source.Host, inv.Source.Port = source.credential.Host, source.credential.Port
	var destCredential *Credential
	if dest != nil {
		inv.Dest.Host, inv.Dest.Port = dest.credential.Host, dest.credential.Port
		destCredential = &dest.credential
	}
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		defer r.release(uuids)
		r.execute(ctx, run.TaskID, run.ID, inv, source.credential, destCredential)
	}()
}

// resolve returns the readwrite credential and the writer's @@server_uuid,
// which identifies the physical MySQL server behind any endpoint alias.
func (r *Runner) resolve(ctx context.Context, connectionID uint64, inspect func(*sql.DB) error) (resolvedSide, error) {
	connection, err := r.getConnection(ctx, connectionID)
	if err != nil {
		return resolvedSide{}, err
	}
	if connection == nil {
		return resolvedSide{}, fmt.Errorf("connection %d no longer exists", connectionID)
	}
	resolved, password, err := r.resolver.ResolveCredential(connection, model.DBCredentialRoleReadwrite)
	if err != nil {
		return resolvedSide{}, fmt.Errorf("readwrite credential is not configured")
	}
	db, err := r.openReadwrite(ctx, r.resolver, connection)
	if err != nil {
		return resolvedSide{}, fmt.Errorf("open readwrite connection: %w", err)
	}
	defer db.Close()
	server, err := InspectServer(ctx, db)
	if err != nil {
		return resolvedSide{}, err
	}
	if err := inspect(db); err != nil {
		return resolvedSide{}, err
	}
	return resolvedSide{
		credential: Credential{Host: resolved.Host, Port: resolved.Port, User: resolved.Username, Password: password},
		serverUUID: server.ServerUUID,
	}, nil
}

func (r *Runner) acquire(uuids []string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.running >= maxConcurrentRuns {
		return false
	}
	for _, uuid := range uuids {
		if _, busy := r.instances[uuid]; busy {
			return false
		}
	}
	for _, uuid := range uuids {
		r.instances[uuid] = struct{}{}
	}
	r.running++
	return true
}

func (r *Runner) release(uuids []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, uuid := range uuids {
		delete(r.instances, uuid)
	}
	r.running--
}

// failUnclaimed closes a queued run that cannot even be prepared, so it does
// not hold its source table forever.
func (r *Runner) failUnclaimed(ctx context.Context, taskID, runID uint64, message string) {
	if claimed, err := r.store.ClaimRun(ctx, runID, "", nil, ""); err != nil || !claimed {
		return
	}
	code := prepareFailedCode
	if _, err := r.store.FinishRun(ctx, runID, repository.DataArchiveRunResult{Status: model.DataArchiveRunFailed, ErrorCode: &code, ErrorMessage: &message}); err != nil {
		slog.Error("data archive finish failed run", "run_id", runID, "err", err)
		return
	}
	r.changed(ctx, taskID, runID)
}

func (r *Runner) event(ctx context.Context, runID uint64, eventType string, rows *uint64, message string) {
	var text *string
	if message != "" {
		text = &message
	}
	if err := r.store.AddEvent(ctx, runID, eventType, rows, text); err != nil {
		slog.Warn("data archive add event failed", "run_id", runID, "err", err)
	}
}

func (r *Runner) execute(ctx context.Context, taskID, runID uint64, inv Invocation, source Credential, dest *Credential) {
	// Writes after shutdown starts must still land, so they use a detached context.
	store := context.WithoutCancel(ctx)
	r.event(store, runID, "phase", nil, "started")
	r.changed(store, taskID, runID)
	var lastProgress time.Time
	process, err := r.start(ProcessRequest{ToolPath: r.toolPath, Invocation: inv, Source: source, Dest: dest, OnLine: func(line string) {
		if rows, ok := ParseProgressLine(line); ok {
			r.event(store, runID, "progress", &rows, "")
			if now := r.now(); now.Sub(lastProgress) >= progressNotifyInterval {
				lastProgress = now
				r.changed(store, taskID, runID)
			}
		}
	}})
	if err != nil {
		code, message := prepareFailedCode, err.Error()
		_, _ = r.store.FinishRun(store, runID, repository.DataArchiveRunResult{Status: model.DataArchiveRunFailed, ErrorCode: &code, ErrorMessage: &message})
		r.changed(store, taskID, runID)
		return
	}

	ticker := time.NewTicker(r.stopPoll)
	defer ticker.Stop()
	var stopRequestedAt time.Time
	forced, shuttingDown := false, false
wait:
	for {
		select {
		case <-process.Done():
			break wait
		case <-ctx.Done():
			if !shuttingDown {
				shuttingDown = true
				_ = process.Kill()
			}
		case <-ticker.C:
			if stopRequestedAt.IsZero() {
				current, err := r.store.GetRun(store, runID)
				if err == nil && current != nil && current.Status == model.DataArchiveRunStopRequested {
					stopRequestedAt = r.now()
					_ = process.RequestStop()
					r.event(store, runID, "stop", nil, "stop requested; waiting for the current batch")
					r.changed(store, taskID, runID)
				}
			} else if !forced && r.now().Sub(stopRequestedAt) >= r.stopGrace {
				forced = true
				_ = process.Kill()
				r.event(store, runID, "stop", nil, "stop grace period exceeded; process group killed")
				r.changed(store, taskID, runID)
			}
		}
	}

	if shuttingDown {
		// Left running in the database; the next start marks it interrupted.
		return
	}
	result := process.Result()
	outcome := ClassifyExit(result.ExitCode, result.WhyQuit, result.NoRows)
	if forced {
		outcome = Outcome{Status: model.DataArchiveRunStopped}
	}
	runResult := repository.DataArchiveRunResult{
		Status: outcome.Status, ExitCode: &result.ExitCode, ForcedKill: forced,
		RowsSelected: result.Statistics.Selected, RowsInserted: result.Statistics.Inserted, RowsDeleted: result.Statistics.Deleted,
	}
	if result.WhyQuit != "" {
		runResult.WhyQuit = &result.WhyQuit
	}
	if outcome.ErrorCode != "" {
		runResult.ErrorCode = &outcome.ErrorCode
		message := lastLine(result.Tail)
		if message == "" {
			message = lastLine(result.Head)
		}
		runResult.ErrorMessage = &message
	}
	if result.Head != "" {
		runResult.OutputHead = &result.Head
	}
	if result.Tail != "" {
		runResult.OutputTail = &result.Tail
	}
	if _, err := r.store.FinishRun(store, runID, runResult); err != nil {
		slog.Error("data archive finish run failed", "run_id", runID, "err", err)
	}
	r.event(store, runID, "phase", nil, "finished: "+outcome.Status)
	r.changed(store, taskID, runID)
}

// invocationFromTask rebuilds the pt-archiver invocation from a task snapshot.
// Host and port are filled from the resolved credentials.
func invocationFromTask(task model.DataArchiveTask) (Invocation, error) {
	mode := Mode(task.Mode)
	if !mode.Valid() {
		return Invocation{}, fmt.Errorf("unknown archive mode %q", task.Mode)
	}
	var options Options
	if len(task.ToolOptions) > 0 {
		if err := json.Unmarshal(task.ToolOptions, &options); err != nil {
			return Invocation{}, fmt.Errorf("decode tool options: %w", err)
		}
	}
	inv := Invocation{Mode: mode, Source: Endpoint{Database: task.SourceDatabase, Table: task.SourceTable}, Where: task.WhereClause, Options: options}
	if task.SourceIndex != nil {
		inv.Source.Index = *task.SourceIndex
	}
	if mode.IsMove() {
		if task.DestDatabase == nil || task.DestTable == nil {
			return Invocation{}, fmt.Errorf("move task has no destination")
		}
		inv.Dest = &Endpoint{Database: *task.DestDatabase, Table: *task.DestTable}
	}
	return inv, nil
}
