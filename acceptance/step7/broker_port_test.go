package step7_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/brokertest"
	"github.com/Shiftuia/faro/acceptance/internal/skillstest"
	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/engine"
	"github.com/Shiftuia/faro/store"
	wire "github.com/Shiftuia/hostres/contractv1"
)

// The adapter needs the writer's journal, and the writer needs the adapter's
// port. Resolve that cycle before any pass without opening a second writer.
type adapterPort struct{ broker.Broker }

func (f *fixture) wirePort(port broker.Broker) {
	f.engine = engine.NewWithBroker(f.db, f.cfg, skillstest.Pinned(skillstest.Commit40('a')), time.Now, nil, port)
}

func (b *lab) startPort() {
	port := &adapterPort{}
	b.wirePort(port)
	b.start()
	port.Broker = b.service
	b.next(events)
}

func (b *lab) reconcilePort() <-chan error {
	done := make(chan error, 1)
	go func() { done <- b.engine.ReconcileCapacity(b.ctx) }()
	return done
}

func (b *lab) finishPass(done <-chan error) {
	b.t.Helper()
	b.waitFor("capacity pass", func() bool {
		select {
		case err := <-done:
			if err != nil && !errors.Is(err, broker.ErrUnavailable) {
				b.t.Fatal(err)
			}
			return true
		default:
			return false
		}
	})
}

func (b *lab) submitThroughPort(cmd contract.CommandRecord) (*call, <-chan error) {
	b.t.Helper()
	b.finishPass(b.reconcilePort()) // Bind the durable submit intent.
	done := b.reconcilePort()
	post := b.next(submit)
	b.checkSubmit(post, cmd, old, secret)
	return post, done
}

// AC-3. Every implementation runs through the same admitted start, worker
// report, cancellation, quiescence, release and final settlement. Hostres
// uses the port for both acquisition and release.
func TestBrokerPortLifecycle(t *testing.T) {
	for _, mode := range []string{"hostres", "fake", "none"} {
		t.Run(mode, func(t *testing.T) {
			scenario(t, func(t *testing.T, b *lab) {
				switch mode {
				case "hostres":
					b.startPort()
				case "fake":
					b.wirePort(brokertest.NewFake("held"))
				case "none":
					b.wirePort(broker.NewNone())
				}
				cmd := b.prepare("shared-port-lifecycle")
				run := *cmd.StageRunID
				if mode == "hostres" {
					post, pass := b.submitThroughPort(cmd)
					post.json(t, http.StatusCreated, "lease", b.view(cmd, 50, old, "queued", 1))
					b.finishPass(pass)
					equal(t, b.projection(cmd), "waiting/1")
					pass = b.reconcilePort()
					get := b.nextWhere("port observation", func(c *call) bool {
						return c.req.URL.Path == leasePath(50) && c.req.URL.Query().Get("wait_s") == ""
					})
					get.json(t, http.StatusOK, "lease", b.view(cmd, 50, old, "granted", 2))
					b.finishPass(pass)
				} else {
					must(t, b.engine.ReconcileCapacity(t.Context()))
				}
				held, err := b.engine.BrokerRun(t.Context(), run)
				must(t, err)
				if held.Capacity == nil {
					t.Fatal("the capacity port did not record a reservation")
				}
				equal(t, held.Capacity.Status, contract.BrokerStatusHeld)
				equal(t, held.Capacity.Settled, false)

				job := cmd.Payload["job"].(object)
				hex := filepath.Base(runDir(cmd))
				start := example[contract.EventRecord](t, "event.stage-run-started")
				start.TaskID, start.StageRunID, start.CausationID = cmd.TaskID, cmd.StageRunID, &cmd.ID
				start.Ts = contract.Timestamp(time.Now().UTC().Format(time.RFC3339Nano))
				start.Payload["unit"], start.Payload["run_dir"] = "faro-R"+hex+".service", "runs/"+hex
				start.Payload["workspace_path"] = job["paths"].(object)["workspace"]
				start.Payload["session_id"] = job["spec"].(object)["agent"].(object)["session"].(object)["session_id"]
				start.Payload["broker_ref"] = json.RawMessage(held.Ref)
				must(t, b.engine.Submit(t.Context(), start))
				equal(t, b.state(cmd), "running/-")

				stop := b.cancelTask(cmd)
				equal(t, b.state(cmd), "stopping/-")
				if mode == "hostres" {
					pass := b.reconcilePort()
					get := b.nextWhere("port observation before quiescence", func(c *call) bool {
						path := c.req.URL.Path
						return (path == leasePath(50) || path == leasePath(50)+"/release") && c.req.URL.Query().Get("wait_s") == ""
					})
					equal(t, get.req.Method, http.MethodGet)
					equal(t, get.req.URL.Path, leasePath(50))
					get.json(t, http.StatusOK, "lease", b.view(cmd, 50, old, "granted", 2))
					b.finishPass(pass)
				} else {
					must(t, b.engine.ReconcileCapacity(t.Context()))
				}
				beforeQuiescence, err := b.engine.BrokerRun(t.Context(), run)
				must(t, err)
				equal(t, beforeQuiescence.Capacity.Status, contract.BrokerStatusHeld)
				equal(t, beforeQuiescence.Capacity.Settled, false)

				b.reportQuiesced(t, stop)
				if mode == "hostres" {
					pass := b.reconcilePort()
					b.confirmRelease(b.next(leasePath(50)+"/release"), 50, secret)
					get := b.nextWhere("port release observation", func(c *call) bool {
						return c.req.URL.Path == leasePath(50) && c.req.URL.Query().Get("wait_s") == ""
					})
					get.json(t, http.StatusOK, "lease", b.view(cmd, 50, old, "released", 3))
					b.finishPass(pass)
				} else {
					must(t, b.engine.ReconcileCapacity(t.Context()))
				}
				released, err := b.engine.BrokerRun(t.Context(), run)
				must(t, err)
				equal(t, released.Capacity.Status, contract.BrokerStatusEnded)
				equal(t, released.Capacity.Settled, true)
				end := example[contract.EventRecord](t, "event.stage-run-ended-succeeded")
				end.TaskID, end.StageRunID, end.CausationID = cmd.TaskID, cmd.StageRunID, &stop.ID
				end.Ts = contract.Timestamp(time.Now().UTC().Format(time.RFC3339Nano))
				end.Payload = object{"state": "stopped", "result": nil, "failure": nil, "running_s": 0,
					"invocations": []object{}, "transcript": nil}
				must(t, b.engine.Submit(t.Context(), end))
				must(t, b.engine.Schedule(t.Context()))
				equal(t, b.state(cmd), "stopped/-")
				equal(t, value[string](t, b.peer, "SELECT state FROM tasks WHERE id=?", *cmd.TaskID), "cancelled")
				equal(t, value[int](t, b.peer, "SELECT count(*) FROM stage_runs WHERE task_id=?", *cmd.TaskID), 1)
			})
		})
	}
}

func TestDefinitiveSubmitRefusalThroughPortIsSpawnError(t *testing.T) {
	scenario(t, func(t *testing.T, b *lab) {
		b.startPort()
		cmd := b.prepare("definitive-refusal")
		post, pass := b.submitThroughPort(cmd)
		code := wire.ErrorCodeInvalidRequest
		const status = http.StatusBadRequest
		if !slices.Contains(wire.HTTPStatuses(code), status) {
			t.Fatal("fixture status is no longer valid for the selected error code")
		}
		post.json(t, status, "error", object{"code": code, "message": "cannot submit this request"})
		b.finishPass(pass)
		equal(t, b.activeAlert(contract.AlertKindBrokerContract, cmd), 1)
		if state := b.state(cmd); state != "failed/spawn_error" {
			t.Errorf("definitive refusal left run %s, want failed/spawn_error", state)
		}
		equal(t, value[int](t, b.peer, `SELECT count(*) FROM outbox WHERE stage_run_id=? AND kind='stop_job'
			AND json_extract(payload_json,'$.cause')='capacity_lost'`, *cmd.StageRunID), 0)
	})
}

// K-16. AC-3: an unauthorized lookup says nothing about a lost submit reply.
func TestLostSubmitReplyWithUnauthorizedLookupKeepsReconciling(t *testing.T) {
	scenario(t, func(t *testing.T, b *lab) {
		b.ttl = 15
		b.useCgroups()
		b.startPort()
		cmd := b.prepare("lost-submit-unauthorized-lookup")
		post, pass := b.submitThroughPort(cmd)
		// The broker granted the reservation before losing the reply. Session
		// expiry leaves it charged while the broker verifies its slice is empty.
		draining := b.cgroupGrant(cmd, 2, grantedSlice)
		draining["state"], draining["end_reason"] = "draining", "session_expired"
		post.answer <- reply{err: io.ErrUnexpectedEOF}
		b.finishPass(pass)
		b.ended = true
		b.waitFor("session rotation", func() bool { return b.opens == 2 && b.sessions(t).Current.ID == fresh })

		pass = b.reconcilePort()
		get := b.next(lookup())
		b.checkLookup(get, cmd)
		code := wire.ErrorCodeUnauthorized
		if !slices.Contains(wire.HTTPStatuses(code), http.StatusUnauthorized) {
			t.Fatal("fixture must use a valid unauthorized response")
		}
		get.json(t, http.StatusUnauthorized, "error", object{"code": code, "message": "lookup unauthorized"})
		b.finishPass(pass)
		settled := func() int {
			return value[int](t, b.peer, "SELECT broker_settled FROM stage_runs WHERE id=?", *cmd.StageRunID)
		}
		if state, flag := b.state(cmd), settled(); state != "starting/-" || flag != 0 {
			t.Fatalf("401 lookup settled a still-charged reservation: run=%s broker_settled=%d", state, flag)
		}

		pass = b.reconcilePort()
		get = b.next(lookup())
		b.checkLookup(get, cmd)
		get.json(t, http.StatusOK, "lease", draining)
		b.finishPass(pass)
		equal(t, b.projection(cmd), "lost/2")
		equal(t, settled(), 0)

		poll := b.poll(50)
		equal(t, poll.req.Header.Get("Authorization"), "Bearer "+secret)
		poll.json(t, http.StatusOK, "lease", b.view(cmd, 50, old, "expired", 3))
		b.waitFor("the original reservation to settle", func() bool { return b.projection(cmd) == "lost/3" })
		equal(t, settled(), 1)
		equal(t, b.count(submit), 1)
	})
}

type pausedPortRequest struct {
	broker.Broker
	arrived chan broker.Request
	resume  chan struct{}
	calls   int
}

func (p *pausedPortRequest) Request(ctx context.Context, request broker.Request) (broker.Observation, error) {
	p.calls++
	if p.calls == 1 {
		p.arrived <- request
		select {
		case <-p.resume:
		case <-ctx.Done():
			return broker.Observation{}, ctx.Err()
		}
	}
	return p.Broker.Request(ctx, request)
}

// K-40, ADR 0018. An answered request and settled reservation do not prove
// that a stopping run's unit is quiet.
func TestStopEndRequiresQuiescenceWithSettledCapacity(t *testing.T) {
	scenario(t, func(t *testing.T, b *lab) {
		port := brokertest.NewFake(broker.Status(contract.BrokerStatusHeld))
		b.wirePort(port)
		cmd := b.prepare("end-before-quiescence")
		runID := *cmd.StageRunID
		must(t, b.engine.ReconcileCapacity(t.Context()))
		stop := b.cancelTask(cmd)
		// Capacity can settle independently while the unit is still live.
		port.Transition(runID, contract.BrokerStatusEnded, contract.BrokerReasonReleased)
		must(t, b.engine.ReconcileCapacity(t.Context()))
		view, err := b.engine.BrokerRun(t.Context(), runID)
		must(t, err)
		if view.Pending || view.Quiesced || view.Capacity == nil || !view.Capacity.Settled {
			t.Fatalf("want settled capacity without quiescence, got %+v, capacity %+v", view, view.Capacity)
		}
		end := stopEnd(t, stop)
		if err := b.engine.Submit(t.Context(), end); err == nil {
			t.Fatal("stop ended a run without recorded unit quiescence")
		}
		equal(t, b.state(cmd), "stopping/-")
		equal(t, value[int](t, b.peer, "SELECT count(*) FROM events WHERE stage_run_id=? AND kind='stage_run.ended'", runID), 0)
		equal(t, value[string](t, b.peer, "SELECT state FROM outbox WHERE id=?", stop.ID), "dispatched")

		b.reportQuiesced(t, stop)
		must(t, b.engine.Submit(t.Context(), end))
		equal(t, b.state(cmd), "stopped/-")
	})
}

// K-17, K-40. Even after unit quiescence, the run cannot end or leave the
// capacity workset until its unanswered request is resolved.
func TestRunEndingBeforeBrokerIntentClearsPendingRequest(t *testing.T) {
	scenario(t, func(t *testing.T, b *lab) {
		port := &pausedPortRequest{arrived: make(chan broker.Request, 1), resume: make(chan struct{})}
		b.wirePort(port)
		b.start()
		port.Broker = b.service
		b.next(events)
		cmd := b.admit(t, "end-before-broker-intent")
		runID := *cmd.StageRunID
		pending := func() int {
			return value[int](t, b.peer, "SELECT broker_pending FROM stage_runs WHERE id=?", runID)
		}
		noRef := func() int {
			return value[int](t, b.peer, "SELECT broker_ref IS NULL FROM stage_runs WHERE id=?", runID)
		}
		selected := func() bool {
			work, err := store.New(b.peer).BrokerWork(t.Context())
			must(t, err)
			return slices.Contains(work, string(runID))
		}
		equal(t, pending(), 0)
		pass := b.reconcilePort()
		b.pump()
		select {
		case request := <-port.arrived:
			equal(t, request.RunID, runID)
			equal(t, request.RequestID, cmd.ID)
		default:
			t.Fatal("capacity pass did not reach the broker request boundary")
		}
		equal(t, pending(), 1)
		equal(t, noRef(), 1)

		stop := b.cancelTask(cmd)
		// The dispatched start had not prepared a unit. Claiming a job is enough
		// for the capacity request to be in flight.
		b.reportQuiesced(t, stop)
		end := stopEnd(t, stop)
		if err := b.engine.Submit(t.Context(), end); err == nil {
			t.Fatal("stop ended a run whose capacity request is unanswered")
		}
		equal(t, b.state(cmd), "stopping/-")
		equal(t, value[int](t, b.peer, "SELECT count(*) FROM events WHERE stage_run_id=? AND kind='stage_run.ended'", runID), 0)
		equal(t, value[string](t, b.peer, "SELECT state FROM outbox WHERE id=?", stop.ID), "dispatched")
		equal(t, pending(), 1)
		equal(t, noRef(), 1)
		equal(t, selected(), true)

		close(port.resume)
		b.pump()
		select {
		case err := <-pass:
			if err != nil {
				t.Fatalf("capacity pass could not clear an unbound request: %v", err)
			}
		default:
			t.Fatal("capacity pass did not return after the request was resumed")
		}
		equal(t, pending(), 0)
		equal(t, noRef(), 1)
		equal(t, b.state(cmd), "stopping/-")

		must(t, b.engine.Submit(t.Context(), end))
		equal(t, b.state(cmd), "stopped/-")
		equal(t, pending(), 0)
		if selected() {
			t.Error("terminal run is still selected for capacity work")
		}
		if err := b.engine.ReconcileCapacity(t.Context()); err != nil {
			t.Errorf("next capacity pass could not complete: %v", err)
		}
		if port.calls != 1 {
			t.Errorf("capacity pass called Request %d times for the run, want 1", port.calls)
		}
		equal(t, noRef(), 1)
		b.pump()
		equal(t, b.count(submit), 0)
	})
}

func stopEnd(t *testing.T, stop contract.CommandRecord) contract.EventRecord {
	t.Helper()
	end := example[contract.EventRecord](t, "event.stage-run-ended-succeeded")
	end.TaskID, end.StageRunID, end.CausationID = stop.TaskID, stop.StageRunID, &stop.ID
	end.Ts = contract.Timestamp(time.Now().UTC().Format(time.RFC3339Nano))
	end.Payload = object{"state": "stopped", "result": nil, "failure": nil, "running_s": 0,
		"invocations": []object{}, "transcript": nil}
	return end
}

func TestSubmitRetriesMismatchedDefinitiveStatus(t *testing.T) {
	scenario(t, func(t *testing.T, b *lab) {
		b.start()
		b.next(events)
		cmd := b.prepare("mismatched-submit-refusal")
		done := b.handle(cmd)
		first := b.next(submit)
		b.checkSubmit(first, cmd, old, secret)
		const status = http.StatusForbidden
		code := wire.ErrorCodeInvalidRequest
		if slices.Contains(wire.HTTPStatuses(code), status) {
			t.Fatal("fixture status is now valid for the selected error code")
		}
		first.json(t, status, "error", object{"code": code, "message": "mismatched code and status"})
		b.unresolved(done)
		equal(t, b.activeAlert(contract.AlertKindBrokerContract, cmd), 0)
		b.noLifecycle(cmd)
		retry := b.next(submit)
		b.checkSubmit(retry, cmd, old, secret)
		equal(t, retry.body, first.body)
		retry.json(t, http.StatusCreated, "lease", b.view(cmd, 50, old, "granted", 1))
		b.finished(done, "granted")
	})
}

func TestHealthRequiresCompatibleContentMajor(t *testing.T) {
	scenario(t, func(t *testing.T, b *lab) {
		version := b.health["contract_version"].(object)
		// The transport always sends the correct wire header. Only the content
		// major differs, and the pinned health schema permits it on the wire.
		version["major"] = wire.ContractMajor + 1
		b.start()
		b.pump()
		if b.count("/v1/health") == 0 {
			t.Fatal("the adapter did not read broker health")
		}
		equal(t, b.opens, 0)
		equal(t, value[int](t, b.peer, "SELECT count(*) FROM broker_cursor"), 0)
		version["major"] = wire.ContractMajor
		version["minor"] = wire.ContractMinor + 1
		b.next(events)
		equal(t, b.opens, 1)
		equal(t, b.cursor(), "0")
	})
}
