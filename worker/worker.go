// Package worker carries one stage run on its host: it prepares the run's files,
// starts its unit once the broker holds its capacity, stops it, ends what a dead
// daemon left behind, and reports its start and end from what the run directory
// holds. It reads no config and no database: the job carries its inputs, and State
// is the engine's answer about the run.
package worker

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os/exec"
	"sync"
	"time"

	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/gitx"
	"github.com/Shiftuia/faro/harvest"
	"github.com/Shiftuia/faro/transcripts"
	"github.com/Shiftuia/faro/worker/prepare"
)

const (
	// pollInterval bounds how late the worker sees a change of its run or unit.
	pollInterval = time.Second
	// maxDelay caps the backoff of a report that cannot be recorded.
	maxDelay = 30 * time.Second
)

// State is what the worker reads and reports; the engine provides it.
type State interface {
	// BrokerRun is the run's capacity as faro durably knows it.
	BrokerRun(ctx context.Context, run contract.UUID) (broker.Run, error)
	// StageRun is the run's read model.
	StageRun(ctx context.Context, run contract.UUID) (contract.StageRunRecord, error)
	// Submit applies one report. Only the committed run says whether it applied:
	// nil is also the answer for a report recorded as rejected, and an error, with
	// nothing recorded, the one for a report the run's facts no longer allow.
	Submit(ctx context.Context, report contract.EventRecord) error
	// SubmitCompletion applies, as Submit does but in one transaction, the end of
	// a run and the start it still owes.
	SubmitCompletion(ctx context.Context, started, ended contract.EventRecord) error
	// EndedRuns are the runs that are over and had a start_job.
	EndedRuns(ctx context.Context) ([]contract.UUID, error)
	// OpenGateOn reports an open gate on the run, whose workspace its owner may still inspect.
	OpenGateOn(ctx context.Context, run contract.UUID) (bool, error)
	RaiseAlert(ctx context.Context, kind contract.AlertKind, subject string) error
	ClearAlert(ctx context.Context, kind contract.AlertKind, subject string) error
}

// UnitSpec is the transient unit of one stage run.
type UnitSpec struct {
	Name   string
	Launch broker.Launch
	// StopGrace is how long a stopped unit may take before it is killed.
	StopGrace time.Duration
	// RuntimeMax is the backstop after which the unit is ended whatever it does.
	RuntimeMax time.Duration
}

// UnitJob is a job the service manager has not finished. Kind is the manager's
// job type; the worker cancels every kind but a stop.
type UnitJob struct {
	ID   int
	Unit string
	Kind string
}

// UnitJobStop is the job kind that stops a unit.
const UnitJobStop = "stop"

// The states of a unit. A unit on its way up or down is active, and one the
// service manager does not know is absent.
const (
	UnitActive   = "active"
	UnitInactive = "inactive"
	UnitFailed   = "failed"
	UnitAbsent   = "absent"
)

// Unit is one view of a unit.
type Unit struct {
	State string
	// Process is the unit's main process while it is active, nil when unknown.
	Process *contract.EventPayloadStageRunStartedProcess
	// ExitCode is the status of a unit that ran and ended, nil when unknown.
	ExitCode *int
	// TimedOut marks a unit its runtime backstop ended.
	TimedOut bool
}

// Systemd is the worker's port to the service manager. An implementation bounds
// every call by its configured timeout. An error of StartTransientUnit says
// nothing about whether the unit was or will be started, but a later ListJobs or
// GetUnit answer reflects every submission this process sent before it. A
// StopUnit that returns nil was accepted: it replaces a start still queued for the
// unit, and a unit the manager does not know is no error.
type Systemd interface {
	StartTransientUnit(ctx context.Context, spec UnitSpec) error
	ListJobs(ctx context.Context) ([]UnitJob, error)
	GetUnit(ctx context.Context, name string) (Unit, error)
	CancelJob(ctx context.Context, id int) error
	StopUnit(ctx context.Context, name string) error
}

// Secret is one named credential a runner reads from its own account file and
// hands to a child process by name only in any argv, never by value (ADR
// 0029): a container runtime passes it through a bare `--env <Name>` and its
// own process environment, never create args.
type Secret struct {
	Name  string
	Value string
}

// Invocation is one CLI process to run for a job. Env holds what faro itself adds
// to the process's environment; anything else a CLI needs is its runner's to set
// (there is no per-account home, ADR 0029).
type Invocation struct {
	Job   contract.Job
	Env   map[string]string
	Stdin []byte
	// Stdout and Stderr, when given, take the process's streams as they arrive, so
	// that what it said survives the payload. A runner reads no byte of its output
	// before it has written it there.
	Stdout io.Writer
	Stderr io.Writer
	// Runner is the Runner the route's cli selected from the payload's registry
	// (ADR 0030); nil refuses the job before any process starts.
	Runner Runner
	// Wall is what is left of the run's wall budget for this process; zero is the
	// job's whole budget.
	Wall time.Duration
}

// Watchdog names why a runner ended its CLI process itself.
type Watchdog string

// The watchdogs of a payload: no event for too long, a process that outlived its
// terminal event, and the wall budget.
const (
	WatchdogStall     Watchdog = "stall"
	WatchdogExitGrace Watchdog = "exit_grace"
	WatchdogWall      Watchdog = "wall"
)

// Warning is the CLI's notice that a usage window is running out. It is no
// failure.
type Warning struct {
	Window   string             `json:"window"`
	ResetsAt contract.Timestamp `json:"resets_at"`
}

// ErrRefused marks an invocation a runner will not launch: no CLI process ran,
// and the same job would be refused again.
var ErrRefused = errors.New("worker: the runner refuses the invocation")

// ErrMCPSignedOut marks a turn that cannot start because its account is not signed in to an MCP server it needs:
// the run fails mcp_signed_out, which asks the owner at once and leaves the account routable for other work.
var ErrMCPSignedOut = errors.New("worker: an MCP server the turn needs is signed out")

// InvocationResult is what a finished CLI process left. Result and Failure come
// from the typed terminal event; at most one is set. A terminal event with
// neither is a turn that succeeded without a structured result. Result is the
// runner's candidate: the worker holds it against the stage's contract.
type InvocationResult struct {
	// Stdout and Stderr are the bytes of the streams that were not written to a
	// destination of the invocation: all of them when it gave none.
	Stdout        []byte
	Stderr        []byte
	ExitCode      int
	TerminalEvent bool
	Usage         contract.Usage
	ModelReported *contract.Key
	Result        *contract.EventPayloadStageRunEndedResult
	// Failure always carries a Detail: the CLI's own error text, or the reason the runner classified
	// it so.
	Failure *contract.EventPayloadStageRunEndedFailure
	// StderrLine is the last non-blank line the process wrote to its standard error, empty without
	// one.
	StderrLine string
	// SessionID is the handle that resumes this session, nil unless the CLI showed
	// that it ran it: a launch alone confirms none. It means something to the
	// runner alone.
	SessionID *string
	// ReportedTotalCostUSD is what the CLI said the whole session has cost so far,
	// nil when it did not say. Usage holds this process's share, which only the
	// runner works out.
	ReportedTotalCostUSD *contract.Decimal
	Warnings             []Warning
	// LimitWindows are the usage windows the CLI stream reported, last state per
	// name, in first-seen order.
	LimitWindows []contract.LimitWindow
	// Watchdog is empty for a process that ended by itself.
	Watchdog Watchdog
	// Transcript points at the CLI's own record of the session, nil when there is
	// none; its offsets bound what this process appended.
	Transcript *contract.TranscriptRef
	// SessionFallback marks a resume the runner started fresh for lack of a
	// kept transcript, nil otherwise (X-43).
	SessionFallback *contract.InvocationSessionFallback
}

// Process is the worker's port to the processes inside a unit.
type Process interface {
	// Identity names the calling process.
	Identity() (contract.EventPayloadStageRunStartedProcess, error)
	// Run runs one CLI process to its end, under the job's watchdogs. An error
	// means there is no result of the process to record. Ending ctx ends the
	// process, whose result then carries what it had said: neither Result nor
	// Failure if it came to no outcome.
	Run(ctx context.Context, invocation Invocation) (InvocationResult, error)
}

// Runner is the worker's port to one agent CLI (ADR 0030), selected per route
// by its cli from the payload's own registry: it validates its account's
// token file, plans a turn and, at collection, re-reads its transcript. It
// names no process framing of its own: the host or container that carries the
// turn alone starts and watches the process Turn plans.
type Runner interface {
	// Secrets validates and reads an account's token file, never by value in
	// any later argv (ADR 0029).
	Secrets(tokenFile string) ([]Secret, error)
	// Turn plans one CLI process for in, or refuses it with ErrRefused before
	// any process starts.
	Turn(in Invocation) (Turn, error)
	// Transcript reads the record ref points at again, for the job's run: its
	// digest and size as they are now, with the offsets kept. session is the one
	// the run's invocations confirmed, empty when none did. It is nil when that
	// record is not the session's or cannot be read any more.
	Transcript(job contract.Job, ref contract.TranscriptRef, session string) *contract.TranscriptRef
	// NamesOwnSessions reports a CLI that names each session itself: the session a turn confirms
	// need not be the one the job assigned, so collection trusts the runner's own check of the
	// record it reads (Transcript) instead of the assigned handle.
	NamesOwnSessions() bool
}

// UsageReporter is implemented by a Runner whose CLI reports an account's usage windows in every run's stream, so a
// minimal run on the account learns its limits (quota.probe_after_h). A Runner without it is never probed: its CLI
// only names a window when it rejects one.
type UsageReporter interface {
	ReportsUsage() bool
}

// UsageReportingCLIs are the CLIs of runners whose stream reports usage.
func UsageReportingCLIs(runners map[contract.CLI]Runner) []contract.CLI {
	var out []contract.CLI
	for cli, r := range runners {
		if u, ok := r.(UsageReporter); ok && u.ReportsUsage() {
			out = append(out, cli)
		}
	}
	return out
}

// FamilyRunner is implemented by a Runner whose CLI serves some model families alone, by the model catalog's
// family: a routing candidate of any other model is refused. A Runner without it serves any model.
type FamilyRunner interface {
	ServesFamilies() []contract.Key
}

// MCPRunner is implemented by a Runner whose CLI gives a turn the MCP servers its job names (agent_spec.mcp_servers).
// A Runner without it refuses a job that names any, and intake refuses a task whose route could reach it.
type MCPRunner interface {
	// GivesMCP lists the credential kinds of the servers it can give a turn.
	GivesMCP() []contract.McpSourceKind
	// MCPSignIn reads whether the account home holds the CLI's own sign-in to the server at url.
	MCPSignIn(home contract.AbsPath, server contract.McpServerName, url contract.McpServerURL) contract.McpSignIn
}

// MCPCLIs are the credential kinds each runner that gives MCP servers can give, by CLI.
func MCPCLIs(runners map[contract.CLI]Runner) map[contract.CLI][]contract.McpSourceKind {
	out := map[contract.CLI][]contract.McpSourceKind{}
	for cli, r := range runners {
		if m, ok := r.(MCPRunner); ok {
			out[cli] = m.GivesMCP()
		}
	}
	return out
}

// Turn is one CLI process a Runner has planned, framed by whatever host its
// invocation runs on.
type Turn interface {
	// Command is the CLI argv, binary first, resolved on the PATH where it runs.
	Command() []string
	// Env holds what the turn sets itself.
	Env() []string
	// Inherit names variables taken from the host, never a secret's name.
	Inherit() []string
	// Workspace is the directory the turn runs in: the job's TurnDir.
	Workspace() string
	// Mounts are the absolute host directories a container runtime mounts read-write at their
	// own path, for a CLI that keeps its account's state in a home directory it refreshes in
	// place (ADR 0033): the CLI sees the one account home the host holds and nothing is
	// copied. Empty for a token handed over by value.
	Mounts() []string
	// Run sets cmd's stdin, stdout, stderr, process group and WaitDelay,
	// supervises it under the job's watchdogs and returns what the process left.
	// cmd's path, args, env and dir are the host's to set, before Run is called.
	Run(ctx context.Context, cmd *exec.Cmd) (InvocationResult, error)
}

// AgentRuntime isolates every turn of an agent stage run inside its own
// container (ADR 0026). When set it replaces Process for the run's turns,
// never for a deliver job: Process still names the host process that entered
// the payload, and must never be reached for a job an AgentRuntime isolates.
// Run creates and verifies the run's container, under the granted lease, on
// its first call for the run and reuses it for a repair; a retry gets a
// fresh run id and so a fresh container. Close ends and removes the run's
// container, safe to call even when Run was never invoked for it.
// Sweep clears every container a current or an earlier daemon generation left
// whose owner reports it not alive, preserving everything else.
type AgentRuntime interface {
	Run(ctx context.Context, invocation Invocation) (InvocationResult, error)
	Close(ctx context.Context, job contract.Job) error
	// Sweep lists every container this runtime named for a run and asks owned
	// whether each one's run is still alive: false removes it, an error aborts
	// the sweep without removing anything an earlier iteration did not already
	// remove.
	Sweep(ctx context.Context, owned func(ctx context.Context, run contract.UUID) (bool, error)) error
}

// Dependencies are the ports of a worker and its settings. All ports are
// required but Runners, and Exec uses only that one, Process and Now.
type Dependencies struct {
	State    State
	Systemd  Systemd
	Launcher broker.Launcher
	Process  Process
	// AgentRuntime isolates an agent stage's turns inside a container; nil runs
	// them directly through Process. A deliver job reaches neither: Exec hands
	// it straight to Deliverers.
	AgentRuntime AgentRuntime
	// Sandbox runs a check job's one command inside its own container; nil fails every check
	// run spawn_error before any container.
	Sandbox Sandbox
	// Deliverers are the Deliverer ports of a deliver job, by its declaration's
	// deliver stage's target (ADR 0030): the payload's own registry.
	Deliverers map[contract.Key]Deliverer
	// Instructions resolves the pinned role text of an agent job; the stage's own text is the
	// job's own Spec.Agent.Guidance, carried in the start job.
	Instructions func(ctx context.Context, job contract.Job) (role string, err error)
	// Checkout puts the job's repo checkout, at the commits Prepare pinned, at its
	// workspace path, which is the run's alone. The directory is there, holding the
	// run's owner file, which stays. What an earlier call left there is not reused.
	Checkout func(ctx context.Context, job contract.Job, pins prepare.Pins) error
	// GitTimeout is how long a local git call may make no progress, and
	// GitFetchTimeout a call that reaches a remote; zero leaves only the
	// handler's context.
	GitTimeout      time.Duration
	GitFetchTimeout time.Duration
	// Clones are the configured repos' clones, whose leftover pins Startup removes.
	Clones []contract.AbsPath
	// Repos names each configured repo's own declared remote (ADR 0031): what
	// Prepare fetches directly by URL and, when the clone path holds nothing
	// yet, clones from, never reading or depending on whatever "origin" the
	// clone's own git config happens to name.
	Repos map[contract.Key]prepare.RepoRemote
	// GitCredentialHelper is the trusted command Faro passes to git's own
	// credential subsystem, for a remote fetch or clone alone (ADR 0031).
	// Empty supplies none.
	GitCredentialHelper string
	Now                 func() time.Time
	// Build is the faro build recorded on every run's start and, as its commit, in manifests.
	Build contract.FaroBuild
	// Executable is the faro binary a unit runs.
	Executable string
	// Runners is the payload's one registry of Runner adapters by route cli
	// (ADR 0030): a cli absent here refuses the job before any process starts.
	Runners map[contract.CLI]Runner
	// SecretScanner scans an rw-main run's harvest before anything is written to its clone; nil
	// makes every rw-main run's harvest fail loudly.
	SecretScanner harvest.SecretScanner
	// SensitivePaths are the harvest's own sensitive entries: Faro's, then its CLI registry's,
	// named in a harvest commit's Faro-Sensitive trailers, never refused.
	SensitivePaths []contract.RelPath
	// CloneLocks serializes this worker's own fetches, checkouts and pin removals against
	// maintenance's GC, one clone at a time: cmd/faro composes the same registry into both.
	CloneLocks *gitx.CloneLocks
	// Transcripts is the store an ended run's transcripts are kept in (ADR 0035); nil leaves them where
	// the run wrote them.
	Transcripts *transcripts.Store
	// Normalizers is the registry of transcript normalizers by route cli: the worker reads none; it
	// travels here for the daemon's maintenance (normalize_transcripts), beside the Runners it
	// mirrors. A cli absent here is kept native only.
	Normalizers map[contract.CLI]transcripts.Normalizer
}

// Worker executes job commands on this host.
type Worker struct {
	deps Dependencies

	mu     sync.Mutex
	fences map[contract.UUID]*fence
	// releasing serializes workspace releases (the run-end handler and the timer meet on one run) and
	// guards released, the runs this worker has released, so a later pass reads none of them again.
	releasing sync.Mutex
	released  map[contract.UUID]bool
}

// New returns a worker over its ports. A nil deps.CloneLocks, a caller that shares no registry
// with maintenance, gets one of its own: a worker alone still serializes its own fetches,
// checkouts and pin removals.
func New(deps Dependencies) *Worker {
	if deps.CloneLocks == nil {
		deps.CloneLocks = gitx.NewCloneLocks()
	}
	return &Worker{deps: deps, fences: map[contract.UUID]*fence{}, released: map[contract.UUID]bool{}}
}

// Handle carries one claimed attempt of a start_job or stop_job until its run is
// over, the command no longer applies, or ctx ends. The caller cancels the ctx
// of a run's start when it dispatches the run's stop.
func (w *Worker) Handle(ctx context.Context, cmd contract.CommandRecord, attempt int64) error {
	switch cmd.Kind {
	case contract.CommandKindStartJob, contract.CommandKindStopJob:
	case contract.CommandKindRunMaintenance, contract.CommandKindSendNotification:
		return errors.New("worker: not a job command: " + string(cmd.Kind))
	default:
		return errors.New("worker: unknown command kind " + string(cmd.Kind))
	}
	if cmd.StageRunID == nil || cmd.TaskID == nil {
		return errors.New("worker: command " + string(cmd.ID) + " names no stage run")
	}
	fenced, leave := w.enter(*cmd.StageRunID)
	defer leave()
	h := &handling{w: w, cmd: cmd, attempt: attempt, run: *cmd.StageRunID, fence: fenced}
	if cmd.Kind == contract.CommandKindStartJob {
		return h.start(ctx)
	}
	return h.stop(ctx)
}

// handling is one command attempt being carried out.
type handling struct {
	w       *Worker
	cmd     contract.CommandRecord
	attempt int64
	run     contract.UUID
	fence   *fence

	// probed marks that a probe succeeded, which closes an alert an earlier
	// attempt may have left, and alerted that the latest probe failed.
	probed  bool
	alerted bool
	// refused is when the unit was first seen refused for a reservation that was
	// still observed as held.
	refused time.Time
	// queued marks the stop of a unit this process submitted: a job of that
	// submission may still be waiting.
	queued bool
	// found says whether a restarted start saw a result before it stopped
	// anything, nil until it has looked. mustStop marks one that was not taken as
	// a completion, so that the unit is stopped first.
	found    *bool
	mustStop bool
	// badContract marks a start whose Prepare met a repo contract it cannot apply, and toolchainMissing
	// an rw-main start whose [dev] toolchain key config has no row for, and rebaseConflict
	// a rebasing check whose change does not apply on the main branch.
	badContract      bool
	toolchainMissing bool
	rebaseConflict   bool
	// gitKilled is what a Prepare whose git was killed or stalled said of it, redacted, else empty: the host's
	// trouble, not the run's.
	gitKilled string
	// native is where the CLI's own transcript was when the last read copied it into the store, for
	// dropRaw; empty without one.
	native string
}

// restarted reports a later attempt of a start, which only a restarted daemon
// dispatches.
func (h *handling) restarted() bool {
	return h.cmd.Kind == contract.CommandKindStartJob && h.attempt > 1
}

// view is the run as the engine knows it now.
type view struct {
	record contract.StageRunRecord
	run    broker.Run
}

func (h *handling) view(ctx context.Context) (view, error) {
	run, err := h.w.deps.State.BrokerRun(ctx, h.run)
	if err != nil {
		return view{}, err
	}
	// Read second: a record is never older than the capacity read beside it.
	record, err := h.w.deps.State.StageRun(ctx, h.run)
	if err != nil {
		return view{}, err
	}
	out := view{record: record, run: run}
	if over, err := out.over(); err == nil && over {
		h.w.retire(h.fence)
	}
	return out, nil
}

// over reports whether the run has ended. An unknown state is an error.
func (v view) over() (bool, error) {
	switch v.record.State {
	case contract.StageRunStateSucceeded, contract.StageRunStateFailed, contract.StageRunStateStopped:
		return true, nil
	case contract.StageRunStateStarting, contract.StageRunStateRunning, contract.StageRunStateStopping:
		return false, nil
	case contract.StageRunStateWaiting:
		return false, errors.New("worker: a job command names a waiting run " + string(v.record.ID))
	default:
		return false, errors.New("worker: unknown run state " + string(v.record.State))
	}
}

// resolved reports whether the broker has answered the run's request, if one was
// made: its reference, or the lack of one, can be reported.
func (v view) resolved() bool { return !v.run.Unanswered() }

// released reports that the run neither holds nor awaits capacity.
func (v view) released() (bool, error) {
	if !v.resolved() || v.run.Capacity == nil {
		return v.resolved(), nil
	}
	switch v.run.Capacity.Status {
	case contract.BrokerStatusWaiting, contract.BrokerStatusHeld:
		return false, nil
	case contract.BrokerStatusLost, contract.BrokerStatusEnded:
		return true, nil
	default:
		return false, errors.New("worker: unknown broker status " + string(v.run.Capacity.Status))
	}
}

// turn is a mutex that a cancelled caller can give up on.
type turn chan struct{}

func newTurn() turn { return make(turn, 1) }

func (t turn) lock(ctx context.Context) (unlock func(), err error) {
	select {
	case t <- struct{}{}:
		return func() { <-t }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// fetchLock takes clone's own turn in the registry fetches, checkouts, pin removals and
// maintenance's GC all share, so a prune never runs while one of them is still writing the same
// clone, and the reverse.
func (w *Worker) fetchLock(ctx context.Context, clone contract.AbsPath) (unlock func(), err error) {
	return w.deps.CloneLocks.Lock(ctx, string(clone))
}

// fence is the spawn mutex of one run: it orders the check and submission of the
// run's unit against the run's stop.
type fence struct {
	// turn guards stopped and submitted.
	turn
	stopped bool
	// submitted marks a run whose unit this process submitted. Its fence is kept
	// until the run is over: the run's stop may come after every handler has left.
	submitted bool
	// over and users are guarded by the worker's mutex.
	over  bool
	users int
}

func (w *Worker) enter(run contract.UUID) (*fence, func()) {
	w.mu.Lock()
	defer w.mu.Unlock()
	f := w.fences[run]
	if f == nil {
		f = &fence{turn: newTurn()}
		w.fences[run] = f
	}
	f.users++
	return f, func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		if f.users--; f.users == 0 && (!f.submitted || f.over) {
			delete(w.fences, run)
		}
	}
}

// retire marks the fence of a run that is over: no stop needs it any more, so it
// goes with its last handler.
func (w *Worker) retire(f *fence) {
	w.mu.Lock()
	defer w.mu.Unlock()
	f.over = true
}

// pause sleeps for d; it fails only when ctx ends.
func pause(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
	return ctx.Err()
}

// warn logs a failure the worker goes on from; ending ctx is not one.
func (h *handling) warn(ctx context.Context, code string, err error) {
	if ctx.Err() == nil {
		slog.WarnContext(ctx, code, "stage_run_id", string(h.run), "command_id", string(h.cmd.ID), "error", err.Error())
	}
}
