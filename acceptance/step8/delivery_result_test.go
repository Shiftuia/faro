package step8_test

import (
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// deliverRefused runs a research task to its first delivery, which the Deliverer refuses for why, and returns the
// task and the deliver run.
func (b *lab) deliverRefused(key string, why contract.Key) (contract.UUID, contract.Job) {
	b.t.Helper()
	task := b.intake(key)
	j := b.start(task, "execute")
	b.started(j, false, true, 1)
	b.finish(j)
	b.terminal(j, "succeeded", "")
	b.deliverer.refuseNext(why)
	d := b.start(task, "deliver")
	b.finish(d)
	return task, d
}

// X-55. A rejection the Deliverer declares, here one no Faro code names, is stored as delivery.v2 and opens a
// failure gate whose context and question carry that key; core keeps no list of rejection values.
func TestDeclaredRejectionOpensAFailureGateNamingIt(t *testing.T) {
	scenario(t, "none", func(b *lab) {
		t := b.t
		task, d := b.deliverRefused("declared-rejection", "branch_exists")
		b.terminal(d, "succeeded", "")
		want(t, scalar[string](t, b.peer, `SELECT result_schema || ' ' || routing_key || ' ' || json_extract(result_json,'$.rejection') || ' ' ||
json_type(result_json,'$.ref') || ' ' || json_type(result_json,'$.commit') || ' ' || json_extract(result_json,'$.detail.said')
FROM stage_runs WHERE id=?`, d.StageRunID), "faro/delivery.v2 rejected branch_exists null null refused by the fake")
		b.until("failure gate of the refused delivery", func() bool {
			return scalar[int](t, b.peer, "SELECT count(*) FROM gates WHERE task_id=? AND state='open' AND kind='failure'", task) == 1
		})
		want(t, scalar[string](t, b.peer, `SELECT question || ' | ' || json_extract(context_json,'$.source') || ' ' ||
json_extract(context_json,'$.delivery_rejection') || ' ' || json_extract(context_json,'$.stage_run_id')
FROM gates WHERE task_id=? AND state='open'`, task), "deliver rejected: branch_exists | deliver branch_exists "+string(d.StageRunID))
		want(t, scalar[string](t, b.peer, "SELECT state FROM tasks WHERE id=?", task), "blocked")
		want(t, b.deliverer.memory.Writes(), 0)
	})
}

// X-56. A rejection the Deliverer does not declare is no delivery result: the worker ends the run
// failed(protocol_error) and stores nothing, and the ladder gates that class at once.
func TestUndeclaredRejectionEndsTheDeliveryProtocolError(t *testing.T) {
	scenario(t, "none", func(b *lab) {
		t := b.t
		task, d := b.deliverRefused("undeclared-rejection", "never_declared")
		b.terminal(d, "failed", "protocol_error")
		want(t, scalar[bool](t, b.peer, "SELECT result_json IS NULL AND result_schema IS NULL AND routing_key IS NULL FROM stage_runs WHERE id=?",
			d.StageRunID), true)
		b.until("failure gate of the failed delivery", func() bool {
			return scalar[int](t, b.peer, "SELECT count(*) FROM gates WHERE task_id=? AND state='open' AND kind='failure'", task) == 1
		})
		want(t, scalar[string](t, b.peer, `SELECT json_extract(context_json,'$.source') || ' ' || json_extract(context_json,'$.failure_class') || ' ' ||
(json_type(context_json,'$.delivery_rejection') IS NULL) FROM gates WHERE task_id=? AND state='open'`, task), "retry_ladder protocol_error 1")
		want(t, b.deliverer.memory.Writes(), 0)
	})
}
