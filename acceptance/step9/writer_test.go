package step9_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/engine"
	"github.com/Shiftuia/faro/store"
	"github.com/Shiftuia/faro/worker"
	"github.com/Shiftuia/faro/worktype"
	_ "modernc.org/sqlite"
)

const writerRevision contract.GitSHA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

type writerLab struct {
	t        *testing.T
	db, peer *sql.DB
	engine   *engine.Engine
	capacity broker.Broker
	cfg      contract.Config
	now      time.Time
	task     contract.UUID
	observe  func()
}

func newWriterLab(t *testing.T, f fakeCLI, autoDefault bool) *writerLab {
	t.Helper()
	path := filepath.Join(f.root, "faro.db")
	pool := func() *sql.DB {
		db, err := sql.Open("sqlite", path+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(0)")
		must(t, err)
		db.SetMaxOpenConns(1)
		t.Cleanup(func() { must(t, db.Close()) })
		return db
	}
	cfg := example[contract.Config](t, "config.example")
	cfg.Broker, cfg.Hostres, cfg.Notify.Target, cfg.Notify.Discord = contract.ConfigBrokerNone, nil, nil, nil
	cfg.Server.RunRoot = contract.AbsPath(f.root)
	cfg.Server.TempRoot = contract.AbsPath(filepath.Join(f.root, "tmp"))
	cfg.Server.WorkspaceRoot = contract.AbsPath(filepath.Join(f.root, "work.space"))
	cfg.WorkTypesDir = contract.AbsPath(filepath.Join(f.root, "declarations"))
	cfg.Routing.Accounts[0].TokenFile = contract.AbsPath(f.tokenFile)
	b := &writerLab{t: t, db: pool(), peer: pool(), cfg: cfg, now: time.Unix(1794188340, 0).UTC()}
	_, err := b.db.Exec("PRAGMA journal_mode=WAL")
	must(t, err)
	must(t, store.MigrateUp(t.Context(), b.db))

	declaration := parseObject(t, shipped.WorkType(t, "research"))
	declaration["decision_auto_default"] = autoDefault
	raw := encode(t, declaration)
	decls, err := worktype.Load(shipped.WithSchemas(t, map[string][]byte{"research.json": raw}))
	must(t, err)
	b.restart()
	must(t, b.engine.ApplyConfig(t.Context(), writerRevision, []engine.WorkTypeBody{{Ref: decls[0].Ref, JSON: raw, Schemas: decls[0].Schemas}}))
	spec := example[contract.TaskSpec](t, "task-spec.research")
	spec.WorkType, spec.Repos = "research", []contract.TaskRepo{}
	got, err := b.engine.CreateTask(t.Context(), cfg.Clients[0].Actor, spec, hash(encode(t, spec)))
	must(t, err)
	b.task = got.TaskID
	return b
}

func (b *writerLab) restart() {
	b.t.Helper()
	b.capacity = broker.NewNone()
	b.engine = engine.NewWithBroker(b.db, b.cfg, writerRevision, func() time.Time { return b.now }, func() {
		if b.observe != nil {
			b.observe()
		}
	}, b.capacity)
	must(b.t, b.engine.Startup(b.t.Context()))
}

func (b *writerLab) claim(stageAttempt int, commandAttempt int64) (contract.CommandRecord, contract.Job) {
	b.t.Helper()
	ctx := b.t.Context()
	must(b.t, b.engine.Schedule(ctx))
	cmd := contract.CommandRecord{Kind: contract.CommandKindStartJob, TaskID: &b.task}
	var raw []byte
	var run contract.UUID
	err := b.peer.QueryRowContext(ctx, `
SELECT o.id, r.id, o.payload_json
FROM outbox o JOIN stage_runs r ON r.id = o.stage_run_id
WHERE r.task_id = ? AND r.stage = 'execute' AND r.attempt = ? AND o.kind = 'start_job' AND o.state = 'pending'
`, b.task, stageAttempt).Scan(&cmd.ID, &run, &raw)
	must(b.t, err)
	cmd.StageRunID, cmd.Payload = &run, parseObject(b.t, raw)
	claimed, err := b.engine.ClaimCommandAttempt(ctx, string(cmd.ID), commandAttempt-1, "")
	must(b.t, err)
	eq(b.t, "claimed command", claimed, 1)
	must(b.t, b.engine.ReconcileCapacity(ctx))
	var payload contract.CommandPayloadStartJob
	must(b.t, json.Unmarshal(raw, &payload))
	return cmd, payload.Job
}

func (b *writerLab) worker(state worker.State, units *unitFake, process worker.Process) *worker.Worker {
	b.t.Helper()
	w := worker.New(worker.Dependencies{
		State: state, Systemd: units, Launcher: b.capacity.(broker.Launcher), Process: process, Runners: bind().runners,
		Now: func() time.Time { return b.now }, Revision: writerRevision, Executable: "faro",
		Instructions: func(context.Context, contract.Job) (string, string, error) {
			return "Pinned role.", "Pinned stage.", nil
		},
	})
	units.worker = w
	return w
}

func (b *writerLab) run(job contract.Job) contract.StageRunRecord {
	b.t.Helper()
	got, err := b.engine.StageRun(b.t.Context(), job.StageRunID)
	must(b.t, err)
	return got
}

type observedWriter struct {
	*engine.Engine
	afterStart func(context.Context)
	completion func(context.Context, contract.EventRecord, contract.EventRecord) error
	ended      *contract.EventRecord
}

func (s *observedWriter) Submit(ctx context.Context, report contract.EventRecord) error {
	if report.Kind == contract.EventKindStageRunEnded {
		s.ended = &report
	}
	if err := s.Engine.Submit(ctx, report); err != nil {
		return err
	}
	if report.Kind == contract.EventKindStageRunStarted && s.afterStart != nil {
		s.afterStart(ctx)
	}
	return nil
}

func (s *observedWriter) SubmitCompletion(ctx context.Context, start, end contract.EventRecord) error {
	s.ended = &end
	if s.completion != nil {
		return s.completion(ctx, start, end)
	}
	return s.Engine.SubmitCompletion(ctx, start, end)
}

type sessionProcess struct {
	worker.Process
	handle string
}

type observedProcess struct {
	worker.Process
	inspect func(worker.Invocation)
}

func (p observedProcess) Run(ctx context.Context, in worker.Invocation) (worker.InvocationResult, error) {
	p.inspect(in)
	return p.Process.Run(ctx, in)
}

// AC-7. The portable process invocation supplies the selected account home;
// the adapter supplies its CLI-specific environment at launch.
func testWorkerEnvironmentPort(t *testing.T) {
	raw := withSession(research(t, fixture(t, "structured-ok")), "a1", "__FARO_SESSION__")
	f := fakeClaude(t, replay{stdout: raw, bindSession: true})
	b := newWriterLab(t, f, false)
	cmd, job := b.claim(1, 1)
	process := observedProcess{bind().process, func(in worker.Invocation) {
		eq(t, "token file at the process port", in.Job.Spec.Agent.TokenFile, contract.AbsPath(f.tokenFile))
		for name := range in.Env {
			if strings.HasPrefix(name, "CLAUDE_") {
				t.Errorf("worker set adapter-owned environment key %s", name)
			}
		}
	}}
	units := &unitFake{}
	must(t, b.worker(b.engine, units, process).Handle(f.testContext(t), cmd, 1))
	must(t, units.err)
	f.count(t, 1)
	record := b.run(job)
	eq(t, "stage outcome", record.State, contract.StageRunStateSucceeded)
	eq(t, "adapter's child config directory", string(f.call(t, 1, "home")), filepath.Join(string(job.Paths.RunDir), "cli"))
	eq(t, "allowed child temp directory", string(f.call(t, 1, "tmpdir")), string(*record.TempDir))
}

func (p sessionProcess) Run(ctx context.Context, in worker.Invocation) (worker.InvocationResult, error) {
	jobAgent := *in.Job.Spec.Agent
	jobAgent.Session.SessionID = p.handle
	in.Job.Spec.Agent = &jobAgent
	return p.Process.Run(ctx, in)
}

// AC-4. Commit a live start before outcome evidence exists. A confirmed handle
// can differ from the launch hint, and a spawn failure confirms nothing.
func testConfirmedSession(t *testing.T) {
	t.Run("confirmed-handle-reaches-retry", func(t *testing.T) {
		const confirmed = "00000000-0000-4000-8000-0000000000b2"
		first := fixture(t, "v1-five-hour-429")
		second := withSession(research(t, fixture(t, "resume-ok")), "a1", "__FARO_SESSION__")
		f := fakeClaude(t, replay{stdout: first, code: 1}, replay{stdout: second, bindSession: true})
		b := newWriterLab(t, f, false)
		cmd, job := b.claim(1, 1)
		if job.Spec.Agent.Session.SessionID == confirmed {
			t.Fatal("fixture requires distinct hint and confirmed handle")
		}
		units := &unitFake{reportLive: true}
		state := watchLiveStart(t, b, job, units)
		w := b.worker(state, units, sessionProcess{bind().process, confirmed})
		must(t, w.Handle(f.testContext(t), cmd, 1))
		must(t, units.err)
		record := b.run(job)
		eq(t, "predecessor failure class", *record.FailureClass, contract.FailureClassLimit)
		eq(t, "terminal invocation count", len(record.Invocations), 1)
		assertSession(t, "terminal invocation", record.Invocations[0].SessionID, confirmed)
		assertSession(t, "terminal run", record.SessionID, confirmed)
		b.now = b.now.Add(2 * time.Minute)
		must(t, b.engine.ReconcileCapacity(t.Context()))
		cmd, retry := b.claim(2, 1)
		eq(t, "retry mode", retry.Spec.Agent.Session.Mode, contract.AgentSpecSessionModeResume)
		eq(t, "retry uses the runner-confirmed handle", retry.Spec.Agent.Session.SessionID, confirmed)
		unit := &unitFake{}
		must(t, b.worker(b.engine, unit, bind().process).Handle(f.testContext(t), cmd, 1))
		must(t, unit.err)
		// X-51: the retry's own CLI directory holds no transcript of that
		// session, so its CLI starts a fresh one instead of a failing resume.
		argv := f.argv(t, 2)
		eq(t, "retry CLI resumes no missing session", slices.Contains(argv, "--resume"), false)
		eq(t, "retry CLI starts a fresh session", flag(t, argv, "--session-id") != confirmed, true)
		eq(t, "retry outcome", b.run(retry).State, contract.StageRunStateSucceeded)
	})
	t.Run("early-failure-leaves-no-handle", func(t *testing.T) {
		f := fakeClaude(t)
		// The fixture PATH contains only the fake. Remove even that executable.
		must(t, os.Remove(filepath.Join(f.root, "claude")))
		b := newWriterLab(t, f, false)
		cmd, job := b.claim(1, 1)
		units := &unitFake{reportLive: true}
		w := b.worker(watchLiveStart(t, b, job, units), units, bind().process)
		must(t, w.Handle(f.testContext(t), cmd, 1))
		f.count(t, 0)
		record := b.run(job)
		eq(t, "early failure class", *record.FailureClass, contract.FailureClassSpawnError)
		assertSession(t, "early failed run", record.SessionID, "")
		must(t, b.engine.ReconcileCapacity(t.Context()))
		_, retry := b.claim(2, 1)
		eq(t, "retry starts a fresh session", retry.Spec.Agent.Session.Mode, contract.AgentSpecSessionModeNew)
	})
	t.Run("process-without-session-evidence", func(t *testing.T) {
		f := fakeClaude(t, replay{code: 1, stderr: []byte("exited before emitting an event\n")})
		in := invocation(t, f)
		got, err := bind().run(f.testContext(t), in)
		must(t, err)
		f.count(t, 1)
		eq(t, "empty event stream has a protocol failure", got.Failure != nil && got.Failure.Class == contract.FailureClassProtocolError, true)
		assertSession(t, "runner with no session evidence", got.session, "")
	})
}

func watchLiveStart(t *testing.T, b *writerLab, job contract.Job, units *unitFake) *observedWriter {
	t.Helper()
	return &observedWriter{Engine: b.engine, afterStart: func(ctx context.Context) {
		started := b.run(job)
		eq(t, "live start committed", started.State, contract.StageRunStateRunning)
		_, err := os.Stat(runFile(job, "exit.json"))
		eq(t, "live start precedes exit record", errors.Is(err, os.ErrNotExist), true)
		assertSession(t, "live run before runner confirmation", started.SessionID, "")
		units.finish(ctx)
	}}
}

func assertSession(t *testing.T, where string, got *string, want string) {
	t.Helper()
	if want == "" {
		if got != nil {
			t.Errorf("%s persisted an unconfirmed session handle", where)
		}
	} else if got == nil || *got != want {
		t.Errorf("%s did not persist the runner-confirmed session handle", where)
	}
}

// AC-5. Interrupt the real writer after it reads the end, before its transaction
// commits. A restarted writer recovers the same invocation once and admits the
// retry with its baseline. Replaying a committed end must leave the charge alone.
// INV-9
func testCostWriterRecovery(t *testing.T) {
	first := withSession(fixture(t, "v1-five-hour-429"), "b2", "__FARO_SESSION__")
	first = changeResult(t, first, func(event map[string]json.RawMessage) {
		event["total_cost_usd"] = json.RawMessage("0.08004")
	})
	second := withSession(research(t, fixture(t, "resume-ok")), "a1", "__FARO_SESSION__")
	f := fakeClaude(t, replay{stdout: first, code: 1, bindSession: true}, replay{stdout: second, bindSession: true})
	b := newWriterLab(t, f, false)
	cmd, job := b.claim(1, 1)
	units := &unitFake{}
	ctx, crash := context.WithCancel(f.testContext(t))
	defer crash()
	state := &observedWriter{Engine: b.engine, completion: func(ctx context.Context, start, end contract.EventRecord) error {
		reads := 0
		b.observe = func() {
			reads++
			if reads == 2 {
				b.checkChargeRows(0)
				crash()
			}
		}
		defer func() { b.observe = nil }()
		err := b.engine.SubmitCompletion(ctx, start, end)
		eq(t, "writer reached the end report before interruption", reads, 2)
		eq(t, "completion failed before commit", err != nil, true)
		return err
	}}
	err := b.worker(state, units, bind().process).Handle(ctx, cmd, 1)
	eq(t, "first handler interrupted", errors.Is(err, context.Canceled), true)
	must(t, units.err)
	eq(t, "invocation evidence before crash", len(exitRecord(t, job).Invocations), 1)
	b.checkChargeRows(0)
	eq(t, "start rolled back with end", b.run(job).StartedAt == nil, true)

	b.restart()
	cmd, job = b.claim(1, 2)
	freshUnits := &unitFake{view: worker.Unit{State: worker.UnitInactive}}
	restarted := &observedWriter{Engine: b.engine}
	must(t, b.worker(restarted, freshUnits, bind().process).Handle(f.testContext(t), cmd, 2))
	eq(t, "recovery started no new unit", freshUnits.starts, 0)
	f.count(t, 1)
	record := b.run(job)
	eq(t, "recovered invocation count", len(record.Invocations), 1)
	checkReportedTotal(t, record.Invocations[0], "0.08004")
	b.checkChargeRows(1)
	checkNoAccountWrites(t, f)

	// X-38: the restart collected the run's own rate limit, so its retry
	// waits for the reset like any other.
	eq(t, "recovered failure class", record.FailureClass != nil && *record.FailureClass == contract.FailureClassLimit, true)
	b.now = b.now.Add(2 * time.Minute)
	must(t, b.engine.ReconcileCapacity(t.Context()))
	cmd, retry := b.claim(2, 1)
	base := retry.Spec.Agent.Session.PreviousTotalCostUSD
	if base == nil || string(*base) != "0.08004" {
		t.Error("retry job.v1 did not recover the committed cumulative baseline")
	}
	retryUnits := &unitFake{}
	retryState := &observedWriter{Engine: b.engine}
	must(t, b.worker(retryState, retryUnits, bind().process).Handle(f.testContext(t), cmd, 1))
	must(t, retryUnits.err)
	f.count(t, 2)
	eq(t, "retry was collected", b.run(retry).State, contract.StageRunStateSucceeded)
	must(t, b.engine.Submit(t.Context(), *restarted.ended))
	must(t, b.engine.Submit(t.Context(), *retryState.ended))
	b.checkChargeRows(2)
	firstCost, secondCost := b.run(job).Invocations[0], b.run(retry).Invocations[0]
	eq(t, "recovered first delta exists", firstCost.Usage.CostUSD != nil, true)
	eq(t, "retry delta exists", secondCost.Usage.CostUSD != nil, true)
	eq(t, "first delta persisted once", string(*firstCost.Usage.CostUSD), "0.08004")
	// X-51: the retry's CLI directory lacks the session, so the retry starts
	// fresh and its whole reported total is its own spend.
	eq(t, "retry started fresh", slices.Contains(f.argv(t, 2), "--resume"), false)
	checkCost(t, secondCost.Usage, 4, 74, "0.0831904")
	checkReportedTotal(t, secondCost, "0.0831904")
	checkNoAccountWrites(t, f)
}

func (b *writerLab) checkChargeRows(want int) {
	b.t.Helper()
	var n int
	must(b.t, b.peer.QueryRow("SELECT count(*) FROM invocations WHERE cost_usd IS NOT NULL").Scan(&n))
	eq(b.t, "committed charged invocation count", n, want)
}

// AC-3. The pinned declaration decides whether the exact same cancel default
// is accepted by the executable payload or sent through one repair.
func testStageValidationPolicy(t *testing.T, faro string) {
	for _, autoDefault := range []bool{true, false} {
		t.Run(fmt.Sprintf("auto-default-%t", autoDefault), func(t *testing.T) {
			blocked := withSession(blockedResult(t, fixture(t, "structured-ok")), "a1", "__FARO_SESSION__")
			done := withSession(research(t, fixture(t, "resume-ok")), "a1", "__FARO_SESSION__")
			f := fakeClaude(t, replay{stdout: blocked, bindSession: true}, replay{stdout: done, bindSession: true})
			b := newWriterLab(t, f, autoDefault)
			cmd, job := b.claim(1, 1)
			units := &unitFake{payload: func(ctx context.Context, runDir string) error {
				payload := exec.CommandContext(ctx, faro, "worker", "exec", runDir)
				output, err := payload.CombinedOutput()
				if err != nil {
					return fmt.Errorf("fixture payload: %w\n%s", err, output)
				}
				return nil
			}}
			must(t, b.worker(b.engine, units, bind().process).Handle(f.testContext(t), cmd, 1))
			must(t, units.err)
			record := b.run(job)
			eq(t, "writer accepted collected stage result", record.State, contract.StageRunStateSucceeded)
			if !autoDefault {
				f.count(t, 2)
				eq(t, "repair routed on corrected result", *record.RoutingKey, contract.StageOutcomeDone)
				return
			}
			if policy := job.Spec.Agent.DecisionAutoDefault; policy == nil || !*policy {
				t.Error("enabled decision_auto_default missing from job.v1")
			}
			entries, err := os.ReadDir(filepath.Join(f.root, "calls"))
			must(t, err)
			if len(entries) != 1 {
				t.Errorf("valid cancel default triggered %d repair calls", len(entries)-1)
			}
			eq(t, "writer accepted blocked routing", *record.RoutingKey, contract.StageOutcomeBlocked)
			var kind, option string
			var deadline sql.NullString
			must(t, b.peer.QueryRow("SELECT kind, default_option, deadline FROM gates WHERE task_id = ? AND state = 'open'", b.task).
				Scan(&kind, &option, &deadline))
			eq(t, "writer opened a decision gate", kind, "decision")
			eq(t, "writer accepted the cancel default", option, "cancel")
			eq(t, "automatic default has a deadline", deadline.Valid, true)
		})
	}
	t.Run("writer-rejects-disabled-default-even-on-success-report", func(t *testing.T) {
		raw := withSession(research(t, fixture(t, "structured-ok")), "a1", "__FARO_SESSION__")
		f := fakeClaude(t, replay{stdout: raw, bindSession: true})
		b := newWriterLab(t, f, false)
		cmd, job := b.claim(1, 1)
		state := &observedWriter{Engine: b.engine, completion: func(ctx context.Context, start, end contract.EventRecord) error {
			result := end.Payload["result"].(map[string]any)
			result["routing_key"], result["body"] = "blocked", blockedBody(t)
			return b.engine.SubmitCompletion(ctx, start, end)
		}}
		units := &unitFake{}
		must(t, b.worker(state, units, bind().process).Handle(f.testContext(t), cmd, 1))
		must(t, units.err)
		record := b.run(job)
		eq(t, "writer rejected the invalid stage result", record.State, contract.StageRunStateFailed)
		eq(t, "writer failure class", *record.FailureClass, contract.FailureClassInvalidOutput)
	})
}
