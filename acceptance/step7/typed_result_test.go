package step7_test

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
)

func TestTypedResultInvalidUTF8KeepsUsage(t *testing.T) {
	now, err := time.Parse(time.RFC3339Nano, stamp)
	must(t, err)
	f := setup(t, func() time.Time { return now })
	cmd := f.admit(t, "typed-result")
	run := *cmd.StageRunID
	job := cmd.Payload["job"].(object)
	session := job["spec"].(object)["agent"].(object)["session"].(object)["session_id"]
	rel := "runs/" + filepath.Base(runDir(cmd))
	start := example[contract.EventRecord](t, "event.stage-run-started")
	start.TaskID, start.StageRunID, start.CausationID = cmd.TaskID, cmd.StageRunID, &cmd.ID
	start.Ts = stamp
	start.Payload["session_id"], start.Payload["run_dir"] = session, rel
	start.Payload["workspace_path"] = job["paths"].(object)["workspace"]
	start.Payload["unit"] = "faro-R" + filepath.Base(rel) + ".service"

	must(t, f.engine.Submit(t.Context(), start))
	equal(t, value[string](t, f.peer, "SELECT state FROM stage_runs WHERE id=?", run), "running")

	end := example[contract.EventRecord](t, "event.stage-run-ended-succeeded")
	end.TaskID, end.StageRunID, end.CausationID = cmd.TaskID, cmd.StageRunID, &cmd.ID
	now = now.Add(time.Minute)
	end.Ts = contract.Timestamp(now.Format(time.RFC3339Nano))
	end.Payload["running_s"], end.Payload["transcript"] = 60, nil
	inv := end.Payload["invocations"].([]any)[0].(object)
	inv["session_id"], inv["started_at"], inv["ended_at"] = session, stamp, end.Ts
	for _, s := range []string{"stdout", "stderr"} {
		inv[s].(object)["path"] = rel + "/inv-1." + s
	}
	var result contract.EventPayloadStageRunEndedResult
	must(t, json.Unmarshal([]byte(encode(t, end.Payload["result"])), &result))
	const invalid = "# Initial findings\n\n\xff"
	result.Body["document_md"] = invalid
	end.Payload["result"] = &result // Marshal would silently replace the bad byte.
	must(t, f.engine.Submit(t.Context(), end))
	equal(t, result.Body["document_md"], any(invalid))
	equal(t, end.Payload["result"], any(&result))
	equal(t, value[string](t, f.peer, "SELECT state||'/'||coalesce(failure_class,'-') FROM stage_runs WHERE id=?", run), "failed/invalid_output")
	equal(t, value[int](t, f.peer, `SELECT count(*) FROM invocations i JOIN events e ON e.id=i.event_id JOIN outbox c ON c.result_event_id=e.id
 WHERE i.stage_run_id=? AND e.stage_run_id=i.stage_run_id AND e.task_id=? AND e.kind='stage_run.ended'
 AND c.id=? AND c.state='done' AND i.n=1 AND i.input_tokens=12000 AND i.output_tokens=3400 AND i.cost_usd='0.91'`, run, *cmd.TaskID, cmd.ID), 1)
	// The ladder retries an invalid_output once (task 8796): no gate, the stage's next attempt waits.
	equal(t, value[int](t, f.peer, "SELECT count(*) FROM gates WHERE task_id=?", *cmd.TaskID), 0)
	equal(t, value[int](t, f.peer, "SELECT count(*) FROM stage_runs WHERE task_id=? AND attempt=2 AND state='waiting'", *cmd.TaskID), 1)
}
