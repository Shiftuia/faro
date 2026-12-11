package step6_test

import (
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// Task 8796: an invalid_output end the worker judged is retried once through the writer, and the retry's start job,
// built by a new engine from the stored state, carries the end's validator errors as previous_failure_detail beside
// previous_failure; no gate opens.
func TestInvalidOutputRetryJobCarriesTheStoredDetail(t *testing.T) {
	f := setup(t)
	e := f.engine(epoch, nil)
	task := contract.UUID(request(t, f.handler(e), "/v1/tasks", token, intake(t, "retry-detail"), 201, "")["task_id"].(string))
	must(t, e.Schedule(t.Context()))
	run, cmd, session := claimedJob(t, f, task)
	_, err := e.ClaimCommandAttempt(t.Context(), string(cmd), 0, epoch)
	must(t, err)
	start := startedReport(t, f, task, run, cmd)
	start.Ts, start.Payload["session_id"] = epoch, session
	must(t, e.Submit(t.Context(), start))

	end := endedReport(t, task, run, cmd, session, "done")
	end.Payload["state"], end.Payload["result"] = "failed", nil
	end.Payload["failure"] = object{"class": "invalid_output", "signature": strings.Repeat("d", 64),
		"error_code": nil, "http_status": nil, "resets_at": nil, "exit_code": 0,
		"validator_errors": []any{object{"path": "/open_questions/2", "keyword": "maxLength"}}}
	must(t, f.engine(minute, nil).Submit(t.Context(), end))
	want(t, scalar[int](t, f.peer, "SELECT count(*) FROM gates WHERE task_id=?", task), 0)

	later := f.engine(minute, nil)
	must(t, later.Schedule(t.Context()))
	var class, detail string
	must(t, f.peer.QueryRowContext(t.Context(), `SELECT
		coalesce(json_extract(o.payload_json,'$.job.spec.agent.inputs.previous_failure'),''),
		coalesce(json_extract(o.payload_json,'$.job.spec.agent.inputs.previous_failure_detail'),'')
		FROM outbox o JOIN stage_runs r ON r.id=o.stage_run_id
		WHERE r.task_id=? AND r.stage='execute' AND r.attempt=2 AND o.kind='start_job'`, task).Scan(&class, &detail))
	want(t, class, "invalid_output")
	for _, word := range []string{"/open_questions/2", "maxLength"} {
		if !strings.Contains(detail, word) {
			t.Errorf("the retry's start job previous_failure_detail %q does not name %q", detail, word)
		}
	}
}
