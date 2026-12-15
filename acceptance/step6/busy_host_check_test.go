package step6_test

// Task 28726: a check waiting for capacity holds ONE queued host request, ordered FIFO by the broker with every other
// waiter, never a fresh stage run per try-now poll. Driven through the writer on the shipped dev.repo with a fake
// broker that stands in for hostres's one queue on a host the test keeps busy or frees one lease at a time:
//   - AC-1: when no node fits a check now (none configured, none placeable, none large enough, or every fitting node
//     full), its start job carries no placement, so its host request waits in the broker without bound (job.v1:
//     absent placement; the adapter's request is TestLeaseRequestFollowsTheJobsPlacement's). The check stays one
//     stage run, starting with its capacity waiting, however many passes run; nothing is stopped, re-requested or
//     re-created, and its attempt stays 1.
//   - AC-2: the queued host request wins: a node that frees while the check waits on the host does not take it; the
//     check runs on the host once the broker grants its request (the simpler of the two the brief allows).
//   - AC-3: the task's read (GET /v1/tasks/{id}) shows that one check run as its only check attempt.
//   - AC-4: two checks queued between an earlier and a later agent request are granted in request order: neither
//     check is overtaken by the later request.
// No path records capacity_lost, not_placed or a gate.

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/brokertest"
	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/api"
	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
	"github.com/Shiftuia/faro/core/node"
	"github.com/Shiftuia/faro/engine"
)

// fifoHost is the fake broker standing in for hostres's one queue: while the host is busy every new request waits,
// in arrival order; each lease the host frees is granted to the oldest waiting request. A request is never declined.
// The embedded Fake refuses a run's request that changes on replay, so a run can hold only one request.
type fifoHost struct {
	*brokertest.Fake
	busy bool
	// arrived is every run's request in the order it reached the broker; queue the runs still waiting, oldest first.
	arrived, queue []contract.UUID
}

func (h *fifoHost) Request(ctx context.Context, req broker.Request) (broker.Observation, error) {
	_, seen := h.Requests[req.RunID]
	obs, err := h.Fake.Request(ctx, req)
	if err != nil || seen {
		return obs, err
	}
	h.arrived = append(h.arrived, req.RunID)
	if !h.busy {
		return obs, nil
	}
	view := h.Views[req.RunID]
	view.Status = "waiting"
	h.Views[req.RunID] = view
	h.queue = append(h.queue, req.RunID)
	return view, nil
}

// grantNext frees one lease on the host: the oldest waiting request is granted. It returns that request's run.
func (h *fifoHost) grantNext(t *testing.T) contract.UUID {
	t.Helper()
	if len(h.queue) == 0 {
		t.Fatal("no request waits on the host")
	}
	head := h.queue[0]
	h.queue = h.queue[1:]
	h.Transition(head, "held", "")
	return head
}

// free makes the host's capacity free: every waiting request is granted, oldest first.
func (h *fifoHost) free(t *testing.T) {
	t.Helper()
	for len(h.queue) > 0 {
		h.grantNext(t)
	}
	h.busy = false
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
	b   *fifoHost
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
	r := &hostRig{t: t, f: f, now: instant(epoch), b: &fifoHost{Fake: brokertest.NewFake("held")}}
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

// implemented runs task's write_tests and implement to success; its check run is then derived.
func (r *hostRig) implemented(task contract.UUID, commit string) {
	r.t.Helper()
	tests := r.start(task, "write_tests")
	r.end(task, tests, testsDone()(tests.run))
	impl := r.start(task, "implement")
	r.end(task, impl, implementV9("done", commit)(impl.run))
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

// queuedOnHost requires check p of task to be one starting run, unplaced, whose one request waits in the broker: no
// stop, no release, no other check run.
func (r *hostRig) queuedOnHost(task contract.UUID, p pendingRun) {
	r.t.Helper()
	want(r.t, r.placement(p.run), "")
	want(r.t, r.runOf(p.run), "starting/-/-")
	want(r.t, capacity(r.t, r.f, p.run), "waiting")
	want(r.t, r.checkRuns(task), 1)
	want(r.t, scalar[int](r.t, r.f.peer, "SELECT count(*) FROM outbox WHERE stage_run_id=? AND kind='stop_job'", p.run), 0)
	want(r.t, r.b.Releases[p.run], 0)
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

// checkAttempts reads task through GET /v1/tasks/{id} and returns the attempts of its check rows in stage_runs and in
// the timeline.
func (r *hostRig) checkAttempts(task contract.UUID) (stageRuns, timeline []int) {
	t := r.t
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/tasks/"+string(task), nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	api.NewReadHandler(r.f.peer, r.f.cfg).ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("GET task %s returned %d: %s", task, w.Code, w.Body)
	}
	_, err := decode.Decode("faro/api-read.v1#/$defs/task_detail", w.Body.Bytes())
	must(t, err)
	var body struct {
		StageRuns []struct {
			Stage   string `json:"stage"`
			Attempt int    `json:"attempt"`
		} `json:"stage_runs"`
		Timeline []struct {
			Stage   string `json:"stage"`
			Attempt int    `json:"attempt"`
		} `json:"timeline"`
	}
	must(t, json.Unmarshal(w.Body.Bytes(), &body))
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

// AC-1, AC-3: with no node that can take the check now, a busy host makes its one request wait in the broker: the
// start job carries no placement, the run stays starting with its capacity waiting however long the host stays busy,
// and once the host frees the check is granted and runs to its verdict on its one run, attempt 1.
func TestACheckNoNodeFitsWaitsInTheHostQueueOnOneRun(t *testing.T) {
	for _, tc := range []struct {
		name  string
		nodes []contract.NodeRow
		probe bool
		full  bool
	}{
		{name: "no node configured"},
		{name: "the only node never answered a probe", nodes: []contract.NodeRow{{ID: "mini", Ssh: "mini-lan", CPUTokens: 8, MemMiB: 18432}}},
		{name: "the only node is too small for the check", nodes: []contract.NodeRow{{ID: "mini", Ssh: "mini-lan", CPUTokens: 4, MemMiB: 18432}},
			probe: true},
		{name: "the only node is full", full: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var r *hostRig
			if tc.full {
				r, _, _, _ = fullNodeRig(t)
			} else {
				r = newHostRig(t, tc.nodes...)
			}
			if tc.probe {
				must(t, r.e.ProbeNodes(t.Context()))
			}
			task := r.submit("busy-host-check")
			commit := commitOf("impl-busy-host")
			r.implemented(task, commit)
			r.b.busy = true
			check := r.start(task, "check")
			r.queuedOnHost(task, check)

			for range 10 {
				r.tick()
			}
			r.queuedOnHost(task, check)
			want(t, len(r.b.queue), 1)
			r.oneCheckAttempt(task)

			r.b.free(t)
			must(t, r.e.ReconcileCapacity(t.Context()))
			want(t, capacity(t, r.f, check.run), "held")
			r.passed(task, check, commit)
			want(t, r.checkRuns(task), 1)
			r.oneCheckAttempt(task)
			r.noLossNoGate(task)
		})
	}
}

// AC-2: the queued host request wins. A node that frees while the check waits on the host does not take it: the
// check keeps its one run and its one request, and runs on the host once the broker grants it.
func TestANodeThatFreesLeavesACheckQueuedOnTheHostThere(t *testing.T) {
	r, holder, onNode, holderCommit := fullNodeRig(t)
	task := r.submit("queued-on-host")
	commit := commitOf("impl-queued")
	r.implemented(task, commit)
	r.b.busy = true
	check := r.start(task, "check")
	r.queuedOnHost(task, check)

	r.passed(holder, onNode, holderCommit)
	for range 5 {
		r.tick()
	}
	r.queuedOnHost(task, check)

	want(t, r.b.grantNext(t), check.run)
	must(t, r.e.ReconcileCapacity(t.Context()))
	want(t, capacity(t, r.f, check.run), "held")
	r.passed(task, check, commit)
	want(t, r.checkRuns(task), 1)
	r.oneCheckAttempt(task)
	r.noLossNoGate(task)
	r.noLossNoGate(holder)
}

// AC-4: an earlier agent request, two checks that find the node full and a later agent request all wait on a busy
// host; as the host frees one lease at a time they are granted in the order they asked, so neither check is overtaken
// by the later request, and each run asked once.
func TestChecksQueuedOnABusyHostKeepTheirFIFOPlaceAmongAgentRequests(t *testing.T) {
	r, _, _, _ := fullNodeRig(t)
	first, second := r.submit("fifo-check-1"), r.submit("fifo-check-2")
	firstCommit, secondCommit := commitOf("impl-fifo-1"), commitOf("impl-fifo-2")
	r.implemented(first, firstCommit)
	r.implemented(second, secondCommit)
	// The agent runs are on different repos, so neither waits for the other's repo lease.
	earlier, later := r.submitOn("fifo-agent-earlier", "second-brain"), r.submit("fifo-agent-later")
	r.b.busy = true

	agentBefore := r.claim(earlier, "write_tests")
	check1 := r.start(first, "check")
	check2 := r.start(second, "check")
	agentAfter := r.claim(later, "write_tests")
	order := []contract.UUID{agentBefore.run, check1.run, check2.run, agentAfter.run}
	for _, run := range order {
		want(t, capacity(t, r.f, run), "waiting")
	}
	want(t, r.placement(check1.run), "")
	want(t, r.placement(check2.run), "")

	for range 10 {
		r.tick()
	}
	r.queuedOnHost(first, check1)
	r.queuedOnHost(second, check2)
	if !slices.Equal(r.b.queue, order) {
		t.Fatalf("host queue %v, want the requests in the order they asked %v", r.b.queue, order)
	}
	queued := slices.Clone(r.b.arrived[len(r.b.arrived)-len(order):])
	if !slices.Equal(queued, order) {
		t.Fatalf("requests reached the broker as %v, want each run once in the order they asked %v", queued, order)
	}

	for i, run := range order {
		want(t, r.b.grantNext(t), run)
		must(t, r.e.ReconcileCapacity(t.Context()))
		want(t, capacity(t, r.f, run), "held")
		for _, still := range order[i+1:] {
			want(t, capacity(t, r.f, still), "waiting")
		}
	}
	if extra := r.b.arrived[len(r.b.arrived)-len(order):]; !slices.Equal(extra, order) {
		t.Fatalf("requests reached the broker after the grants: %v, want none beyond %v", extra, order)
	}
	r.passed(first, check1, firstCommit)
	r.passed(second, check2, secondCommit)
	for _, task := range []contract.UUID{first, second} {
		want(t, r.checkRuns(task), 1)
		r.oneCheckAttempt(task)
		r.noLossNoGate(task)
	}
}
