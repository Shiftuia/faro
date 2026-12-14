package step6_test

// Task 24524: a check that finds the host busy waits for capacity; a declined try-now is "not placed", never
// capacity_lost. Driven through the writer on the shipped dev.repo with a fake broker that stands in for hostres on a
// host the test keeps busy or frees:
//   - AC-1: when no node can take a check (none configured, none placeable, or none whose totals fit its whole
//     need), its start job carries no placement, so its host request waits in the broker without bound (job.v1:
//     absent placement), and the check is granted when the host frees;
//   - AC-2/AC-3: when a node could take it but is full and the host declines the grant-now request (placement host),
//     the run ends stopped(not_placed), with no failure and no gate, and a fresh run of the check waits for placement
//     and is placed on whichever frees first: the node, or the host once its busy window has passed.
// Neither path records capacity_lost.

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/brokertest"
	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/node"
	"github.com/Shiftuia/faro/engine"
)

// busyHost is the fake broker standing in for hostres: every request is held at once, except a check's request for
// its whole need on the host while the host is busy. That one is declined at once when it asks to be granted now
// (its job's placement is host: hostres's timed_out, end_reason wait_timeout, waited 0) and waits otherwise.
type busyHost struct {
	*brokertest.Fake
	peer *sql.DB
	busy bool
}

func (h *busyHost) Request(ctx context.Context, req broker.Request) (broker.Observation, error) {
	_, seen := h.Requests[req.RunID]
	obs, err := h.Fake.Request(ctx, req)
	if err != nil || seen || !h.busy || req.Capacity.Key != "check" || req.Capacity.Host != nil {
		return obs, err
	}
	var placement string
	if err := h.peer.QueryRowContext(ctx, `SELECT COALESCE(json_extract(payload_json,'$.job.placement'),'')
		FROM outbox WHERE id=?`, req.RequestID).Scan(&placement); err != nil {
		return broker.Observation{}, err
	}
	view := h.Views[req.RunID]
	view.Status = "waiting"
	if placement == string(node.Host) {
		reason, waited := contract.BrokerReasonTimeout, 0
		view.Status, view.Reason, view.Settled, view.WaitedMs = "lost", &reason, true, &waited
	}
	h.Views[req.RunID] = view
	return view, nil
}

// free makes the host's capacity free: every waiting request is granted.
func (h *busyHost) free() {
	h.busy = false
	for run, view := range h.Views {
		if view.Status == "waiting" {
			h.Transition(run, "held", "")
		}
	}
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
	b   *busyHost
	now time.Time
}

func newHostRig(t *testing.T, nodes ...contract.NodeRow) *hostRig {
	t.Helper()
	cfg := foundConfig(t)
	cfg.Capacity["check"] = contract.CapacityRow{CPUTokens: 6, MemMiB: 7168}
	cfg.Nodes = nodes
	if len(nodes) > 0 {
		cfg.Capacity["remote-check"] = contract.CapacityRow{CPUTokens: 1, MemMiB: 512}
		cfg.Limits.NodeMinFreeDiskMiB = 20480
	}
	files := shipped.AllWorkTypes(t)
	f := setupWithDeclarations(t, cfg, files)
	shipped.SeedAllResultSchemas(t, f.db)
	seedFrozenSchemas(t, f, files)
	for _, code := range []string{"checked", "landed", "failed", "review_exhausted", "check_exhausted", "test_return_exhausted",
		"conflict_exhausted", "integrate_failed"} {
		write(t, f.db, `INSERT INTO ref_outcome_codes (value, origin, added_seq) VALUES (?, 'declaration', 1)
			ON CONFLICT DO NOTHING`, code)
	}
	r := &hostRig{t: t, f: f, now: instant(epoch), b: &busyHost{Fake: brokertest.NewFake("held"), peer: f.peer}}
	r.e = f.brokerEngine(func() time.Time { return r.now }, r.b)
	if len(nodes) > 0 {
		r.e.SetNodeProber(okProber{})
	}
	return r
}

// submit creates a dev.repo task through the write API.
func (r *hostRig) submit(key string) contract.UUID {
	r.t.Helper()
	spec := intake(r.t, key)
	spec["work_type"] = "dev.repo"
	return contract.UUID(request(r.t, r.f.handler(r.e), "/v1/tasks", token, spec, 201, "")["task_id"].(string))
}

// tick moves the clock a minute on and runs one scheduling and one capacity pass.
func (r *hostRig) tick() {
	r.t.Helper()
	r.now = r.now.Add(time.Minute)
	must(r.t, r.e.Schedule(r.t.Context()))
	must(r.t, r.e.ReconcileCapacity(r.t.Context()))
}

// start schedules, claims the pending start job of task's run at stage and runs a capacity pass; a run with a session
// reports its start.
func (r *hostRig) start(task contract.UUID, stage string) pendingRun {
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

// toCheck runs task's write_tests and implement to success and starts its first check run.
func (r *hostRig) toCheck(task contract.UUID, commit string) pendingRun {
	r.t.Helper()
	tests := r.start(task, "write_tests")
	r.end(task, tests, testsDone()(tests.run))
	impl := r.start(task, "implement")
	r.end(task, impl, implementV9("done", commit)(impl.run))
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

// noLossNoGate requires that none of task's runs failed or stopped for capacity_lost and that it opened no gate.
func (r *hostRig) noLossNoGate(task contract.UUID) {
	r.t.Helper()
	want(r.t, scalar[int](r.t, r.f.peer, `SELECT count(*) FROM stage_runs WHERE task_id=?
		AND (failure_class='capacity_lost' OR stop_cause='capacity_lost')`, task), 0)
	want(r.t, scalar[int](r.t, r.f.peer, "SELECT count(*) FROM gates WHERE task_id=?", task), 0)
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

// AC-1, AC-3: with no node that can take the check, a busy host makes its request wait in the broker, never decline:
// the start job carries no placement, the run stays starting with its capacity waiting however long the host stays
// busy, and once the host frees the check is granted and runs to its verdict on its one run.
func TestACheckNoNodeCanTakeWaitsForTheBusyHostUntilItFrees(t *testing.T) {
	for _, tc := range []struct {
		name  string
		nodes []contract.NodeRow
		probe bool
	}{
		{name: "no node configured"},
		{name: "the only node never answered a probe", nodes: []contract.NodeRow{{ID: "mini", Ssh: "mini-lan", CPUTokens: 8, MemMiB: 18432}}},
		{name: "the only node is too small for the check", nodes: []contract.NodeRow{{ID: "mini", Ssh: "mini-lan", CPUTokens: 4, MemMiB: 18432}},
			probe: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newHostRig(t, tc.nodes...)
			if tc.probe {
				must(t, r.e.ProbeNodes(t.Context()))
			}
			r.b.busy = true
			task := r.submit("busy-host-no-node")
			commit := commitOf("impl-no-node")
			check := r.toCheck(task, commit)
			want(t, r.placement(check.run), "")
			want(t, capacity(t, r.f, check.run), "waiting")

			for range 10 {
				r.tick()
			}
			want(t, r.runOf(check.run), "starting/-/-")
			want(t, capacity(t, r.f, check.run), "waiting")
			want(t, r.checkRuns(task), 1)
			want(t, scalar[int](t, r.f.peer, "SELECT count(*) FROM outbox WHERE stage_run_id=? AND kind='stop_job'", check.run), 0)

			r.b.free()
			must(t, r.e.ReconcileCapacity(t.Context()))
			want(t, capacity(t, r.f, check.run), "held")
			r.passed(task, check, commit)
			want(t, r.checkRuns(task), 1)
			r.noLossNoGate(task)
		})
	}
}

// AC-2, AC-3: one node, full with another task's check, and a busy host. The second check is placed on the host, which
// declines its grant-now request: the run ends stopped(not_placed) once its stop is quiet, with no failure class, no
// gate and no previous_failure on the fresh run, which waits while the node is full and the host busy, and is then
// placed on whichever frees first.
func TestADeclinedHostCheckIsPlacedOnWhicheverFreesFirst(t *testing.T) {
	for _, first := range []string{"the node", "the host"} {
		t.Run(first+" frees first", func(t *testing.T) {
			r := newHostRig(t, contract.NodeRow{ID: "mini", Ssh: "mini-lan", CPUTokens: 8, MemMiB: 18432})
			must(t, r.e.ProbeNodes(t.Context()))
			r.b.busy = true

			holder := r.submit("node-holder")
			holderCommit := commitOf("impl-holder")
			onNode := r.toCheck(holder, holderCommit)
			want(t, r.placement(onNode.run), "mini")
			want(t, capacity(t, r.f, onNode.run), "held")

			task := r.submit("declined-on-host")
			commit := commitOf("impl-declined")
			declined := r.toCheck(task, commit)
			want(t, r.placement(declined.run), string(node.Host))
			want(t, r.runOf(declined.run), "stopping/-/not_placed")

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
			fresh := scalar[contract.UUID](t, r.f.peer, "SELECT id FROM stage_runs WHERE task_id=? AND stage='check' AND id<>?",
				task, declined.run)
			want(t, scalar[sql.NullString](t, r.f.peer, `SELECT json_extract(payload_json,'$.inputs.previous_failure') FROM events
				WHERE kind='stage_run.created' AND stage_run_id=?`, fresh).Valid, false)

			// The node is full and the host just declined: the fresh run waits, holding nothing.
			must(t, r.e.Schedule(t.Context()))
			want(t, r.runOf(fresh), "waiting/-/-")
			want(t, scalar[int](t, r.f.peer, "SELECT count(*) FROM outbox WHERE stage_run_id=? AND kind='start_job'", fresh), 0)

			var where string
			if first == "the node" {
				r.passed(holder, onNode, holderCommit)
				where = "mini"
			} else {
				r.b.free()
				r.now = r.now.Add(2 * time.Minute)
				want(t, r.runOf(onNode.run), "starting/-/-")
				where = string(node.Host)
			}
			placed := r.start(task, "check")
			want(t, placed.run, fresh)
			want(t, r.placement(fresh), where)
			want(t, capacity(t, r.f, fresh), "held")
			r.passed(task, placed, commit)
			want(t, r.checkRuns(task), 2)
			r.noLossNoGate(task)
			r.noLossNoGate(holder)
		})
	}
}
