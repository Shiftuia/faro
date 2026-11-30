package step8_test

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
)

// L-1, L-7. Commit loss after the worker concluded from an older StopCause but
// before it submits. Cover both a lone end and a paired recovery report.
func TestCapacityLossFencesStaleTerminalReport(t *testing.T) {
	for _, class := range []string{"lost", "spawn_error"} {
		t.Run(class, func(t *testing.T) {
			scenario(t, "hostres", func(b *lab) {
				t := b.t
				seen := make(chan terminalReport, 1)
				resume := make(chan struct{})
				b.beforeEnd = holdFirstEnd(seen, resume)
				mode := "hold"
				if class == "spawn_error" {
					mode = "absent"
				}
				b.units.startMode = mode
				j := b.start(b.intake("end-before-loss"), "execute")
				if class == "lost" {
					b.until("submitted start job", func() bool { return b.units.live(unitName(j)) })
					b.units.activate(j)
					b.invocation(j)
					b.started(j, false, true, 1)
					b.units.settle(j, "absent")
				}

				report := b.waitTerminalReport(seen)
				want(t, report.end.Payload["failure"].(object)["class"], any(class))
				want(t, report.start != nil, class == "spawn_error")
				record, err := b.e.StageRun(t.Context(), j.StageRunID)
				must(t, err)
				want(t, record.StopCause == nil, true)
				b.server.endAll("revoked", "operator_revoke")
				b.until("committed capacity loss", func() bool { return b.state(j) == "stopping" })
				b.stopping(j, "capacity_lost")
				want(t, b.commandState(j, "stop_job"), "pending")
				close(resume)

				// The old report leaves the stop eligible to finish the same run.
				b.pump()
				record, err = b.e.StageRun(t.Context(), j.StageRunID)
				must(t, err)
				want(t, record.State, contract.StageRunStateStopping)
				want(t, b.commandState(j, "stop_job"), "pending")
				b.noEnd(j)
				stop := b.stop(j)
				b.until("terminal loss", func() bool { return b.state(j) == "failed" })
				want(t, b.terminalCommand(j), stop.ID)
				want(t, scalar[string](t, b.peer, "SELECT failure_class FROM stage_runs WHERE id=?", j.StageRunID), "capacity_lost")
				want(t, scalar[string](t, b.peer, `SELECT json_extract(e.payload_json, '$.failure.class')
FROM events e WHERE e.stage_run_id=? AND e.kind='stage_run.ended' AND NOT EXISTS
 (SELECT 1 FROM events r WHERE r.kind='event.rejected' AND r.causation_kind='event' AND r.causation_id=e.id)`,
					j.StageRunID), "capacity_lost")
				want(t, scalar[int](t, b.peer, "SELECT count(*) FROM outbox WHERE stage_run_id=? AND state IN ('pending','dispatched')", j.StageRunID), 0)
				b.settled(j, "revoked")
				want(t, b.server.releaseCount(), 0)
				want(t, b.units.callCounts().starts, 1)
				want(t, scalar[int](t, b.peer, "SELECT count(*) FROM stage_runs WHERE task_id=? AND stage=? AND attempt=2", j.TaskID, j.Stage), 1)
			})
		})
	}
}

type terminalReport struct {
	start *contract.EventRecord
	end   contract.EventRecord
}

func holdFirstEnd(seen chan<- terminalReport, resume <-chan struct{}) func(context.Context, *contract.EventRecord, contract.EventRecord) error {
	return func(ctx context.Context, start *contract.EventRecord, end contract.EventRecord) error {
		if seen == nil {
			return nil
		}
		seen <- terminalReport{start, end}
		seen = nil
		select {
		case <-resume:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (b *lab) waitTerminalReport(seen <-chan terminalReport) terminalReport {
	b.t.Helper()
	var report terminalReport
	b.until("worker at the terminal report boundary", func() bool {
		select {
		case report = <-seen:
			return true
		default:
			return false
		}
	})
	return report
}

// G-2c. A cancel before any broker intent needs no reservation or recovered
// start, including when startup has to redispatch the stop.
func TestCancelBeforeBrokerIntent(t *testing.T) {
	for _, mode := range []string{"same-daemon", "restart-before-end"} {
		t.Run(mode, func(t *testing.T) {
			scenario(t, "hostres", func(b *lab) {
				t := b.t
				run := b.admitted(b.intake("cancel-before-broker-intent"), "execute")
				job := b.capacity(contract.Job{StageRunID: run}).Job
				if job == nil {
					t.Fatal("admitted run has no job")
				}
				j := *job
				want(t, b.commandState(j, "start_job"), "pending")
				want(t, b.capacity(j).Pending, false)
				want(t, b.capacity(j).Capacity == nil, true)
				b.cancel(j.TaskID)
				b.stopping(j, "cancel")
				seen := make(chan terminalReport, 1)
				resume := make(chan struct{})
				b.beforeEnd = holdFirstEnd(seen, resume)
				stop := b.stop(j)
				b.waitTerminalReport(seen)
				b.noEnd(j)
				want(t, b.capacity(j).Pending, false)
				want(t, b.capacity(j).Capacity == nil, true)
				must(t, b.e.ReconcileCapacity(t.Context()))
				want(t, len(b.server.submissions()), 0)
				if mode == "restart-before-end" {
					b.shutdown()
					b.beforeEnd = nil
					b.boot()
					want(t, b.stop(j).ID, stop.ID)
					want(t, b.attempts(j, "stop_job"), 2)
				}
				close(resume)
				b.cancelled(j, "stopped", "", 1)
				want(t, b.terminalCommand(j), stop.ID)
				want(t, b.commandState(j, "start_job"), "cancelled")
				want(t, b.commandState(j, "stop_job"), "done")
				want(t, b.attempts(j, "start_job"), 0)
				want(t, b.countEvent(j, "stage_run.started"), 0)
				want(t, scalar[int](t, b.peer, `SELECT count(*) FROM events q JOIN events e
ON e.stage_run_id=q.stage_run_id AND e.kind='stage_run.ended' AND q.seq<e.seq
WHERE q.stage_run_id=? AND q.kind='stage_run.unit_quiesced'`, j.StageRunID), 1)
				want(t, len(b.server.submissions()), 0)
				want(t, b.server.releaseCount(), 0)
				want(t, b.units.callCounts().starts, 0)
				b.noPayload(j)
			})
		})
	}
}

// G-1d. Either half of a schema-valid recovery pair can fail in the domain.
// Return the refusal, leave both transitions unapplied, and allow a corrected
// pair for the same claimed attempt.
func TestSubmitRecoveryRollsBackDomainRejection(t *testing.T) {
	for _, rejected := range []string{"start", "end", "previously-logged-start"} {
		t.Run(rejected, func(t *testing.T) {
			scenario(t, "hostres", func(b *lab) {
				t := b.t
				seen := make(chan terminalReport, 1)
				b.beforeEnd = holdFirstEnd(seen, nil)
				b.units.startMode = "absent"
				j := b.start(b.intake("rejected-recovery"), "execute")
				report := b.waitTerminalReport(seen)
				if report.start == nil {
					t.Fatal("unstarted run submitted an end without its start")
				}
				start, end := *report.start, report.end
				switch rejected {
				case "start", "previously-logged-start":
					start.Payload = parse[object](t, encode(t, start.Payload))
					start.Payload["broker_ref"] = object{"other": true}
				case "end":
					end.Payload = parse[object](t, encode(t, end.Payload))
					end.Payload["state"], end.Payload["failure"] = "stopped", nil
				}
				checkReportShape(t, start, "stage_run_started")
				checkReportShape(t, end, "stage_run_ended")
				if rejected == "previously-logged-start" {
					must(t, b.e.Submit(t.Context(), start))
					want(t, scalar[int](t, b.peer, `SELECT count(*) FROM events s JOIN events r
ON r.causation_kind='event' AND r.causation_id=s.id AND r.kind='event.rejected'
WHERE s.stage_run_id=? AND s.kind='stage_run.started' AND s.causation_id=? AND s.causation_attempt=?`,
						j.StageRunID, *start.CausationID, *start.CausationAttempt), 1)
					want(t, scalar[bool](t, b.peer, "SELECT started_at IS NULL FROM stage_runs WHERE id=?", j.StageRunID), true)
				}
				err := b.e.SubmitRecovery(t.Context(), start, end)
				if err == nil {
					t.Errorf("SubmitRecovery returned nil for a rejected %s", rejected)
				}
				want(t, b.state(j), "starting")
				want(t, scalar[bool](t, b.peer, "SELECT started_at IS NULL FROM stage_runs WHERE id=?", j.StageRunID), true)
				want(t, b.commandState(j, "start_job"), "dispatched")
				want(t, scalar[int](t, b.peer, "SELECT count(*) FROM stage_runs WHERE task_id=?", j.TaskID), 1)
				b.noEnd(j)

				commits := b.watchCommits(j)
				must(t, b.e.SubmitRecovery(t.Context(), *report.start, report.end))
				b.terminal(j, "failed", "spawn_error")
				if rejected == "previously-logged-start" {
					want(t, scalar[int](t, b.peer, `SELECT count(*) FROM events s JOIN stage_runs r ON r.id=s.stage_run_id
WHERE s.stage_run_id=? AND s.kind='stage_run.started' AND s.causation_id=? AND s.causation_attempt=?
AND r.started_at=s.ts AND NOT EXISTS (SELECT 1 FROM events x WHERE x.kind='event.rejected'
AND x.causation_kind='event' AND x.causation_id=s.id)`, j.StageRunID, *start.CausationID, *start.CausationAttempt), 1)
					commits.require(t, "stage_run.started", "stage_run.ended", "stage_run.created", "start_job:done")
				} else {
					b.started(j, false, false, 1)
				}
			})
		})
	}
}

func checkReportShape(t *testing.T, report contract.EventRecord, kind string) {
	t.Helper()
	report.ID, report.Seq = id(987), 1
	_, err := decode.Decode("faro/event.v1", encode(t, report))
	must(t, err)
	_, err = decode.Decode("faro/event.v1#/$defs/payload/"+kind, encode(t, report.Payload))
	must(t, err)
}

// AC-6, X-30. End is committed and the original command is closed before
// the daemon dies. Startup must regenerate the manifest from the committed run.
func TestStartupRepairsTerminalManifest(t *testing.T) {
	for _, damage := range []string{"stale", "missing"} {
		t.Run(damage, func(t *testing.T) {
			scenario(t, "hostres", func(b *lab) {
				t := b.t
				committed := make(chan struct{}, 1)
				b.afterEnd = func(ctx context.Context, _ contract.EventRecord) error {
					committed <- struct{}{}
					<-ctx.Done()
					return ctx.Err()
				}
				j := b.start(b.intake("manifest-crash"), "execute")
				b.started(j, false, true, 1)
				b.finish(j)
				b.until("terminal commit before manifest write", func() bool { return len(committed) == 1 })
				b.terminal(j, "succeeded", "")
				b.settled(j, "released")
				b.shutdown()
				path := b.file(j, "manifest.json")
				old := parse[contract.RunManifest](t, read(t, path))
				want(t, old.StageRun.State, contract.StageRunStateRunning)
				if damage == "missing" {
					must(t, os.Remove(path))
				}
				b.afterEnd = nil
				b.boot()
				b.manifest(j, "succeeded")
				got := parse[contract.RunManifest](t, read(t, path))
				record, err := b.e.StageRun(t.Context(), j.StageRunID)
				must(t, err)
				equalJSON(t, encode(t, got.StageRun), encode(t, record))
				want(t, strings.Contains(string(read(t, path)), stdout), false)
				want(t, b.attempts(j, "start_job"), 1)
				want(t, b.process.count(), 1)
				b.terminal(j, "succeeded", "")
			})
		})
	}
}
