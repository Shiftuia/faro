package step6_test

// Task 124767, AC-1: a check waits in faro's own queue and starts on whichever executor (the host or a node) has room
// first, decided anew at every pass; while it waits it asks the broker for nothing, so no smaller request is ever
// queued behind it. Driven through the writer on the shipped dev.repo with a broker whose host has a free capacity the
// test sets:
//   - a waiting check is one run, waiting, with no start job and no broker request, however many passes run; its task
//     reads check_capacity, or broker_unavailable while the broker does not answer what is free;
//   - it starts on the node or on the host, whichever has room first, still attempt 1;
//   - a request made meanwhile is granted at once;
//   - a check whose room was taken between the sample and its request is declined, never queued: the run ends
//     stopped(not_placed), is no failure and no retry, and a fresh run waits, kept off the host for a minute.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/brokertest"
	"github.com/Shiftuia/faro/acceptance/internal/livewait"
	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/api"
	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
	"github.com/Shiftuia/faro/core/node"
	"github.com/Shiftuia/faro/engine"
)

// tokenHost is a broker over one host with Free capacity: a request that fits takes its share and is held, and its
// release gives the share back. A check's whole need that does not fit is declined, since it asks to be granted at once;
// any other request waits.
type tokenHost struct {
	*brokertest.Fake
	// mu guards Free, which Run's capacity pass samples while a test changes it.
	mu sync.Mutex
	// taken, when set, runs once before the next request is judged: a neighbour that takes room after the sample.
	taken func()
	rooms int
}

func newTokenHost() *tokenHost { return &tokenHost{Fake: brokertest.NewFake("held")} }

// setFree makes cpu tokens and mem MiB free on the host now.
func (h *tokenHost) setFree(cpu, mem int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.Free = contract.CapacityRow{CPUTokens: cpu, MemMiB: mem}
}

func (h *tokenHost) Room(ctx context.Context) (contract.CapacityRow, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.rooms++
	return h.Fake.Room(ctx)
}

// sampled is how many times the room was read.
func (h *tokenHost) sampled() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.rooms
}

// share is what req takes on the host: a check on a node takes its host share.
func share(req broker.Request) contract.CapacityRow {
	if host := req.Capacity.Host; host != nil {
		return contract.CapacityRow{CPUTokens: host.CPUTokens, MemMiB: host.MemMiB}
	}
	return contract.CapacityRow{CPUTokens: req.Capacity.CPUTokens, MemMiB: req.Capacity.MemMiB}
}

func (h *tokenHost) Request(ctx context.Context, req broker.Request) (broker.Observation, error) {
	_, seen := h.Requests[req.RunID]
	obs, err := h.Fake.Request(ctx, req)
	if err != nil || seen {
		return obs, err
	}
	if h.taken != nil {
		h.taken()
		h.taken = nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	need := share(req)
	switch view := h.Views[req.RunID]; {
	case need.CPUTokens <= h.Free.CPUTokens && need.MemMiB <= h.Free.MemMiB:
		h.Free.CPUTokens -= need.CPUTokens
		h.Free.MemMiB -= need.MemMiB
	case req.Capacity.Key == "check" && req.Capacity.Host == nil:
		timeout := broker.Reason("timeout")
		view.Status, view.Reason, view.Settled = "lost", &timeout, true
		h.Views[req.RunID] = view
	default:
		view.Status = "waiting"
		h.Views[req.RunID] = view
	}
	return h.Views[req.RunID], nil
}

func (h *tokenHost) Release(ctx context.Context, run contract.UUID, ref contract.BrokerRef) (broker.Observation, error) {
	held := h.Views[run].Status == "held"
	obs, err := h.Fake.Release(ctx, run, ref)
	if err == nil && held {
		h.mu.Lock()
		defer h.mu.Unlock()
		back := share(h.Requests[run])
		h.Free.CPUTokens += back.CPUTokens
		h.Free.MemMiB += back.MemMiB
	}
	return obs, err
}

// okProber answers every node's probe healthy.
type okProber struct{}

func (okProber) Probe(context.Context, contract.NodeRow) (node.Facts, error) {
	return node.Facts{RuntimeOK: true, Loadavg1M: "0", MemAvailableMiB: 9000, DiskFreeMiB: 99999}, nil
}

// hostRig is dev.repo tasks on one writer whose checks need 6 tokens, on a clock the test moves.
type hostRig struct {
	t   *testing.T
	f   *fixture
	e   *engine.Engine
	b   *tokenHost
	now time.Time
}

func newHostRig(t *testing.T, nodes ...contract.NodeRow) *hostRig {
	t.Helper()
	cfg := foundConfig(t)
	cfg.Capacity["check"] = contract.CapacityRow{CPUTokens: 6, MemMiB: 7168}
	cfg.Nodes = nodes
	// A second account lets two agent runs be admitted at once, so only the host's capacity orders them.
	second := cfg.Routing.Accounts[0]
	second.ID, second.TokenFile = "second-account", second.TokenFile+".second"
	cfg.Routing.Accounts = append(slices.Clone(cfg.Routing.Accounts), second)
	if len(nodes) > 0 {
		cfg.Capacity["remote-check"] = contract.CapacityRow{CPUTokens: 1, MemMiB: 512}
		cfg.Limits.NodeMinFreeDiskMiB = 20480
	}
	files := shipped.AllWorkTypes(t)
	f := setupWithDeclarations(t, cfg, files)
	shipped.SeedAllResultSchemas(t, f.db)
	seedFrozenSchemas(t, f, files)
	for _, code := range []string{"checked", "landed", "failed", "review_exhausted", "check_exhausted", "test_return_exhausted",
		"conflict_exhausted", "integrate_failed", "unchecked_exhausted"} {
		write(t, f.db, `INSERT INTO ref_outcome_codes (value, origin, added_seq) VALUES (?, 'declaration', 1)
			ON CONFLICT DO NOTHING`, code)
	}
	r := &hostRig{t: t, f: f, now: instant(epoch), b: newTokenHost()}
	r.e = f.brokerEngine(func() time.Time { return r.now }, r.b)
	if len(nodes) > 0 {
		r.e.SetNodeProber(okProber{})
	}
	return r
}

// submit creates a dev.repo task on the hostres repo through the write API.
func (r *hostRig) submit(key string) contract.UUID {
	r.t.Helper()
	return r.submitOn(key, "hostres")
}

// submitOn creates a dev.repo task on repo through the write API.
func (r *hostRig) submitOn(key, repo string) contract.UUID {
	r.t.Helper()
	spec := intake(r.t, key)
	spec["work_type"] = "dev.repo"
	spec["repos"] = []object{{"repo_id": repo, "kind": "primary"}}
	return contract.UUID(request(r.t, r.f.handler(r.e), "/v1/tasks", token, spec, 201, "")["task_id"].(string))
}

// tick moves the clock a minute on and runs one scheduling and one capacity pass.
func (r *hostRig) tick() {
	r.t.Helper()
	r.now = r.now.Add(time.Minute)
	must(r.t, r.e.Schedule(r.t.Context()))
	must(r.t, r.e.ReconcileCapacity(r.t.Context()))
}

// claim schedules, claims the pending start job of task's run at stage and runs a capacity pass, so the run's request
// reaches the broker; it reports nothing from the run.
func (r *hostRig) claim(task contract.UUID, stage string) pendingRun {
	t := r.t
	t.Helper()
	r.now = r.now.Add(time.Minute)
	must(t, r.e.Schedule(t.Context()))
	p := pendingRun{start: r.now, end: r.now.Add(time.Minute)}
	must(t, r.f.peer.QueryRowContext(t.Context(), `SELECT r.id, o.id, json_extract(o.payload_json,'$.job.spec.agent.session.session_id')
		FROM stage_runs r JOIN outbox o ON o.stage_run_id=r.id
		WHERE r.task_id=? AND r.stage=? AND o.kind='start_job' AND o.state='pending'`, task, stage).Scan(&p.run, &p.cmd, &p.session))
	_, err := r.e.ClaimCommandAttempt(t.Context(), string(p.cmd), 0, string(stamp(p.start)))
	must(t, err)
	must(t, r.e.ReconcileCapacity(t.Context()))
	return p
}

// start claims task's run at stage; a run with a session reports its start.
func (r *hostRig) start(task contract.UUID, stage string) pendingRun {
	t := r.t
	t.Helper()
	p := r.claim(task, stage)
	if p.session.Valid {
		started := startedReport(t, r.f, task, p.run, p.cmd)
		started.Ts, started.Payload["session_id"] = stamp(p.start), p.session.String
		started.Payload["temp_dir"] = "/var/tmp/faro/t" + hexOf(p.run)
		must(t, r.e.Submit(t.Context(), started))
	}
	return p
}

// end reports p of task ended succeeded with result, a minute on when the clock has already passed p's end.
func (r *hostRig) end(task contract.UUID, p pendingRun, result object) {
	r.t.Helper()
	if !p.end.After(r.now) {
		p.end = r.now.Add(time.Minute)
	}
	r.now = p.end
	d := &devFlow{t: r.t, f: r.f, e: r.e, task: task}
	must(r.t, r.e.Submit(r.t.Context(), d.ended(p, result)))
}

// implemented runs task's write_tests and implement to success and has their capacity given back; its check run is then
// derived.
func (r *hostRig) implemented(task contract.UUID, commit string) {
	r.t.Helper()
	tests := r.start(task, "write_tests")
	r.end(task, tests, testsDone()(tests.run))
	impl := r.start(task, "implement")
	r.end(task, impl, implementV9("done", commit)(impl.run))
	must(r.t, r.e.ReconcileCapacity(r.t.Context()))
}

// toCheck runs task's write_tests and implement to success and starts its first check run.
func (r *hostRig) toCheck(task contract.UUID, commit string) pendingRun {
	r.t.Helper()
	r.implemented(task, commit)
	return r.start(task, "check")
}

// placement is the placement the start job of run carries, "" when it carries none.
func (r *hostRig) placement(run contract.UUID) string {
	r.t.Helper()
	return scalar[string](r.t, r.f.peer, `SELECT COALESCE(json_extract(payload_json,'$.job.placement'),'')
		FROM outbox WHERE stage_run_id=? AND kind='start_job'`, run)
}

// runOf is run's state, failure class and stop cause.
func (r *hostRig) runOf(run contract.UUID) string {
	r.t.Helper()
	return scalar[string](r.t, r.f.peer, `SELECT state||'/'||COALESCE(failure_class,'-')||'/'||COALESCE(stop_cause,'-')
		FROM stage_runs WHERE id=?`, run)
}

// checkRuns is the number of check runs task has.
func (r *hostRig) checkRuns(task contract.UUID) int {
	r.t.Helper()
	return scalar[int](r.t, r.f.peer, "SELECT count(*) FROM stage_runs WHERE task_id=? AND stage='check'", task)
}

// noLossNoGate requires that none of task's runs failed or stopped for capacity_lost or not_placed and that it opened
// no gate.
func (r *hostRig) noLossNoGate(task contract.UUID) {
	r.t.Helper()
	want(r.t, scalar[int](r.t, r.f.peer, `SELECT count(*) FROM stage_runs WHERE task_id=?
		AND (failure_class='capacity_lost' OR stop_cause IN ('capacity_lost','not_placed'))`, task), 0)
	want(r.t, scalar[int](r.t, r.f.peer, "SELECT count(*) FROM gates WHERE task_id=?", task), 0)
}

// newest is task's newest run at stage.
func (r *hostRig) newest(task contract.UUID, stage string) contract.UUID {
	r.t.Helper()
	return scalar[contract.UUID](r.t, r.f.peer, `SELECT id FROM stage_runs WHERE task_id=? AND stage=?
		ORDER BY attempt DESC LIMIT 1`, task, stage)
}

// waitsInFaro requires task's newest run at stage to wait in faro for an executor, holding and asking for nothing: no
// start job, no broker request, and the one wait kind, held by holders, in the task's read. It returns the run.
func (r *hostRig) waitsInFaro(task contract.UUID, stage, kind string, holders ...contract.UUID) contract.UUID {
	r.t.Helper()
	run := r.newest(task, stage)
	want(r.t, r.runOf(run), "waiting/-/-")
	want(r.t, capacity(r.t, r.f, run), "-")
	want(r.t, scalar[int](r.t, r.f.peer, "SELECT count(*) FROM outbox WHERE stage_run_id=?", run), 0)
	if req, asked := r.b.Requests[run]; asked {
		r.t.Fatalf("the waiting check asked the broker for %+v, want no request", req)
	}
	waits := r.detail(task).Waits
	if len(waits) != 1 || string(waits[0].Kind) != kind || !slices.Equal(waits[0].Holders, holders) {
		r.t.Fatalf("the task waits for %+v, want %s held by %v", waits, kind, holders)
	}
	return run
}

// startsOn requires the check waiting as run to start on where at the next pass, asked for at once when that is the
// host, and to pass on commit as its task's one check attempt.
func (r *hostRig) startsOn(task, run contract.UUID, where, commit string) {
	r.t.Helper()
	p := r.start(task, "check")
	want(r.t, p.run, run)
	want(r.t, r.placement(run), where)
	want(r.t, r.grantWait(run), map[string]string{string(node.Host): "0"}[where])
	want(r.t, capacity(r.t, r.f, run), "held")
	r.passed(task, p, commit)
	want(r.t, r.checkRuns(task), 1)
	r.oneCheckAttempt(task)
	r.noLossNoGate(task)
}

// grantWait is the bound the start job of run puts on its wait in the broker, "" for none.
func (r *hostRig) grantWait(run contract.UUID) string {
	r.t.Helper()
	return scalar[string](r.t, r.f.peer, `SELECT COALESCE(json_extract(payload_json,'$.job.timeouts.grant_wait_s'),'')
		FROM outbox WHERE stage_run_id=? AND kind='start_job'`, run)
}

// passed ends task's check p passed on commit and requires the task to have moved on to its review.
func (r *hostRig) passed(task contract.UUID, p pendingRun, commit string) {
	r.t.Helper()
	r.end(task, p, checkDone(r.t, "passed", commit)(p.run))
	want(r.t, r.runOf(p.run), "succeeded/-/-")
	r.now = r.now.Add(time.Minute)
	must(r.t, r.e.Schedule(r.t.Context()))
	want(r.t, scalar[int](r.t, r.f.peer, "SELECT count(*) FROM stage_runs WHERE task_id=? AND stage='review'", task), 1)
}

// taskRead is what these tests read of GET /v1/tasks/{id}.
type taskRead struct {
	StageRuns []struct {
		Stage   string `json:"stage"`
		Attempt int    `json:"attempt"`
	} `json:"stage_runs"`
	Timeline []struct {
		Stage   string `json:"stage"`
		Attempt int    `json:"attempt"`
	} `json:"timeline"`
	Waits []contract.Wait `json:"waits"`
}

// detail reads task through GET /v1/tasks/{id}, over the executors the running daemon knows.
func (r *hostRig) detail(task contract.UUID) taskRead {
	t := r.t
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/tasks/"+string(task), nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	api.NewReadHandlerWith(r.f.peer, r.f.cfg, api.ReadDeps{Now: func() time.Time { return r.now }, Nodes: r.e.NodeBook}).
		ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("GET task %s returned %d: %s", task, w.Code, w.Body)
	}
	_, err := decode.Decode("faro/api-read.v1#/$defs/task_detail", w.Body.Bytes())
	must(t, err)
	var body taskRead
	must(t, json.Unmarshal(w.Body.Bytes(), &body))
	return body
}

// checkAttempts returns the attempts of task's check rows in its read's stage_runs and timeline.
func (r *hostRig) checkAttempts(task contract.UUID) (stageRuns, timeline []int) {
	r.t.Helper()
	body := r.detail(task)
	for _, s := range body.StageRuns {
		if s.Stage == "check" {
			stageRuns = append(stageRuns, s.Attempt)
		}
	}
	for _, s := range body.Timeline {
		if s.Stage == "check" {
			timeline = append(timeline, s.Attempt)
		}
	}
	return stageRuns, timeline
}

// oneCheckAttempt requires task's read to show exactly one check attempt, attempt 1.
func (r *hostRig) oneCheckAttempt(task contract.UUID) {
	r.t.Helper()
	runs, timeline := r.checkAttempts(task)
	if !slices.Equal(runs, []int{1}) || !slices.Equal(timeline, []int{1}) {
		r.t.Fatalf("task read shows check attempts %v in stage_runs and %v in the timeline, want [1] in both", runs, timeline)
	}
}

// fullNodeRig is a rig with one 8-token node held by another task's 6-token check, placed there while the host was
// free; it returns the holder task, its check and its commit.
func fullNodeRig(t *testing.T) (*hostRig, contract.UUID, pendingRun, string) {
	t.Helper()
	r := newHostRig(t, contract.NodeRow{ID: "mini", Ssh: "mini-lan", CPUTokens: 8, MemMiB: 18432})
	must(t, r.e.ProbeNodes(t.Context()))
	holder := r.submit("node-holder")
	commit := commitOf("impl-holder")
	onNode := r.toCheck(holder, commit)
	want(t, r.placement(onNode.run), "mini")
	want(t, capacity(t, r.f, onNode.run), "held")
	return r, holder, onNode, commit
}

// A check no executor has room for waits in faro on its one run, and its host request is made only once the host has room
// for the whole of it: with no node, or none that can take it, that is the host.
func TestACheckNoExecutorHasRoomForWaitsInFaro(t *testing.T) {
	for _, tc := range []struct {
		name  string
		nodes []contract.NodeRow
		probe bool
		full  bool
	}{
		{name: "no node configured"},
		{name: "the only node never answered a probe", nodes: []contract.NodeRow{contractNode()}},
		{name: "the only node is too small for the check", nodes: []contract.NodeRow{{ID: "mini", Ssh: "mini-lan", CPUTokens: 4, MemMiB: 18432}},
			probe: true},
		{name: "the only node is full", full: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var r *hostRig
			var holders []contract.UUID
			if tc.full {
				rig, _, onNode, _ := fullNodeRig(t)
				r, holders = rig, []contract.UUID{onNode.run}
			} else {
				r = newHostRig(t, tc.nodes...)
			}
			if tc.probe {
				must(t, r.e.ProbeNodes(t.Context()))
			}
			task := r.submit("busy-host-check")
			commit := commitOf("impl-busy-host")
			r.implemented(task, commit)
			// One token or one MiB short is no room.
			r.b.setFree(5, 1<<20)
			for range 5 {
				r.tick()
				r.waitsInFaro(task, "check", "check_capacity", holders...)
			}
			r.b.setFree(64, 7167)
			r.tick()
			run := r.waitsInFaro(task, "check", "check_capacity", holders...)

			r.b.setFree(6, 7168)
			r.startsOn(task, run, "host", commit)
		})
	}
}

// Host and node are equal candidates while a check waits: the first to have room takes it, wherever it looked first.
func TestAWaitingCheckStartsOnWhicheverExecutorFreesFirst(t *testing.T) {
	for _, first := range []string{"mini", "host"} {
		t.Run(first, func(t *testing.T) {
			r, holder, onNode, holderCommit := fullNodeRig(t)
			task := r.submit("first-to-free")
			commit := commitOf("impl-first-to-free")
			r.implemented(task, commit)
			r.b.setFree(1, 1<<20)
			r.tick()
			run := r.waitsInFaro(task, "check", "check_capacity", onNode.run)

			if first == "mini" {
				r.end(holder, onNode, checkDone(t, "passed", holderCommit)(onNode.run))
			} else {
				r.b.setFree(8, 1<<20)
			}
			r.startsOn(task, run, first, commit)
			r.noLossNoGate(holder)
		})
	}
}

// A check with room on the host starts there at once although the node, first in preference, is full: it never waits for
// the node, and asks the broker for its whole need.
func TestACheckStartsOnTheHostAtOnceWhenOnlyTheHostHasRoom(t *testing.T) {
	r, _, _, _ := fullNodeRig(t)
	task := r.submit("host-has-room")
	commit := commitOf("impl-host-has-room")
	r.implemented(task, commit)
	r.b.setFree(6, 7168)
	r.startsOn(task, r.newest(task, "check"), "host", commit)
}

// While a check waits for its six tokens, an agent run that asks later for one is granted at once: nothing of the check
// is queued ahead of it.
func TestAnAgentIsGrantedWhileALargerCheckWaits(t *testing.T) {
	r, _, onNode, _ := fullNodeRig(t)
	task := r.submit("large-check")
	r.implemented(task, commitOf("impl-large-check"))
	later := r.submitOn("later-agent", "second-brain")
	r.b.setFree(5, 1<<20)
	r.tick()
	r.waitsInFaro(task, "check", "check_capacity", onNode.run)

	agent := r.start(later, "write_tests")
	want(t, capacity(t, r.f, agent.run), "held")
	r.waitsInFaro(task, "check", "check_capacity", onNode.run)
}

// While the broker does not answer what is free, a check starts on no host, whatever the last answer was; a node with
// room still takes it, and so does the host once it answers.
func TestACheckTakesNoHostWhoseRoomIsUnknown(t *testing.T) {
	for _, first := range []string{"mini", "host"} {
		t.Run(first, func(t *testing.T) {
			r, holder, onNode, holderCommit := fullNodeRig(t)
			task := r.submit("unknown-room")
			commit := commitOf("impl-unknown-room")
			r.implemented(task, commit)
			r.b.RoomErr = broker.ErrUnavailable
			r.tick()
			run := r.waitsInFaro(task, "check", "broker_unavailable")

			if first == "mini" {
				r.end(holder, onNode, checkDone(t, "passed", holderCommit)(onNode.run))
			} else {
				r.b.RoomErr = nil
			}
			r.startsOn(task, run, first, commit)
		})
	}
}

// The host filled up between the sample and the check's request: the broker declines the request instead of queueing it.
// The run ends stopped(not_placed), no failure and no gate, and one fresh run without a previous_failure waits. The host
// is not tried again for a minute, however free it says it is; a node that frees is.
func TestADeclinedCheckWaitsAgainAndLeavesTheHostAloneForAMinute(t *testing.T) {
	for _, where := range []string{"mini", "host"} {
		t.Run(where, func(t *testing.T) {
			r, holder, onNode, holderCommit := fullNodeRig(t)
			task := r.submit("declined-on-host")
			commit := commitOf("impl-declined")
			r.implemented(task, commit)
			r.b.setFree(6, 1<<20)
			r.b.taken = func() { r.b.setFree(0, 0) }
			declined := r.start(task, "check")
			want(t, r.placement(declined.run), "host")
			want(t, r.runOf(declined.run), "stopping/-/not_placed")

			r.b.setFree(64, 1<<20)
			stop := claimStop(t, r.f, r.e, declined.run, stamp(r.now))
			reportQuiesced(t, r.f, r.e, task, declined.run, stop, stamp(r.now))
			must(t, r.e.ReconcileCapacity(t.Context()))
			end := endedReport(t, task, declined.run, stop, "", "done")
			end.Ts = stamp(r.now)
			end.Payload = object{"state": "stopped", "result": nil, "failure": nil, "running_s": 0,
				"invocations": []object{}, "transcript": nil}
			must(t, r.e.Submit(t.Context(), end))
			want(t, r.runOf(declined.run), "stopped/-/not_placed")
			want(t, r.checkRuns(task), 2)
			fresh := r.newest(task, "check")
			want(t, scalar[int](t, r.f.peer, `SELECT json_extract(payload_json,'$.inputs.previous_failure') IS NULL FROM events
				WHERE kind='stage_run.created' AND stage_run_id=?`, fresh), 1)
			want(t, scalar[int](t, r.f.peer, "SELECT count(*) FROM gates WHERE task_id=?", task), 0)

			r.now = r.now.Add(59 * time.Second)
			must(t, r.e.Schedule(t.Context()))
			must(t, r.e.ReconcileCapacity(t.Context()))
			want(t, r.waitsInFaro(task, "check", "check_capacity", onNode.run), fresh)

			if where == "mini" {
				r.end(holder, onNode, checkDone(t, "passed", holderCommit)(onNode.run))
			}
			placed := r.start(task, "check")
			want(t, placed.run, fresh)
			want(t, r.placement(fresh), where)
			want(t, capacity(t, r.f, fresh), "held")
			r.passed(task, placed, commit)
			want(t, r.checkRuns(task), 2)
		})
	}
}

// The running daemon starts a waiting check when nothing but the host's room changed: no commit, no deadline.
func TestTheDaemonStartsAWaitingCheckOnceTheHostHasRoom(t *testing.T) {
	r := newHostRig(t)
	task := r.submit("woken-by-room")
	r.implemented(task, commitOf("impl-woken"))
	r.b.setFree(5, 1<<20)
	r.tick()
	run := r.waitsInFaro(task, "check", "check_capacity")

	ctx, stop := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- r.e.Run(ctx) }()
	t.Cleanup(func() {
		stop()
		if err := livewait.Recv(t, done, "the engine to stop", nil); !errors.Is(err, context.Canceled) {
			t.Errorf("the engine stopped with %v, want its context's end", err)
		}
	})
	before := r.b.sampled()
	livewait.Until(t, "two samples of a full host", func() bool { return r.b.sampled() >= before+2 })
	want(t, r.runOf(run), "waiting/-/-")
	r.b.setFree(6, 7168)
	livewait.Until(t, "the check to be admitted", func() bool { return r.runOf(run) == "starting/-/-" })
	want(t, r.placement(run), "host")
}
