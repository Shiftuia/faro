package step8_test

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/brokertest"
	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	host "github.com/Shiftuia/faro/adapters/hostres"
	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
	"github.com/Shiftuia/faro/dispatch"
	"github.com/Shiftuia/faro/engine"
	"github.com/Shiftuia/faro/store"
	"github.com/Shiftuia/faro/worker"
	"github.com/Shiftuia/faro/worker/delivertest"
	"github.com/Shiftuia/faro/worker/runnertest"
	"github.com/Shiftuia/faro/worktype"
	_ "modernc.org/sqlite"
)

type object = map[string]any

const revision = contract.GitSHA("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
const roleText = "Use the pinned role instructions."
const stageText = "Use the pinned stage instructions."

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func want[T comparable](t *testing.T, got, expected T) {
	t.Helper()
	if got != expected {
		t.Fatalf("got %v, want %v", got, expected)
	}
}

func id(n int) contract.UUID { return contract.UUID(fmt.Sprintf("0193a1b2-0000-7000-8000-%012x", n)) }

func canonicalNow(t *testing.T) string {
	t.Helper()
	ts, err := store.CanonicalTS(stamp())
	must(t, err)
	return ts
}

func stamp() string { return time.Now().UTC().Format(time.RFC3339Nano) }

func read(t *testing.T, path string) []byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	must(t, err)
	return raw
}

func encode(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	must(t, err)
	return raw
}

func parse[T any](t *testing.T, raw []byte) T {
	t.Helper()
	var v T
	must(t, json.Unmarshal(raw, &v))
	return v
}

func example[T any](t *testing.T, name string) T { return shipped.Instance[T](t, name) }

func hash(raw []byte) contract.SHA256 {
	return contract.SHA256(fmt.Sprintf("%x", sha256.Sum256(raw)))
}

func scalar[T any](t *testing.T, db *sql.DB, query string, args ...any) T {
	t.Helper()
	var v T
	must(t, db.QueryRow(query, args...).Scan(&v))
	return v
}

func execSQL(t *testing.T, db *sql.DB, query string, args ...any) {
	t.Helper()
	_, err := db.Exec(query, args...)
	must(t, err)
}

// The engine still drives the real manager's port while the manager follows
// the same fake server. The indirection resolves the journal constructor cycle.
type brokerPort struct{ broker.Broker }

type lab struct {
	t        *testing.T
	db, peer *sql.DB
	cfg      contract.Config
	e        *engine.Engine
	manager  *host.Manager
	server   *wireServer
	fake     *brokertest.Fake
	local    broker.Broker
	units    *unitFake
	process  *processFake
	worker   *worker.Worker
	run      context.Context
	halt     context.CancelFunc
	runDone  []<-chan struct{}
	sender   interface {
		Send(context.Context, contract.CommandRecord, int64) error
	}
	holdLaunch      bool
	launchSeen      chan struct{}
	launchCancelled chan struct{}
	holdStarted     bool
	startedSeen     chan contract.EventRecord
	resumeStarted   <-chan struct{}
	beforeEnd       func(context.Context, contract.EventRecord) error
	afterEnd        func(context.Context, contract.EventRecord) error
	instructions    func(context.Context, contract.Job) (string, string, error)
	deliverer       *deliverFake
}

func scenario(t *testing.T, mode string, fn func(*lab)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		b := newLab(t, mode)
		defer b.close()
		b.boot()
		fn(b)
	})
}

func scenarioWithEscalation(t *testing.T, fn func(*lab)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		b := newLab(t, "none")
		defer b.close()
		role := b.cfg.Roles["research"]
		role.WorkTypes = append(role.WorkTypes, "follow-up")
		b.cfg.Roles["research"] = role
		raw := shipped.WorkType(t, "research")
		parent := parse[object](t, raw)
		child := parse[object](t, raw)
		child["name"] = "follow-up"
		child["intake"].(object)["aliases"] = []object{}
		parent["stages"] = parent["stages"].([]any)[:1]
		parent["terminal_outcomes"] = []string{"escalated"}
		var edges []any
		for _, item := range parent["edges"].([]any) {
			edge := item.(object)
			if edge["from"] != "execute" {
				continue
			}
			if edge["on"] == "done" {
				edge["to"] = object{"stage": nil, "gate": nil, "end": nil,
					"escalate": object{"work_type": "follow-up", "reason": "Investigate the follow-up evidence."}}
			}
			edges = append(edges, edge)
		}
		parent["edges"] = edges
		b.pin(map[string][]byte{"research.json": encode(t, parent), "follow-up.json": encode(t, child)})
		b.boot()
		fn(b)
	})
}

func newLab(t *testing.T, mode string) *lab {
	t.Helper()
	// The worker checks every configured path component before writing files.
	dir, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	short, err := os.MkdirTemp("", "f8-")
	must(t, err)
	t.Cleanup(func() { must(t, os.RemoveAll(short)) })
	tempRoot, err := filepath.EvalSymlinks(short)
	must(t, err)
	pool := func() *sql.DB {
		db, err := sql.Open("sqlite", filepath.Join(dir, "faro.db")+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(0)")
		must(t, err)
		db.SetMaxOpenConns(1)
		t.Cleanup(func() { must(t, db.Close()) })
		return db
	}
	cfg := example[contract.Config](t, "config.example")
	cfg.Broker = contract.ConfigBroker(mode)
	cfg.Notify.Target, cfg.Notify.Discord = nil, nil
	cfg.Server.RunRoot = contract.AbsPath(dir)
	cfg.Server.TempRoot = contract.AbsPath(tempRoot)
	cfg.Server.WorkspaceRoot = contract.AbsPath(filepath.Join(dir, "workspaces"))
	cfg.WorkTypesDir = contract.AbsPath(filepath.Join(dir, "declarations"))
	cfg.Routing.Accounts[0].MaxConcurrent = 2
	cfg.Routing.Accounts[0].TokenFile = contract.AbsPath(filepath.Join(dir, "account.token"))
	must(t, os.WriteFile(string(cfg.Routing.Accounts[0].TokenFile), []byte("CLAUDE_CODE_OAUTH_TOKEN=step8-fixture-token\n"), 0600))
	// A deliver run's Prepare makes sure its target's clone exists. The lab's
	// is local, so no run reaches a configured network remote.
	for i, repo := range cfg.Repos {
		if repo.ID == "second-brain" {
			clone := filepath.Join(dir, "second-brain")
			init := exec.Command("git", "init", "-q", "-b", "main", clone)
			init.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")
			if raw, err := init.CombinedOutput(); err != nil {
				t.Fatalf("git init: %v\n%s", err, raw)
			}
			cfg.Repos[i].Path, cfg.Repos[i].Remote = contract.AbsPath(clone), clone
		}
	}
	b := &lab{t: t, db: pool(), peer: pool(), cfg: cfg}
	execSQL(t, b.db, "PRAGMA journal_mode=WAL")
	must(t, store.MigrateUp(t.Context(), b.db))
	switch mode {
	case "hostres":
		b.cfg.Hostres.SessionsFile = contract.AbsPath(filepath.Join(dir, "sessions.json"))
		b.cfg.Hostres.TenantTokenFile = contract.AbsPath(filepath.Join(dir, "fixture-token"))
		b.cfg.Hostres.Endpoint = contract.Endpoint("unix://" + filepath.Join(dir, "fake.sock"))
		b.cfg.Hostres.SessionTtlS = 15
		b.cfg.Hostres.TimeoutS = 2
		b.cfg.Hostres.AlertAfterS = 3
		must(t, os.WriteFile(string(b.cfg.Hostres.TenantTokenFile), []byte(fixtureSecret), 0600))
		// The adapter resolves its own executable; the unit fake checks argv[0].
		executable := contract.AbsPath(filepath.Join(dir, "hostres"))
		must(t, os.WriteFile(string(executable), []byte("#!/bin/sh\nexit 70\n"), 0700))
		b.cfg.Hostres.Executable = &executable
		b.server = newWireServer(b)
	case "fake":
		b.cfg.Hostres = nil
		b.fake = brokertest.NewFake(broker.Status(contract.BrokerStatusHeld))
		b.local = b.fake
	case "none":
		b.cfg.Hostres = nil
		b.local = broker.NewNone()
	default:
		t.Fatalf("unknown fixture broker %q", mode)
	}
	b.process = &processFake{t: t}
	b.deliverer = &deliverFake{memory: delivertest.NewMemory(), held: map[string]chan struct{}{}}
	payload, killPayload := context.WithCancel(t.Context())
	b.units = &unitFake{t: t, payload: payload, killPayload: killPayload, server: b.server, peer: b.peer, units: make(map[string]*fakeUnit)}
	if b.cfg.Hostres != nil && b.cfg.Hostres.Executable != nil {
		b.units.launcher = string(*b.cfg.Hostres.Executable)
	}
	return b
}

func (b *lab) pin(files map[string][]byte) {
	b.t.Helper()
	must(b.t, os.Mkdir(string(b.cfg.WorkTypesDir), 0700))
	for name, raw := range files {
		must(b.t, os.WriteFile(filepath.Join(string(b.cfg.WorkTypesDir), name), raw, 0600))
	}
	decls, err := worktype.Load(files)
	must(b.t, err)
	refs := make([]contract.WorkTypeRef, 0, len(decls))
	for _, d := range decls {
		refs = append(refs, d.Ref)
	}
	event := example[contract.EventRecord](b.t, "event.config-applied")
	event.Payload["work_types"], event.Payload["config"] = refs, b.cfg
	event.Payload["config_sha256"] = hash(encode(b.t, b.cfg))
	ts, err := store.CanonicalTS(stamp())
	must(b.t, err)
	execSQL(b.t, b.db, "INSERT INTO events(id,ts,kind,actor_kind,actor_id,payload_json) VALUES(?,?,'config.applied','system','engine',?)",
		id(1), ts, string(encode(b.t, event.Payload)))
	for _, d := range decls {
		execSQL(b.t, b.db, "INSERT INTO work_types VALUES(?,?,?,?,?)", d.Ref.SHA256, d.Ref.Name, d.Ref.Version, string(encode(b.t, d.Decl)), id(1))
	}
}

func (b *lab) boot() {
	b.t.Helper()
	b.bootWithCheckout(func(_ context.Context, job contract.Job) error {
		return os.MkdirAll(string(job.Paths.Workspace), 0700)
	})
}

func (b *lab) bootWithCheckout(checkout func(context.Context, contract.Job) error) {
	b.t.Helper()
	var deps worker.Dependencies
	setFixtureCheckout(&deps, func(ctx context.Context, job contract.Job, _ repoPins) error {
		return checkout(ctx, job)
	})
	b.bootWithWorker(deps)
}

func (b *lab) bootWithRepoCheckout() {
	b.t.Helper()
	b.bootWithWorker(worker.Dependencies{Checkout: worker.RepoCheckout(0)})
}

type repoPins = map[contract.Key]contract.GitSHA

// The fixture observes the arguments from either version of Checkout so the
// missing pins can be reported at the call boundary on the unfixed branch.
func setFixtureCheckout(deps *worker.Dependencies, checkout func(context.Context, contract.Job, repoPins) error) {
	port := reflect.ValueOf(&deps.Checkout).Elem()
	port.Set(reflect.MakeFunc(port.Type(), func(args []reflect.Value) []reflect.Value {
		var pins repoPins
		if len(args) == 3 {
			pins = args[2].Convert(reflect.TypeFor[repoPins]()).Interface().(repoPins)
		}
		err := checkout(args[0].Interface().(context.Context), args[1].Interface().(contract.Job), pins)
		return []reflect.Value{reflect.ValueOf(&err).Elem()}
	}))
}

func (b *lab) bootWithWorker(deps worker.Dependencies) {
	b.t.Helper()
	if _, err := os.Stat(string(b.cfg.WorkTypesDir)); errors.Is(err, os.ErrNotExist) {
		b.pin(shipped.WorkTypes(b.t))
	}
	b.run, b.halt = context.WithCancel(b.t.Context())
	b.startedSeen = make(chan contract.EventRecord, 8)
	port := &brokerPort{b.local}
	b.e = engine.NewWithBroker(b.db, b.cfg, revision, time.Now, nil, port)
	var launcher broker.Launcher
	if b.server != nil {
		b.manager = host.New(host.StateFor(b.e), b.cfg, b.server)
		port.Broker, launcher = b.manager, b.manager
	} else if b.fake != nil {
		launcher = plainLauncher{}
	} else {
		launcher = b.local.(broker.Launcher)
	}
	must(b.t, b.e.Startup(b.t.Context()))
	b.launchSeen = make(chan struct{}, 8)
	b.launchCancelled = make(chan struct{}, 8)
	deps.State, deps.Systemd = &workerState{Engine: b.e, b: b}, b.units
	deps.Launcher, deps.Process = &launchBarrier{Launcher: launcher, b: b}, b.process
	deps.Deliverers = map[contract.Key]worker.Deliverer{"vault": b.deliverer}
	deps.Runners = step8Runners(b.t)
	deps.Instructions = func(ctx context.Context, job contract.Job) (string, string, error) {
		if b.instructions != nil {
			return b.instructions(ctx, job)
		}
		return roleText, stageText, nil
	}
	deps.Now, deps.Revision, deps.Executable = time.Now, revision, "faro"
	deps.Repos = shipped.Remotes(b.cfg)
	w := worker.New(deps)
	b.worker = w
	if startup, ok := any(w).(interface{ Startup(context.Context) error }); ok {
		must(b.t, startup.Startup(b.t.Context()))
	}
	b.units.mu.Lock()
	b.units.execPayload = w.Exec
	b.units.mu.Unlock()
	b.sender = dispatch.NewRunner(w.Handle)
	b.background("engine", b.e.Run)
	if b.manager != nil {
		b.background("manager", b.manager.Run)
	}
	b.pump()
}

// step8Runners is the payload's runner registry. The fake process answers
// every turn itself, so the runner it names never starts a process.
func step8Runners(t *testing.T) map[contract.CLI]worker.Runner {
	return map[contract.CLI]worker.Runner{contract.CLISubscription: runnertest.NewFake(t)}
}

func (b *lab) background(name string, run func(context.Context) error) {
	ctx := b.run
	done := make(chan struct{})
	b.runDone = append(b.runDone, done)
	go func() {
		err := run(ctx)
		if err != nil && ctx.Err() == nil && !errors.Is(err, context.Canceled) {
			b.t.Errorf("%s returned: %v", name, err)
		}
		close(done)
	}()
}

func (b *lab) close() {
	b.shutdown()
	b.units.killPayload()
	b.pump()
}

func (b *lab) shutdown() {
	b.t.Helper()
	if b.halt == nil {
		return
	}
	b.halt()
	b.pump()
	for _, done := range b.runDone {
		select {
		case <-done:
		default:
			b.t.Error("daemon goroutine survived shutdown")
		}
	}
	b.runDone = nil
	b.halt = nil
}

type launchBarrier struct {
	broker.Launcher
	b *lab
}

func (l *launchBarrier) Launch(ctx context.Context, run broker.Run, argv []string) (broker.Launch, error) {
	launch, err := l.Launcher.Launch(ctx, run, argv)
	if err != nil || !l.b.holdLaunch {
		return launch, err
	}
	l.b.launchSeen <- struct{}{}
	<-ctx.Done()
	l.b.launchCancelled <- struct{}{}
	// An external read may complete despite concurrent cancellation. The
	// checked StartTransientUnit call must still reject a cancelled context.
	return launch, nil
}

func (b *lab) pump() { synctest.Wait() }

// advance moves the synctest bubble's virtual clock.
func advance(d time.Duration) {
	time.Sleep(d) //nolint:forbidigo // the bubble's clock: no real time passes
}

func (b *lab) until(what string, predicate func() bool) {
	b.t.Helper()
	for range 241 {
		b.pump()
		if predicate() {
			return
		}
		advance(time.Second)
	}
	b.t.Fatal("timed out waiting for " + what)
}

func (b *lab) intake(key string) contract.UUID {
	b.t.Helper()
	return b.intakeWithRepos(key, "research", []contract.TaskRepo{})
}

func (b *lab) intakeWithRepos(key string, workType contract.Key, repos []contract.TaskRepo) contract.UUID {
	b.t.Helper()
	spec := example[contract.TaskSpec](b.t, "task-spec.research")
	spec.IdempotencyKey = contract.IdempotencyKey(key)
	spec.Repos = repos
	spec.WorkType = workType
	got, err := b.e.CreateTask(b.t.Context(), b.cfg.Clients[0].Actor, spec, hash(encode(b.t, spec)))
	must(b.t, err)
	return got.TaskID
}

func (b *lab) dispatchOne(kind contract.CommandKind, run contract.UUID) contract.CommandRecord {
	b.t.Helper()
	var command contract.CommandRecord
	b.until("dispatchable "+string(kind), func() bool {
		return scalar[int](b.t, b.peer, "SELECT count(*) FROM outbox WHERE stage_run_id=? AND kind=? AND state='pending'", run, kind) == 1
	})
	ctx := b.run
	must(b.t, dispatch.Once(ctx, b.db, canonicalNow(b.t), 32,
		func(ctx context.Context, cmdID string, attempt int64, now string) (int64, error) {
			match := scalar[int](b.t, b.peer, "SELECT count(*) FROM outbox WHERE id=? AND stage_run_id=? AND kind=?", cmdID, run, kind)
			if match == 0 {
				return 0, nil
			}
			return b.e.ClaimCommandAttempt(ctx, cmdID, attempt, now)
		},
		func(cmd contract.CommandRecord, attempt int64) error {
			command = cmd
			sender := b.sender
			b.background(string(kind), func(ctx context.Context) error { return sender.Send(ctx, cmd, attempt) })
			return nil
		}))
	want(b.t, command.Kind, kind)
	b.pump()
	return command
}

func (b *lab) start(task contract.UUID, stage string) contract.Job {
	b.t.Helper()
	return b.redispatch(b.admitted(task, stage))
}

func (b *lab) admitted(task contract.UUID, stage string) contract.UUID {
	b.t.Helper()
	var run contract.UUID
	b.until("stage admission", func() bool {
		err := b.peer.QueryRow("SELECT id FROM stage_runs WHERE task_id=? AND stage=? AND state='starting'", task, stage).Scan(&run)
		if errors.Is(err, sql.ErrNoRows) {
			return false
		}
		must(b.t, err)
		return true
	})
	return run
}

func (b *lab) redispatch(run contract.UUID) contract.Job {
	b.t.Helper()
	c := b.dispatchOne(contract.CommandKindStartJob, run)
	return parse[contract.Job](b.t, encode(b.t, c.Payload["job"]))
}

func (b *lab) cancel(task contract.UUID) {
	b.t.Helper()
	_, err := b.e.CancelTask(b.t.Context(), b.cfg.Clients[0].Actor, task,
		contract.CancelRequest{IdempotencyKey: contract.IdempotencyKey("cancel:" + string(task))})
	must(b.t, err)
	b.pump()
}

func (b *lab) stop(j contract.Job) contract.CommandRecord {
	b.t.Helper()
	return b.dispatchOne(contract.CommandKindStopJob, j.StageRunID)
}

func (b *lab) countEvent(j contract.Job, kind string) int {
	b.t.Helper()
	return scalar[int](b.t, b.peer, "SELECT count(*) FROM events WHERE stage_run_id=? AND kind=?", j.StageRunID, kind)
}

func (b *lab) attempts(j contract.Job, kind string) int {
	b.t.Helper()
	return scalar[int](b.t, b.peer, "SELECT attempts FROM outbox WHERE stage_run_id=? AND kind=?", j.StageRunID, kind)
}

func (b *lab) state(j contract.Job) string {
	b.t.Helper()
	return scalar[string](b.t, b.peer, "SELECT state FROM stage_runs WHERE id=?", j.StageRunID)
}

func (b *lab) capacity(j contract.Job) broker.Run {
	b.t.Helper()
	run, err := b.e.BrokerRun(b.t.Context(), j.StageRunID)
	must(b.t, err)
	return run
}

func (b *lab) detail(j contract.Job) contract.TaskDetail {
	b.t.Helper()
	asOf := contract.Timestamp(canonicalNow(b.t))
	detail, found, err := engine.TaskDetail(b.t.Context(), b.peer, b.cfg, asOf, j.TaskID)
	must(b.t, err)
	want(b.t, found, true)
	_, err = decode.Decode("faro/api-read.v1#/$defs/task_detail", encode(b.t, detail))
	must(b.t, err)
	return detail
}

func (b *lab) waitForKind(j contract.Job, kind contract.WaitKind) {
	b.t.Helper()
	b.until(string(kind)+" wait in task detail", func() bool {
		for _, w := range b.detail(j).Waits {
			if w.Kind == kind {
				return true
			}
		}
		return false
	})
}

func (b *lab) started(j contract.Job, recovered, live bool, attempt int) contract.EventPayloadStageRunStarted {
	b.t.Helper()
	b.until("started event", func() bool { return b.countEvent(j, "stage_run.started") != 0 })
	want(b.t, b.countEvent(j, "stage_run.started"), 1)
	want(b.t, scalar[int](b.t, b.peer, "SELECT causation_attempt FROM events WHERE stage_run_id=? AND kind='stage_run.started'", j.StageRunID), attempt)
	raw := scalar[string](b.t, b.peer, "SELECT payload_json FROM events WHERE stage_run_id=? AND kind='stage_run.started'", j.StageRunID)
	s := parse[contract.EventPayloadStageRunStarted](b.t, []byte(raw))
	want(b.t, s.Recovered, recovered)
	want(b.t, s.Process != nil, live)
	if live {
		want(b.t, *s.Process, identity)
	}
	want(b.t, s.Unit, unitName(j))
	want(b.t, string(s.RunDir), "runs/"+hexID(j))
	if s.TempDir == nil || s.WorkspacePath == nil {
		b.t.Fatal("started omitted prepared paths")
	}
	want(b.t, *s.WorkspacePath, j.Paths.Workspace)
	owner := filepath.Join(string(*s.TempDir), ".faro-owner")
	want(b.t, strings.TrimSpace(string(read(b.t, owner))), string(j.StageRunID))
	info, err := os.Stat(owner)
	must(b.t, err)
	want(b.t, info.Mode().Perm(), os.FileMode(0600))
	if s.BrokerRef != nil {
		// The final reference can advance on release. At start it is the
		// reference of the newest committed observation at that event's seq.
		ref := scalar[string](b.t, b.peer, `SELECT json_extract(c.payload_json,'$.capacity.ref')
FROM events c JOIN events s ON s.stage_run_id=c.stage_run_id
WHERE c.stage_run_id=? AND c.kind='stage_run.capacity_observed' AND s.kind='stage_run.started' AND c.seq<s.seq
ORDER BY c.seq DESC LIMIT 1`, j.StageRunID)
		equalJSON(b.t, []byte(*s.BrokerRef), []byte(ref))
	}
	if j.Spec.Agent != nil {
		prompt := read(b.t, filepath.Join(string(j.Paths.RunDir), "prompt.md"))
		if s.PromptSHA256 == nil || s.AgentSkillsCommit == nil {
			b.t.Fatal("started omitted prompt provenance")
		}
		want(b.t, *s.PromptSHA256, hash(prompt))
		want(b.t, *s.AgentSkillsCommit, revision)
	}
	return s
}

func equalJSON(t *testing.T, got, expected []byte) {
	t.Helper()
	want(t, string(encode(t, parse[any](t, got))), string(encode(t, parse[any](t, expected))))
}

func (b *lab) terminal(j contract.Job, state, failure string) {
	b.t.Helper()
	b.until("terminal event", func() bool { return b.countEvent(j, "stage_run.ended") != 0 })
	want(b.t, b.countEvent(j, "stage_run.ended"), 1)
	want(b.t, b.state(j), state)
	want(b.t, scalar[string](b.t, b.peer, "SELECT coalesce(failure_class,'') FROM stage_runs WHERE id=?", j.StageRunID), failure)
	want(b.t, scalar[int](b.t, b.peer, "SELECT count(*) FROM outbox WHERE stage_run_id=? AND state IN ('pending','dispatched')", j.StageRunID), 0)
	want(b.t, b.units.live(unitName(j)), false)
}

func (b *lab) cancelled(j contract.Job, runState, failure string, runs int) {
	b.t.Helper()
	b.terminal(j, runState, failure)
	want(b.t, scalar[string](b.t, b.peer, "SELECT state FROM tasks WHERE id=?", j.TaskID), "cancelled")
	want(b.t, scalar[int](b.t, b.peer, "SELECT count(*) FROM stage_runs WHERE task_id=?", j.TaskID), runs)
	want(b.t, scalar[int](b.t, b.peer, "SELECT count(*) FROM gates WHERE task_id=?", j.TaskID), 0)
}

func (b *lab) manifest(j contract.Job, state string) {
	b.t.Helper()
	path := filepath.Join(string(j.Paths.RunDir), "manifest.json")
	var raw []byte
	b.until("terminal manifest", func() bool {
		raw, _ = os.ReadFile(path)
		return len(raw) > 0 && parse[object](b.t, raw)["stage_run"].(object)["state"] == state
	})
	_, err := decode.Decode("faro/run-manifest.v1", raw)
	must(b.t, err)
	m := parse[contract.RunManifest](b.t, raw)
	want(b.t, m.StageRun.ID, j.StageRunID)
	want(b.t, m.StageRun.TaskID, j.TaskID)
	want(b.t, m.FaroRevision, revision)
}

type workerState struct {
	*engine.Engine
	b *lab
}

func (s *workerState) Submit(ctx context.Context, ev contract.EventRecord) error {
	if ev.Kind == contract.EventKindStageRunStarted && s.b.holdStarted {
		s.b.startedSeen <- ev
		select {
		case <-s.b.resumeStarted:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if ev.Kind != contract.EventKindStageRunEnded {
		return s.Engine.Submit(ctx, ev)
	}
	if hook := s.b.beforeEnd; hook != nil {
		if err := hook(ctx, ev); err != nil {
			return err
		}
	}
	err := s.Engine.Submit(ctx, ev)
	if err == nil && s.b.afterEnd != nil {
		return s.b.afterEnd(ctx, ev)
	}
	return err
}

type plainLauncher struct{}

func (plainLauncher) Launch(_ context.Context, _ broker.Run, argv []string) (broker.Launch, error) {
	return broker.Launch{Argv: argv}, nil
}
