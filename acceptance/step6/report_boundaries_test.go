package step6_test

import (
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/store"
)

func TestMaintenanceResultMustMatchStoredKind(t *testing.T) {
	f := setup(t)
	f.maint(t, 80, "dispatched", 1)
	write(t, f.db, "UPDATE outbox SET payload_json=json_set(payload_json,'$.kind','backup') WHERE id=?", id(80))
	e := f.engine(minute, nil)
	q := store.New(f.peer)
	before, err := q.GetCommand(t.Context(), id(80))
	must(t, err)
	eventCount, commandCount := total(t, f, "events"), total(t, f, "outbox")
	report := gcReport(t, 80)
	if err := e.Submit(t.Context(), report); err == nil {
		t.Fatal("Submit accepted a successful GC result for a backup command")
	}
	after, err := q.GetCommand(t.Context(), id(80))
	must(t, err)
	want(t, after, before)
	want(t, total(t, f, "events"), eventCount)
	want(t, total(t, f, "outbox"), commandCount)

	// The same attempt is still available for its genuine result.
	report.Payload["result"] = object{
		"kind": "backup",
		"gc":   nil,
		"backup": object{
			"path": "/backups/faro.sqlite", "bytes": 4096, "event_count": 1, "integrity_ok": true,
		},
	}
	must(t, e.Submit(t.Context(), report))
	want(t, total(t, f, "outbox"), commandCount+1)
	want(t, scalar[int](t, f.peer, `SELECT count(*) FROM outbox o JOIN events e ON e.id=o.result_event_id
		JOIN outbox next ON next.caused_by_event=e.id
		WHERE o.id=? AND o.state='done' AND o.attempts=1 AND e.kind='command.finished' AND e.causation_id=o.id
		AND e.causation_attempt=o.attempts AND json_extract(e.payload_json,'$.result.kind')='backup'
		AND next.kind='run_maintenance' AND next.state='pending' AND json_extract(next.payload_json,'$.kind')='backup'
		AND json_extract(next.payload_json,'$.trigger')='schedule' AND next.not_before='2026-11-27T00:01:00.000000000Z'`, id(80)), 1)
}

func TestLastMaintenanceIgnoresRejectedSuccess(t *testing.T) {
	const later = "2026-11-26T01:01:00.000000000Z"
	for _, tc := range []struct {
		name, previous string
	}{
		{"without-prior-success", ""},
		{"with-prior-success", epoch},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setup(t)
			f.maint(t, 80, "dispatched", 1)
			e := f.engine(later, nil)
			report := gcReport(t, 80)
			if tc.previous != "" {
				report.Ts = epoch
				must(t, e.Submit(t.Context(), report))
				successor := scalar[contract.UUID](t, f.peer, "SELECT id FROM outbox WHERE kind='run_maintenance' AND state='pending'")
				n, err := e.ClaimCommandAttempt(t.Context(), string(successor), 0, later)
				must(t, err)
				want(t, n, int64(1))
				report.CausationID = &successor
				report.Payload["command_id"] = successor
			}
			command := string(*report.CausationID)
			must(t, e.Startup(t.Context()))
			n, err := e.ClaimCommandAttempt(t.Context(), command, 1, later)
			must(t, err)
			want(t, n, int64(1))
			report.Ts = later
			must(t, e.Submit(t.Context(), report))
			want(t, scalar[int](t, f.peer, `SELECT count(*) FROM events e JOIN events r ON r.causation_id=e.id
				WHERE e.kind='command.finished' AND e.causation_id=? AND e.causation_attempt=1 AND e.ts=?
				AND json_extract(e.payload_json,'$.ok')=1 AND r.kind='event.rejected' AND r.causation_kind='event'
				AND json_extract(r.payload_json,'$.reason_code')='stale_attempt'`, command, later), 1)
			want(t, scalar[string](t, f.peer, "SELECT state||'/'||attempts FROM outbox WHERE id=? AND result_event_id IS NULL", command), "dispatched/2")
			q := store.New(f.peer)
			health, err := q.LastMaintenance(t.Context())
			must(t, err)
			if tc.previous == "" {
				want(t, len(health), 0)
			} else {
				want(t, len(health), 1)
				want(t, health[0].Kind, "gc")
				want(t, health[0].At, tc.previous)
			}
			current := 2
			report.CausationAttempt = &current
			must(t, e.Submit(t.Context(), report))
			health, err = q.LastMaintenance(t.Context())
			must(t, err)
			want(t, len(health), 1)
			want(t, health[0].Kind, "gc")
			want(t, health[0].At, later)
		})
	}
}

func TestSubmitValidatesOriginalResultText(t *testing.T) {
	const validDocument = "# Reclaim / Восстановление\n\nLiteral replacement rune: \uFFFD\n"
	for _, tc := range []struct {
		name, document string
		openQuestions  []string
		wantInvalid    bool
	}{
		{"invalid-document", "# Reclaim / Восстановление\n\nLiteral replacement rune: \xff\n", nil, true},
		{"invalid-typed-slice", validDocument, []string{"Valid question?", "Bad byte: \xff"}, true},
		{"invalid-control-character", "# Notes\nBad byte: \x00\n", nil, true},
		{"valid-unicode", validDocument, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setup(t)
			e := f.engine(epoch, nil)
			reply := request(t, f.handler(e), "/v1/tasks", token, intake(t, "original-result-text"), 201, "")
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
			want(t, scalar[string](t, f.peer, "SELECT state FROM stage_runs WHERE id=?", run), "running")

			report := endedReport(t, task, run, cmd, session, "done")
			body := report.Payload["result"].(object)["body"].(object)
			body["document_md"] = tc.document
			if tc.openQuestions != nil {
				body["open_questions"] = tc.openQuestions
			}
			// Submit the original Go strings so JSON encoding cannot repair them first.
			must(t, f.engine(minute, nil).Submit(t.Context(), report))
			want(t, scalar[int](t, f.peer, `SELECT count(*) FROM invocations i JOIN events ended ON ended.id=i.event_id
				JOIN outbox o ON o.result_event_id=ended.id WHERE i.stage_run_id=? AND i.cost_usd='0.91'
				AND ended.kind='stage_run.ended' AND o.id=? AND o.state='done'`, run, cmd), 1)
			if tc.wantInvalid {
				want(t, scalar[string](t, f.peer, "SELECT state||'/'||coalesce(failure_class,'-') FROM stage_runs WHERE id=?", run), "failed/invalid_output")
				want(t, scalar[int](t, f.peer, `SELECT count(*) FROM stage_runs WHERE id=? AND result_json IS NULL
					AND result_schema IS NULL AND routing_key IS NULL`, run), 1)
				want(t, scalar[int](t, f.peer, `SELECT count(*) FROM gates WHERE task_id=? AND stage_run_id=?
					AND state='open' AND kind='failure' AND json_extract(context_json,'$.failure_class')='invalid_output'`, task, run), 1)
				want(t, scalar[int](t, f.peer, "SELECT count(*) FROM stage_runs WHERE task_id=? AND stage='deliver'", task), 0)
			} else {
				want(t, scalar[string](t, f.peer, "SELECT json_extract(result_json,'$.document_md') FROM stage_runs WHERE id=? AND state='succeeded'", run), tc.document)
				want(t, scalar[int](t, f.peer, "SELECT count(*) FROM stage_runs WHERE task_id=? AND stage='deliver' AND state='waiting'", task), 1)
			}
		})
	}
}
