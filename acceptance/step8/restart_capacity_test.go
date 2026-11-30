package step8_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/contract"
)

// AC-3, G-2b, INV-17. The replacement reads a prepared run before the
// capacity pass marks its request pending. Submit that read's null-reference
// start on either side of the broker answer while the restart stop is held.
func TestRestartLateGrantWaitsForDurableQuiescence(t *testing.T) {
	for _, order := range []string{"report-first", "grant-first"} {
		t.Run(order, func(t *testing.T) {
			scenario(t, "fake", func(b *lab) {
				t := b.t
				j := b.start(b.intake("restart-late-grant"), "execute")
				_ = read(t, b.file(j, "job.json"))
				want(t, b.capacity(j).Pending, false)
				want(t, b.capacity(j).Capacity == nil, true)
				want(t, b.fake.RequestCalls, 0)
				b.shutdown()

				stopping, stopped := make(chan struct{}, 1), make(chan struct{})
				b.units.setBeforeStop(func(ctx context.Context, name string) error {
					if name != unitName(j) {
						return nil
					}
					select {
					case stopping <- struct{}{}:
					default:
					}
					select {
					case <-stopped:
						return nil
					case <-ctx.Done():
						return ctx.Err()
					}
				})
				grant := &heldGrant{Broker: b.fake, requested: make(chan broker.Request, 1), answer: make(chan struct{}), b: b, job: j}
				b.local = grant
				b.boot()
				cmd := b.dispatchOne(contract.CommandKindStartJob, j.StageRunID)
				b.until("startup stop held before quiescence", func() bool { return len(stopping) != 0 })
				want(t, b.attempts(j, "start_job"), 2)
				want(t, b.capacity(j).Pending, false)
				stale := b.nullRefStart(j, cmd)

				pass := make(chan error, 1)
				go func() { pass <- b.e.ReconcileCapacity(b.run) }()
				b.pump()
				select {
				case req := <-grant.requested:
					want(t, req.RunID, j.StageRunID)
					want(t, string(req.RequestID), string(cmd.ID))
				default:
					t.Fatal("the broker did not receive the late request")
				}
				want(t, b.capacity(j).Pending, true)
				want(t, b.capacity(j).Capacity == nil, true)
				answer := func() {
					close(grant.answer)
					must(t, <-pass)
				}
				if order == "grant-first" {
					answer()
				}
				reported := make(chan struct{})
				go func() {
					// The writer may refuse now or defer the report until the answer.
					_ = b.e.Submit(b.run, stale)
					close(reported)
				}()
				b.pump()
				if order == "report-first" {
					if !scalar[bool](t, b.peer, "SELECT started_at IS NULL FROM stage_runs WHERE id=?", j.StageRunID) {
						t.Error("null-reference started was applied while the broker request was unanswered")
					}
					answer()
				}
				if n := b.fake.Releases[j.StageRunID]; n != 0 {
					t.Errorf("broker received %d releases while the restart stop was still held", n)
				}
				view := b.capacity(j)
				if view.Capacity == nil || view.Capacity.Status != contract.BrokerStatusHeld {
					t.Errorf("late grant was not carried while the run was open: %+v", view.Capacity)
				}
				want(t, b.countEvent(j, "stage_run.unit_quiesced"), 0)
				b.noEnd(j)
				if t.Failed() {
					return
				}
				close(stopped)
				b.terminal(j, "failed", "lost")
				b.quiescencePrecedesEnd(j)
				b.settled(j, "released")
				b.until("writer to finish handling the stale report", func() bool {
					select {
					case <-reported:
						return true
					default:
						return false
					}
				})
				want(t, scalar[int](t, b.peer, `SELECT count(*) FROM events s JOIN stage_runs r ON r.id=s.stage_run_id
WHERE s.stage_run_id=? AND s.kind='stage_run.started' AND r.started_at=s.ts AND json_type(s.payload_json,'$.broker_ref')='object'
AND NOT EXISTS (SELECT 1 FROM events x WHERE x.kind='event.rejected' AND x.causation_kind='event' AND x.causation_id=s.id)`, j.StageRunID), 1)
				want(t, b.fake.Releases[j.StageRunID], 1)
				b.retry(j, cmd.ID)
				want(t, b.units.callCounts().starts, 0)
				b.noPayload(j)
			})
		})
	}
}

func (b *lab) nullRefStart(j contract.Job, cmd contract.CommandRecord) contract.EventRecord {
	t := b.t
	t.Helper()
	root := string(j.Paths.TempRoot)
	dirs, err := os.ReadDir(root)
	must(t, err)
	want(t, len(dirs), 1)
	temp := filepath.Join(root, dirs[0].Name())
	start := example[contract.EventRecord](t, "event.stage-run-started")
	attempt := b.attempts(j, "start_job")
	start.TaskID, start.StageRunID = &j.TaskID, &j.StageRunID
	start.CausationID, start.CausationAttempt = &cmd.ID, &attempt
	start.Ts = contract.Timestamp(stamp())
	start.Payload = object{
		"unit": unitName(j), "run_dir": "runs/" + hexID(j), "recovered": true, "process": nil,
		"workspace_path": j.Paths.Workspace, "temp_dir": temp, "broker_ref": nil,
		"cli_version": nil, "cli_version_untested": false,
		"session_id": j.Spec.Agent.Session.SessionID, "prompt_sha256": hash(read(t, b.file(j, "prompt.md"))),
		"agent_skills_commit": revision,
	}
	checkReportShape(t, start, "stage_run_started")
	return start
}

type heldGrant struct {
	broker.Broker
	requested chan broker.Request
	answer    chan struct{}
	b         *lab
	job       contract.Job
}

func (g *heldGrant) Request(ctx context.Context, req broker.Request) (broker.Observation, error) {
	select {
	case g.requested <- req:
	default:
	}
	select {
	case <-g.answer:
		return g.Broker.Request(ctx, req)
	case <-ctx.Done():
		return broker.Observation{}, ctx.Err()
	}
}

func (g *heldGrant) Release(ctx context.Context, run contract.UUID, ref contract.BrokerRef) (broker.Observation, error) {
	if run == g.job.StageRunID {
		state := g.b.state(g.job)
		quiet := g.b.countEvent(g.job, "stage_run.unit_quiesced")
		if state != "failed" || quiet != 1 {
			g.b.t.Errorf("late grant released from %s with %d committed quiescence events", state, quiet)
		}
	}
	return g.Broker.Release(ctx, run, ref)
}
