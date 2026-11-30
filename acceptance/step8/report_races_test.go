package step8_test

import (
	"context"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
)

// L-1, L-7. Commit loss after the worker concludes from an older
// StopCause, while its terminal report is still outside the writer.
func TestCapacityLossFencesStaleTerminalReport(t *testing.T) {
	scenario(t, "hostres", func(b *lab) {
		t := b.t
		seen := make(chan contract.EventRecord, 1)
		resume := make(chan struct{})
		b.beforeEnd = holdFirstEnd(seen, resume)
		j := b.start(b.intake("end-before-loss"), "execute")
		b.invocation(j)
		b.started(j, false, true, 1)
		b.units.settle(j, "absent")

		report := b.waitTerminalReport(seen)
		want(t, report.Payload["failure"].(object)["class"], any("lost"))
		record, err := b.e.StageRun(t.Context(), j.StageRunID)
		must(t, err)
		want(t, record.StopCause == nil, true)
		b.server.endAll("revoked", "operator_revoke")
		b.until("committed capacity loss", func() bool { return b.state(j) == "stopping" })
		b.stopping(j, "capacity_lost")
		want(t, b.commandState(j, "stop_job"), "pending")
		close(resume)

		b.pump()
		b.stopping(j, "capacity_lost")
		want(t, b.commandState(j, "stop_job"), "pending")
		stop := b.stop(j)
		b.terminal(j, "failed", "capacity_lost")
		want(t, b.terminalCommand(j), stop.ID)
		want(t, scalar[string](t, b.peer, `SELECT json_extract(e.payload_json, '$.failure.class')
FROM events e WHERE e.stage_run_id=? AND e.kind='stage_run.ended' AND NOT EXISTS
 (SELECT 1 FROM events r WHERE r.kind='event.rejected' AND r.causation_kind='event' AND r.causation_id=e.id)`,
			j.StageRunID), "capacity_lost")
		b.settled(j, "revoked")
		want(t, b.server.releaseCount(), 0)
		want(t, b.units.callCounts().starts, 1)
		b.retry(j, stop.ID)
	})
}

func holdFirstEnd(seen chan<- contract.EventRecord, resume <-chan struct{}) func(context.Context, contract.EventRecord) error {
	var first sync.Once
	return func(ctx context.Context, end contract.EventRecord) error {
		hold := false
		first.Do(func() { hold = true })
		if !hold {
			return nil
		}
		seen <- end
		select {
		case <-resume:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (b *lab) waitTerminalReport(seen <-chan contract.EventRecord) contract.EventRecord {
	b.t.Helper()
	var report contract.EventRecord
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

// G-2c. A cancel before any broker intent closes the run without requesting
// capacity or recording a start.
func TestCancelBeforeBrokerIntent(t *testing.T) {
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
		seen := make(chan contract.EventRecord, 1)
		resume := make(chan struct{})
		b.beforeEnd = holdFirstEnd(seen, resume)
		stop := b.stop(j)
		b.waitTerminalReport(seen)
		b.noEnd(j)
		want(t, b.capacity(j).Pending, false)
		want(t, b.capacity(j).Capacity == nil, true)
		must(t, b.e.ReconcileCapacity(t.Context()))
		want(t, len(b.server.submissions()), 0)
		close(resume)
		b.cancelled(j, "stopped", "", 1)
		want(t, b.terminalCommand(j), stop.ID)
		want(t, b.commandState(j, "start_job"), "cancelled")
		want(t, b.commandState(j, "stop_job"), "done")
		want(t, b.attempts(j, "start_job"), 0)
		want(t, b.countEvent(j, "stage_run.started"), 0)
		b.quiescencePrecedesEnd(j)
		want(t, len(b.server.submissions()), 0)
		want(t, b.server.releaseCount(), 0)
		want(t, b.units.callCounts().starts, 0)
		b.noPayload(j)
	})
}

func checkReportShape(t *testing.T, report contract.EventRecord, kind string) {
	t.Helper()
	report.ID, report.Seq = id(987), 1
	_, err := decode.Decode("faro/event.v1", encode(t, report))
	must(t, err)
	_, err = decode.Decode("faro/event.v1#/$defs/payload/"+kind, encode(t, report.Payload))
	must(t, err)
}

// AC-1, G-1g. A rejected started report leaves an audit row but does not
// record the transition. The replacement still owes a start at collection.
func TestPreviouslyRejectedStartedDoesNotCountAsApplied(t *testing.T) {
	scenario(t, "hostres", func(b *lab) {
		t := b.t
		b.holdStarted = true
		j := b.start(b.intake("rejected-started"), "execute")
		var start contract.EventRecord
		b.until("first started report held outside the writer", func() bool {
			select {
			case start = <-b.startedSeen:
				return true
			default:
				return false
			}
		})
		bad := start
		bad.Payload = parse[object](t, encode(t, start.Payload))
		bad.Payload["broker_ref"] = object{"other": true}
		checkReportShape(t, bad, "stage_run_started")
		must(t, b.e.Submit(t.Context(), bad))
		want(t, scalar[int](t, b.peer, `SELECT count(*) FROM events s JOIN events r
ON r.causation_kind='event' AND r.causation_id=s.id AND r.kind='event.rejected'
WHERE s.stage_run_id=? AND s.kind='stage_run.started' AND s.causation_id=? AND s.causation_attempt=1
AND json_extract(r.payload_json,'$.reason_code')='invalid_transition'`, j.StageRunID, *start.CausationID), 1)
		if err := b.e.Submit(t.Context(), bad); err == nil {
			t.Error("replaying the rejected started returned success")
		}
		want(t, scalar[bool](t, b.peer, "SELECT started_at IS NULL FROM stage_runs WHERE id=?", j.StageRunID), true)
		want(t, b.state(j), "starting")
		b.finish(j)
		b.waitInactive(j)
		b.noEnd(j)
		b.shutdown()

		b.holdStarted = false
		b.boot()
		b.redispatch(j.StageRunID)
		b.terminal(j, "succeeded", "")
		b.hasResult(j)
		b.settled(j, "released")
		want(t, scalar[int](t, b.peer, `SELECT count(*) FROM events s JOIN stage_runs r ON r.id=s.stage_run_id
WHERE s.stage_run_id=? AND s.kind='stage_run.started' AND s.causation_id=? AND s.causation_attempt=2
AND r.started_at=s.ts AND json_type(s.payload_json,'$.broker_ref')='object'
AND NOT EXISTS (SELECT 1 FROM events x WHERE x.kind='event.rejected' AND x.causation_kind='event' AND x.causation_id=s.id)`,
			j.StageRunID, *start.CausationID), 1)
		want(t, b.countEvent(j, "stage_run.started"), 2)
		want(t, b.terminalCommand(j), *start.CausationID)
		want(t, b.attempts(j, "start_job"), 2)
		want(t, b.units.callCounts().starts, 1)
		want(t, b.process.count(), 1)
	})
}

// K-28, AC-6, X-30. End is committed and the original command is closed before
// the daemon dies. Startup must regenerate the manifest from the committed run.
func TestStartupRepairsTerminalManifest(t *testing.T) {
	for _, damage := range []string{"stale", "missing", "same-state-metadata"} {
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
				switch damage {
				case "missing":
					must(t, os.Remove(path))
				case "same-state-metadata":
					record, err := b.e.StageRun(t.Context(), j.StageRunID)
					must(t, err)
					old.StageRun = record
					stale := hash([]byte("older prompt"))
					old.StageRun.PromptSHA256 = &stale
					raw := encode(t, old)
					_, err = decode.Decode("faro/run-manifest.v1", raw)
					must(t, err)
					must(t, os.WriteFile(path, raw, 0600))
				}
				b.afterEnd = nil
				b.boot()
				b.manifest(j, "succeeded")
				got := parse[contract.RunManifest](t, read(t, path))
				record, err := b.e.StageRun(t.Context(), j.StageRunID)
				must(t, err)
				if damage == "same-state-metadata" && (got.StageRun.PromptSHA256 == nil || *got.StageRun.PromptSHA256 != *record.PromptSHA256) {
					t.Fatal("startup left stale prompt metadata on a terminal manifest")
				}
				equalJSON(t, encode(t, got.StageRun), encode(t, record))
				want(t, strings.Contains(string(read(t, path)), stdout), false)
				want(t, b.attempts(j, "start_job"), 1)
				want(t, b.process.count(), 1)
				b.terminal(j, "succeeded", "")
			})
		})
	}
}

// K-28. A terminal manifest can be written before its reservation settles.
// After a restart it must agree with the complete settled run projection.
func TestStartupRepairsTerminalManifestWithHeldCapacity(t *testing.T) {
	scenario(t, "hostres", func(b *lab) {
		t := b.t
		allowRelease := make(chan struct{})
		release := sync.OnceFunc(func() { close(allowRelease) })
		defer release()
		b.server.setBeforeRelease(func() { <-allowRelease })
		j := b.start(b.intake("manifest-before-broker-settlement"), "execute")
		b.started(j, false, true, 1)
		b.finish(j)
		b.terminal(j, "succeeded", "")
		b.manifest(j, "succeeded")
		path := b.file(j, "manifest.json")
		stale := read(t, path)
		old := parse[contract.RunManifest](t, stale)
		want(t, old.StageRun.Capacity != nil, true)
		want(t, old.StageRun.Capacity.Status, contract.BrokerStatusHeld)
		want(t, old.StageRun.Capacity.Settled, false)
		release()
		b.settled(j, "released")
		b.shutdown()
		must(t, os.WriteFile(path, stale, 0600))
		b.boot()
		b.manifest(j, "succeeded")
		got := parse[contract.RunManifest](t, read(t, path))
		record, err := b.e.StageRun(t.Context(), j.StageRunID)
		must(t, err)
		want(t, record.Capacity != nil, true)
		want(t, record.Capacity.Status, contract.BrokerStatusEnded)
		want(t, record.Capacity.Settled, true)
		want(t, got.StageRun.Capacity != nil, true)
		if got.StageRun.Capacity.Status != record.Capacity.Status || got.StageRun.Capacity.Settled != record.Capacity.Settled {
			t.Fatalf("startup left manifest capacity %s (settled: %t), committed capacity is %s (settled: %t)",
				got.StageRun.Capacity.Status, got.StageRun.Capacity.Settled, record.Capacity.Status, record.Capacity.Settled)
		}
		equalJSON(t, encode(t, got.StageRun), encode(t, record))
	})
}
