package step6_test

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/engine"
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
	// Faro schedules no successor: maintenance runs only on an operator's trigger.
	want(t, total(t, f, "outbox"), commandCount)
	want(t, scalar[int](t, f.peer, `SELECT count(*) FROM outbox o JOIN events e ON e.id=o.result_event_id
		WHERE o.id=? AND o.state='done' AND o.attempts=1 AND e.kind='command.finished' AND e.causation_id=o.id
		AND e.causation_attempt=o.attempts AND json_extract(e.payload_json,'$.result.kind')='backup'
		AND NOT EXISTS (SELECT 1 FROM outbox next WHERE next.caused_by_event=e.id)`, id(80)), 1)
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
				f.maint(t, 81, "dispatched", 1)
				next := contract.UUID(id(81))
				report.CausationID = &next
				report.Payload["command_id"] = next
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
		// The agent-text rule is the worker's (X-3, X-7): core reads only the envelope, so a NUL in a fitting body
		// reported straight to the writer is stored as sent.
		{"control-character-past-the-worker", "# Notes\nBad byte: \x00\n", nil, false},
		{"valid-unicode", validDocument, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setup(t)
			_, task, run, cmd, session := runningResearchRun(t, f, "original-result-text")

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
				// The ladder retries an invalid_output once (task 8796): no gate, the stage's next attempt waits.
				want(t, scalar[int](t, f.peer, "SELECT count(*) FROM gates WHERE task_id=?", task), 0)
				want(t, scalar[int](t, f.peer, `SELECT count(*) FROM stage_runs WHERE task_id=? AND stage='execute'
					AND attempt=2 AND state='waiting'`, task), 1)
				want(t, scalar[int](t, f.peer, "SELECT count(*) FROM stage_runs WHERE task_id=? AND stage='deliver'", task), 0)
			} else {
				want(t, scalar[string](t, f.peer, "SELECT json_extract(result_json,'$.document_md') FROM stage_runs WHERE id=? AND state='succeeded'", run), tc.document)
				want(t, scalar[int](t, f.peer, "SELECT count(*) FROM stage_runs WHERE task_id=? AND stage='deliver' AND state='waiting'", task), 1)
			}
		})
	}
}

// runningResearchRun takes a new task through admission and its started report, so the run's end is the next input.
func runningResearchRun(t *testing.T, f *fixture, key string) (e *engine.Engine, task, run, cmd contract.UUID, session string) {
	t.Helper()
	e = f.engine(epoch, nil)
	reply := request(t, f.handler(e), "/v1/tasks", token, intake(t, key), 201, "")
	task = contract.UUID(reply["task_id"].(string))
	must(t, e.Schedule(t.Context()))
	run, cmd, session = claimedJob(t, f, task)
	n, err := e.ClaimCommandAttempt(t.Context(), string(cmd), 0, epoch)
	must(t, err)
	want(t, n, int64(1))
	start := startedReport(t, f, task, run, cmd)
	start.Ts = epoch
	start.Payload["session_id"] = session
	must(t, e.Submit(t.Context(), start))
	want(t, scalar[string](t, f.peer, "SELECT state FROM stage_runs WHERE id=?", run), "running")
	return e, task, run, cmd, session
}

// withCosts replaces the report's invocations by one per cost literal, numbered from 1, each a copy of the first.
// The literal travels as json.Number so nothing repairs it.
func withCosts(report contract.EventRecord, run contract.UUID, costs ...string) contract.EventRecord {
	base := report.Payload["invocations"].([]any)[0].(object)
	var invocations []any
	for i, cost := range costs {
		inv := object{}
		for k, v := range base {
			inv[k] = v
		}
		inv["n"] = i + 1
		usage := object{}
		for k, v := range base["usage"].(object) {
			usage[k] = v
		}
		usage["cost_usd"] = json.Number(cost)
		inv["usage"] = usage
		for _, stream := range []string{"stdout", "stderr"} {
			ref := object{}
			for k, v := range base[stream].(object) {
				ref[k] = v
			}
			ref["path"] = "runs/" + strings.ReplaceAll(string(run), "-", "") + "/inv-" + strconv.Itoa(i+1) + "." + stream
			inv[stream] = ref
		}
		invocations = append(invocations, inv)
	}
	report.Payload["invocations"] = invocations
	return report
}

// The invocation cost column is 32 bytes and a worker's literal is stored as sent: one byte over, in the middle of
// two valid invocations, is a schema_invalid rejection that leaves the run running, its command dispatched and no
// row of the report stored, never a rounded cost or a valid prefix that settles the run; exactly 32 bytes is
// committed unchanged beside its neighbours.
func TestSubmitCostLiteralIsRejectedOverTheColumnAndKeptAtIt(t *testing.T) {
	rejections := func(f *fixture) int {
		return scalar[int](t, f.peer, `SELECT count(*) FROM events WHERE kind='event.rejected'
			AND json_extract(payload_json,'$.reason_code')='schema_invalid'`)
	}
	costs := func(f *fixture, run contract.UUID) string {
		return scalar[string](t, f.peer, `SELECT coalesce(group_concat(n||'='||coalesce(cost_usd,'null'), ','), '')
			FROM (SELECT n, cost_usd FROM invocations WHERE stage_run_id=? ORDER BY n)`, run)
	}
	for _, tc := range []struct {
		name     string
		literal  string
		accepted bool
	}{
		{"33 bytes", "0." + strings.Repeat("1", 31), false},
		{"32 bytes", "0." + strings.Repeat("1", 30), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setup(t)
			e, task, run, cmd, session := runningResearchRun(t, f, "cost-literal")
			before := rejections(f)
			report := withCosts(endedReport(t, task, run, cmd, session, "done"), run, "0.91", tc.literal, "0.5")
			must(t, e.Submit(t.Context(), report))
			if tc.accepted {
				want(t, rejections(f), before)
				want(t, scalar[string](t, f.peer, "SELECT state FROM stage_runs WHERE id=?", run), "succeeded")
				want(t, costs(f, run), "1=0.91,2="+tc.literal+",3=0.5")
				return
			}
			want(t, rejections(f), before+1)
			want(t, scalar[int](t, f.peer, "SELECT count(*) FROM events WHERE kind='stage_run.ended' AND stage_run_id=?", run), 0)
			want(t, scalar[string](t, f.peer, "SELECT state FROM stage_runs WHERE id=?", run), "running")
			want(t, scalar[string](t, f.peer, "SELECT state FROM outbox WHERE id=?", cmd), "dispatched")
			want(t, costs(f, run), "")
		})
	}
}
