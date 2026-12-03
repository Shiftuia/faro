package step6_test

import (
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// INV-3: a worker's end report naming a failure class or routing key the
// reference data has not registered is refused as the decoder refused it before
// the vocabulary opened: one event.rejected (schema_invalid), the run still
// running and its command attempt still open.
func TestUnregisteredVocabularyIsRejectedAtSubmit(t *testing.T) {
	failed := example[contract.EventRecord](t, "event.stage-run-ended-failed-limit").Payload
	for name, mutate := range map[string]func(p map[string]any){
		"failure class": func(p map[string]any) {
			failure := failed["failure"].(map[string]any)
			failure["class"] = "zz_unregistered"
			p["state"], p["result"], p["failure"] = "failed", nil, failure
		},
		"routing key": func(p map[string]any) {
			res := p["result"].(object)
			res["routing_key"] = "zz_unregistered"
			res["body"].(object)["status"] = "zz_unregistered"
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			e := f.engine(epoch, nil)
			reply := request(t, f.handler(e), "/v1/tasks", token, intake(t, "unregistered-vocabulary"), 201, "")
			task := contract.UUID(reply["task_id"].(string))
			must(t, e.Schedule(t.Context()))
			run, cmd, session := claimedJob(t, f, task)
			n, err := e.ClaimCommandAttempt(t.Context(), string(cmd), 0, epoch)
			must(t, err)
			want(t, n, int64(1))
			start := startedReport(t, f, task, run, cmd)
			start.Ts = epoch
			start.Payload["session_id"] = session
			must(t, e.Submit(t.Context(), start))

			report := endedReport(t, task, run, cmd, session, "done")
			mutate(report.Payload)
			_ = f.engine(minute, nil).Submit(t.Context(), report)
			want(t, scalar[int](t, f.peer, `SELECT count(*) FROM events WHERE kind='event.rejected'
				AND json_extract(payload_json,'$.rejected_kind')='stage_run.ended' AND json_extract(payload_json,'$.reason_code')='schema_invalid'`), 1)
			want(t, scalar[string](t, f.peer, "SELECT state FROM stage_runs WHERE id=?", run), "running")
			want(t, scalar[string](t, f.peer, "SELECT state FROM outbox WHERE id=?", cmd), "dispatched")
			want(t, scalar[int](t, f.peer, "SELECT count(*) FROM events WHERE kind='stage_run.ended'"), 0)
		})
	}
}
