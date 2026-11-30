package step7_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/brokertest"
	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/engine"
	wire "github.com/Shiftuia/hostres/contractv1"
)

// The adapter needs the writer's journal, and the writer needs the adapter's
// port. Resolve that cycle before any pass without opening a second writer.
type adapterPort struct{ broker.Broker }

func (b *lab) wirePort(port broker.Broker) {
	b.engine = engine.NewWithBroker(b.db, b.cfg, contract.GitSHA(strings.Repeat("a", 40)), time.Now, nil, port)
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
// report, cancellation, release and final settlement. Hostres uses the port
// for both acquisition and release.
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
		equal(t, b.cursor(), "0/0")
	})
}
