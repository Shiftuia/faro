package step8_test

import (
	"errors"
	"os"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// killMidTurn starts a run, lets its CLI begin a turn, kills the daemon and
// boots its successor, whose start_job attempt 2 meets the live unit. It
// returns the job listings made before the successor booted, so only the
// restarted follow's own listings count against it.
func killMidTurn(b *lab, key string) (contract.Job, int) {
	b.t.Helper()
	j := b.start(b.intake(key), "execute")
	b.started(j, false, true, 1)
	b.invocation(j)
	b.shutdown()
	want(b.t, b.units.live(unitName(j)), true)
	lists := b.units.callCounts().lists
	b.boot()
	b.redispatch(j.StageRunID)
	want(b.t, b.attempts(j, "start_job"), 2)
	return j, lists
}

// followsWithoutStopping checks that the successor leaves the live turn alone
// for many follow polls: no stop, no job listing of its own, no closed run
// dir, no quiescence, no end.
func followsWithoutStopping(b *lab, j contract.Job, lists int) {
	b.t.Helper()
	for range 5 {
		advance(10 * time.Second)
		b.pump()
	}
	want(b.t, b.units.stopped(j), false)
	want(b.t, b.units.live(unitName(j)), true)
	_, err := os.Stat(b.file(j, "closed.json"))
	want(b.t, errors.Is(err, os.ErrNotExist), true)
	want(b.t, b.countEvent(j, "stage_run.unit_quiesced"), 0)
	want(b.t, b.units.callCounts().lists, lists)
	b.noEnd(j)
}

// X-48. A daemon killed mid-turn costs no work: its successor follows the
// live unit to its own end and collects the turn's result, one unit and one
// CLI run, never `lost`.
func TestRestartFollowsLiveUnitToItsOwnSuccess(t *testing.T) {
	scenario(t, "fake", func(b *lab) {
		t := b.t
		j, lists := killMidTurn(b, "restart-follows-live-turn")
		followsWithoutStopping(b, j, lists)

		b.finish(j)
		b.terminal(j, "succeeded", "")
		b.hasResult(j)
		b.quiescencePrecedesEnd(j)
		b.settled(j, "released")
		b.manifest(j, "succeeded")
		want(t, b.units.stopped(j), false)
		want(t, b.units.callCounts().starts, 1)
		want(t, b.units.callCounts().maxLive, 1)
		want(t, b.process.count(), 1)
		want(t, b.countEvent(j, "stage_run.started"), 1)
		want(t, scalar[int](t, b.peer, "SELECT count(*) FROM stage_runs WHERE task_id=? AND stage='execute'", j.TaskID), 1)
	})
}

// X-48, X-38. A turn that outlived its daemon and then fails is collected by
// its own typed failure, not by the restart.
func TestRestartCollectsLiveUnitFailureByItsOwnExit(t *testing.T) {
	scenario(t, "fake", func(b *lab) {
		t := b.t
		j, lists := killMidTurn(b, "restart-follows-failing-turn")
		followsWithoutStopping(b, j, lists)

		b.failInvocation(j, 1)
		b.terminal(j, "failed", "protocol_error")
		want(t, scalar[string](t, b.peer, `SELECT coalesce(json_extract(payload_json,'$.failure.error_code'),'')
FROM events WHERE stage_run_id=? AND kind='stage_run.ended'`, j.StageRunID), "")
		want(t, scalar[string](t, b.peer, "SELECT failure_signature FROM stage_runs WHERE id=?", j.StageRunID),
			string(hash([]byte("fixture terminal failure"))))
		b.settled(j, "released")
		want(t, b.units.stopped(j), false)
		want(t, b.units.callCounts().starts, 1)
		want(t, b.process.count(), 1)
	})
}

// X-50. A refused delivery keeps the execute result: the failure gate's
// retry runs only a new deliver attempt carrying that result, and the task
// ends delivered with one execute run and one CLI run.
func TestDeliverRetryReusesKeptResult(t *testing.T) {
	scenario(t, "none", func(b *lab) {
		t := b.t
		task := b.intake("deliver-retry-kept-result")
		j := b.start(task, "execute")
		b.started(j, false, true, 1)
		b.finish(j)
		b.terminal(j, "succeeded", "")

		b.deliverer.refuseNext("push_refused")
		d1 := b.start(task, "deliver")
		b.finish(d1)
		b.terminal(d1, "succeeded", "")
		b.until("failure gate of the refused delivery", func() bool {
			return scalar[int](t, b.peer, "SELECT count(*) FROM gates WHERE task_id=? AND state='open' AND kind='failure'", task) == 1
		})
		want(t, scalar[string](t, b.peer, "SELECT state FROM tasks WHERE id=?", task), "blocked")
		want(t, b.deliverer.memory.Writes(), 0)
		gate := scalar[contract.UUID](t, b.peer, "SELECT id FROM gates WHERE task_id=? AND state='open'", task)
		want(t, scalar[int](t, b.peer, `SELECT count(*) FROM gates, json_each(gates.options_json) o
WHERE gates.id=? AND json_extract(o.value,'$.id')='retry'`, gate), 1)
		want(t, scalar[bool](t, b.peer, "SELECT deadline IS NULL FROM gates WHERE id=?", gate), true)

		_, err := b.e.AnswerGate(t.Context(), contract.Actor{Kind: contract.ActorKindHuman, ID: "maintainer"}, gate,
			contract.AnswerRequest{IdempotencyKey: "retry-delivery", Option: "retry"})
		must(t, err)
		d2 := b.start(task, "deliver")
		want(t, d2.Attempt, 2)
		want(t, d2.Spec.Deliver.SourceStageRunID, j.StageRunID)
		equalJSON(t, encode(t, d2.Spec.Deliver.Result.Body),
			[]byte(scalar[string](t, b.peer, "SELECT result_json FROM stage_runs WHERE id=?", j.StageRunID)))
		b.finish(d2)
		b.terminal(d2, "succeeded", "")

		want(t, scalar[string](t, b.peer, "SELECT state || ':' || outcome_code FROM tasks WHERE id=?", task), "done:delivered")
		want(t, scalar[int](t, b.peer, "SELECT count(*) FROM stage_runs WHERE task_id=? AND stage='execute'", task), 1)
		want(t, scalar[int](t, b.peer, "SELECT count(*) FROM stage_runs WHERE task_id=? AND stage='deliver'", task), 2)
		want(t, b.deliverer.memory.Writes(), 1)
		want(t, b.process.count(), 1)
	})
}
