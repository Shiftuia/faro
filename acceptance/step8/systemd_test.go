package step8_test

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
	"github.com/Shiftuia/faro/worker"
	"github.com/Shiftuia/faro/worker/delivertest"
)

var identity = contract.EventPayloadStageRunStartedProcess{
	Pid: 81234, PidStartTime: 99887766, BootID: "6f1c2a3b-4d5e-4f60-8a9b-0c1d2e3f4a5b",
}

const stdout = "fake CLI stdout\n"
const stderr = "fake CLI stderr\n"

var processUsage = contract.Usage{InputTokens: 41, OutputTokens: 17}
var reportedModel = contract.Key("fixture-model")

func hexID(j contract.Job) string    { return strings.ReplaceAll(string(j.StageRunID), "-", "") }
func unitName(j contract.Job) string { return "faro-R" + hexID(j) + ".service" }

type invocation struct {
	input  worker.Invocation
	began  time.Time
	answer chan worker.InvocationResult
}

type processFake struct {
	t     *testing.T
	calls []*invocation
	mu    sync.Mutex
}

func (p *processFake) Identity() (contract.EventPayloadStageRunStartedProcess, error) {
	return identity, nil
}

func (p *processFake) Run(ctx context.Context, input worker.Invocation) (worker.InvocationResult, error) {
	p.t.Helper()
	job := input.Job
	_, err := os.Stat(filepath.Join(string(job.Paths.RunDir), "exec.json"))
	if err != nil {
		p.t.Errorf("payload entered before exec evidence: %v", err)
	}
	// Only a repair turn carries what is left of the budget, and its own prompt.
	if job.Spec.Agent != nil && input.Wall == 0 {
		want(p.t, string(input.Stdin), string(read(p.t, filepath.Join(string(job.Paths.RunDir), "prompt.md"))))
	}
	call := &invocation{input: input, began: time.Now(), answer: make(chan worker.InvocationResult, 1)}
	p.mu.Lock()
	p.calls = append(p.calls, call)
	p.mu.Unlock()
	select {
	case result := <-call.answer:
		return result, nil
	case <-ctx.Done():
		return worker.InvocationResult{}, ctx.Err()
	}
}

func (p *processFake) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.calls)
}

// invocation is the newest CLI process of a run, once it has one.
func (b *lab) invocation(j contract.Job) *invocation {
	b.t.Helper()
	var match *invocation
	b.until("process entry for "+string(j.StageRunID), func() bool {
		b.process.mu.Lock()
		defer b.process.mu.Unlock()
		for _, call := range b.process.calls {
			if call.input.Job.StageRunID == j.StageRunID {
				match = call
			}
		}
		return match != nil
	})
	if match.input.Job.Spec.Agent != nil {
		want(b.t, match.input.Job.Spec.Agent.TokenFile, b.cfg.Routing.Accounts[0].TokenFile)
	}
	return match
}

func (b *lab) interrupt(j contract.Job) {
	b.t.Helper()
	b.invocation(j).answer <- worker.InvocationResult{ExitCode: 143, Stdout: []byte(stdout), Stderr: []byte(stderr)}
	b.pump()
}

// finish lets a run's turn end with a valid result; a deliver run instead
// reaches its Deliverer, never the agent process.
func (b *lab) finish(j contract.Job) {
	b.t.Helper()
	if j.Kind == contract.StageKindDeliver {
		var release chan struct{}
		b.until("delivery of "+string(j.StageRunID), func() bool {
			b.deliverer.mu.Lock()
			defer b.deliverer.mu.Unlock()
			release = b.deliverer.held[string(j.Paths.Workspace)]
			return release != nil
		})
		close(release)
		b.pump()
		return
	}
	event := example[contract.EventRecord](b.t, "event.stage-run-ended-succeeded")
	result := parse[contract.EventPayloadStageRunEnded](b.t, encode(b.t, event.Payload)).Result
	b.invocation(j).answer <- worker.InvocationResult{
		TerminalEvent: true, Stdout: []byte(stdout), Stderr: []byte(stderr),
		Result: result, Usage: processUsage, ModelReported: &reportedModel,
	}
	b.pump()
}

func (b *lab) failInvocation(j contract.Job, exitCode int) {
	b.t.Helper()
	failure := &contract.EventPayloadStageRunEndedFailure{
		Class: contract.FailureClassProtocolError, Signature: hash([]byte("fixture terminal failure")),
		ValidatorErrors: []contract.EventPayloadStageRunEndedFailureValidatorErrorsElem{},
	}
	b.invocation(j).answer <- worker.InvocationResult{
		ExitCode: exitCode, TerminalEvent: true, Stdout: []byte(stdout), Stderr: []byte(stderr),
		Failure: failure, Usage: processUsage, ModelReported: &reportedModel,
	}
	b.pump()
}

// deliverFake holds each delivery until the test finishes its run, then
// delivers through the in-memory Deliverer. A run's scratch is its workspace.
type deliverFake struct {
	memory *delivertest.Memory
	mu     sync.Mutex
	held   map[string]chan struct{}
	// refuse, when set, is the next delivery's rejection reason, declared or
	// not: nothing written.
	refuse contract.Key
}

// fakeRejections are the reasons deliverFake declares beyond the in-memory
// Deliverer's own: a server refusal, and one no Faro code has ever named.
var fakeRejections = []contract.Key{"push_refused", "branch_exists"}

func (d *deliverFake) refuseNext(why contract.Key) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.refuse = why
}

// CheckStage accepts every stage, as the in-memory Deliverer it wraps does.
func (d *deliverFake) CheckStage(params contract.StageDeliverParams, sources []contract.OutputContract) error {
	return d.memory.CheckStage(params, sources)
}

func (d *deliverFake) Rejections() []contract.Key {
	return append(d.memory.Rejections(), fakeRejections...)
}

func (d *deliverFake) Deliver(ctx context.Context, req worker.DeliverRequest) (worker.DeliverOutcome, error) {
	release := make(chan struct{})
	d.mu.Lock()
	d.held[req.Scratch] = release
	d.mu.Unlock()
	select {
	case <-release:
		d.mu.Lock()
		why := d.refuse
		d.refuse = ""
		d.mu.Unlock()
		if why != "" {
			return worker.DeliverOutcome{Rejected: &worker.Rejected{Reason: why,
				Detail: contract.DeliveryResultDetail{"said": "refused by the fake"}}}, nil
		}
		return d.memory.Deliver(ctx, req)
	case <-ctx.Done():
		return worker.DeliverOutcome{}, ctx.Err()
	}
}

type fakeUnit struct {
	spec        worker.UnitSpec
	state       string
	job         int
	stopping    int
	code        *int
	payloadCode *int
}

type unitFake struct {
	t           *testing.T
	payload     context.Context
	killPayload context.CancelFunc
	peer        *sql.DB
	server      *wireServer
	launcher    string // the broker executable a unit must start, when the broker wraps the payload
	execPayload func(context.Context, string) error
	units       map[string]*fakeUnit
	mu          sync.Mutex
	startMode   string
	badProbe    bool
	lateJob     bool
	beforeStop  func(context.Context, string) error
	counts      unitCallCounts
}

type unitCallCounts struct {
	starts, lists, lookups, cancels, maxLive int
}

func (s *unitFake) callCounts() unitCallCounts {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.counts
}

func (s *unitFake) setBadProbe(bad bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.badProbe = bad
}

func (s *unitFake) StartTransientUnit(ctx context.Context, spec worker.UnitSpec) error {
	if err := ctx.Err(); err != nil {
		s.t.Error("StartTransientUnit received a cancelled start")
		return err
	}
	job := s.checkUnit(spec)
	s.mu.Lock()
	defer s.mu.Unlock()
	if old := s.units[spec.Name]; old != nil && (old.job != 0 || old.state == "active") {
		s.t.Errorf("duplicate live unit %s", spec.Name)
		return errors.New("unit already live")
	}
	s.counts.starts++
	u := &fakeUnit{spec: spec, state: "absent", job: s.counts.starts}
	s.units[spec.Name] = u
	switch s.startMode {
	case "hold":
		// A request crossed D-Bus and the response timed out. The test
		// decides when the queued job activates.
		return context.DeadlineExceeded
	case "absent":
		u.job = 0
		return context.DeadlineExceeded
	default:
		s.enterLocked(u, job)
		if s.startMode == "attach" {
			return context.DeadlineExceeded
		}
		return nil
	}
}

func (s *unitFake) checkUnit(spec worker.UnitSpec) contract.Job {
	t := s.t
	t.Helper()
	argv := spec.Launch.Argv
	if len(argv) < 4 {
		t.Fatalf("unit argv is incomplete: %v", argv)
	}
	if s.launcher != "" && !slices.Equal(argv[:3], []string{s.launcher, "exec", "--"}) {
		t.Errorf("unit argv %q does not start the configured broker executable %s", argv, s.launcher)
	}
	tail := argv[len(argv)-4:]
	want(t, filepath.Base(tail[0]), "faro")
	want(t, tail[1], "worker")
	want(t, tail[2], "exec")
	dir := tail[3]
	raw := read(t, filepath.Join(dir, "job.json"))
	_, err := decode.Decode("faro/job.v1", raw)
	must(t, err)
	j := parse[contract.Job](t, raw)
	want(t, dir, string(j.Paths.RunDir))
	want(t, filepath.Base(dir), hexID(j))
	want(t, filepath.Base(string(j.Paths.Workspace)), hexID(j))
	want(t, spec.Name, unitName(j))
	info, err := os.Stat(dir)
	must(t, err)
	want(t, info.Mode().Perm(), os.FileMode(0700))
	where, err := os.Stat(string(j.Paths.Workspace))
	must(t, err)
	want(t, where.IsDir(), true)
	want(t, spec.StopGrace, time.Duration(j.Timeouts.StopGraceS)*time.Second)
	if spec.RuntimeMax < time.Duration(j.Timeouts.WallS)*time.Second {
		t.Error("unit runtime backstop is shorter than the job wall budget")
	}
	attempt := scalar[int](t, s.peer, "SELECT attempts FROM outbox WHERE stage_run_id=? AND kind='start_job'", j.StageRunID)
	if attempt < 1 {
		t.Error("unit start preceded the committed command claim")
	}
	want(t, scalar[string](t, s.peer, "SELECT broker_status FROM stage_runs WHERE id=?", j.StageRunID), "held")
	if s.server != nil {
		if len(argv) < 7 || filepath.Base(argv[0]) != "hostres" || argv[1] != "exec" || argv[len(argv)-5] != "--" {
			t.Fatalf("missing adapter launcher in %v", argv)
		}
		ref := parse[object](t, read(t, filepath.Join(dir, "lease.json")))
		want(t, ref["request_id"], any(scalar[string](t, s.peer, "SELECT id FROM outbox WHERE stage_run_id=? AND kind='start_job'", j.StageRunID)))
		want(t, string(spec.Launch.Env["HOSTRES_LEASE"]), ref["lease_id"].(string))
	}
	return j
}

func (s *unitFake) enterLocked(u *fakeUnit, j contract.Job) {
	u.job, u.state = 0, "active"
	live := 0
	for _, existing := range s.units {
		if existing.state == "active" {
			live++
		}
	}
	s.counts.maxLive = max(s.counts.maxLive, live)
	if s.server != nil {
		code := s.server.confirm(j)
		if code != 0 {
			u.state, u.code = "failed", &code
			return
		}
	}
	execPayload := s.execPayload
	go func() {
		err := execPayload(s.payload, string(j.Paths.RunDir))
		code := 0
		if err != nil {
			code = 1
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if u.payloadCode != nil {
			code = *u.payloadCode
		}
		if u.state != "absent" {
			u.state, u.code = "inactive", &code
		}
	}()
}

func (s *unitFake) ListJobs(context.Context) ([]worker.UnitJob, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.counts.lists++
	if s.badProbe {
		return nil, errors.New("systemd jobs unavailable")
	}
	var jobs []worker.UnitJob
	for name, u := range s.units {
		if u.job != 0 {
			jobs = append(jobs, worker.UnitJob{ID: u.job, Unit: name, Kind: "start"})
		}
	}
	return jobs, nil
}

func (s *unitFake) GetUnit(_ context.Context, name string) (worker.Unit, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.counts.lookups++
	if s.badProbe {
		return worker.Unit{}, errors.New("systemd units unavailable")
	}
	u := s.units[name]
	if u == nil {
		return worker.Unit{State: "absent"}, nil
	}
	view := worker.Unit{State: u.state, ExitCode: u.code}
	if u.state == "active" {
		proc := identity
		view.Process = &proc
	}
	return view, nil
}

func (s *unitFake) CancelJob(_ context.Context, job int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.counts.cancels++
	for _, u := range s.units {
		if u.job != job {
			continue
		}
		if s.lateJob {
			return errors.New("job already transitioning")
		}
		u.job = 0
		return nil
	}
	return errors.New("job not found")
}

func (s *unitFake) StopUnit(ctx context.Context, name string) error {
	s.mu.Lock()
	beforeStop := s.beforeStop
	if u := s.units[name]; u != nil {
		u.stopping++
	}
	s.mu.Unlock()
	if beforeStop != nil {
		return beforeStop(ctx, name)
	}
	return nil
}

func (s *unitFake) setBeforeStop(hook func(context.Context, string) error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.beforeStop = hook
}

func (s *unitFake) live(name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	u := s.units[name]
	return u != nil && (u.state == "active" || u.job != 0)
}

func (s *unitFake) settle(j contract.Job, state string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u := s.units[unitName(j)]
	u.state, u.job = state, 0
}

func (s *unitFake) stopped(j contract.Job) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	u := s.units[unitName(j)]
	return u != nil && u.stopping != 0
}

func (s *unitFake) activate(j contract.Job) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.enterLocked(s.units[unitName(j)], j)
}

func (s *unitFake) payloadExit(j contract.Job, code int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.units[unitName(j)].payloadCode = &code
}
