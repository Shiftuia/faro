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
