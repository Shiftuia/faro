package step6_test

import (
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/brokertest"
	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/engine"
)

// No task or run is seeded. Every ID below comes from an HTTP reply, an
// admitted job, or the single derived-ID cursor for an observed writer input.
func TestIntakeThroughRunEnd(t *testing.T) {
	for _, mode := range []struct {
		kind string
		open func() broker.Broker
	}{
		{"fake", func() broker.Broker { return brokertest.NewFake("held") }},
		{"none", broker.NewNone},
	} {
		for _, outcome := range []string{"done", "blocked", "cancelled"} {
			t.Run(mode.kind+"/"+outcome, func(t *testing.T) {
				// The gate's notification goes to the agent sink alone: the chat takes no per-event notification.
				cfg := withAgentSink(brokerConfig(t, example[contract.Config](t, "config.example"), mode.kind))
				f := setupWithDeclarations(t, cfg, shipped.WorkTypes(t))
				now := instant(epoch)
				b := mode.open()
				e := f.brokerEngine(func() time.Time { return now }, b)
				reply := request(t, f.handler(e), "/v1/tasks", token, intake(t, "from-http"), 201, "")
				task := contract.UUID(reply["task_id"].(string))
				want(t, scalar[int](t, f.peer, "SELECT count(*) FROM tasks WHERE id=? AND state='queued' AND current_stage IS NULL", task), 1)
				must(t, e.Schedule(t.Context()))
				run, cmd, session := claimedJob(t, f, task)
				n, err := e.ClaimCommandAttempt(t.Context(), string(cmd), 0, epoch)
				must(t, err)
				want(t, n, int64(1))
				must(t, e.ReconcileCapacity(t.Context()))
				want(t, capacity(t, f, run), "held")
				start := startedReport(t, f, task, run, cmd)
				start.Ts = epoch
				start.Payload["session_id"] = session
				must(t, e.Submit(t.Context(), start))
				want(t, scalar[string](t, f.peer, "SELECT state FROM stage_runs WHERE id=?", run), "running")

				now = instant(minute)
				reporter := cmd
				if outcome == "cancelled" {
					request(t, f.handler(e), "/v1/tasks/"+string(task)+"/cancel", token, cancelBody("during-run"), 200, "")
					want(t, scalar[int](t, f.peer, "SELECT count(*) FROM outbox WHERE stage_run_id=? AND kind='stop_job' AND state='pending'", run), 1)
					reporter = claimStop(t, f, e, run, minute)
					reportQuiesced(t, f, e, task, run, reporter, minute)
					must(t, e.ReconcileCapacity(t.Context()))
					want(t, capacity(t, f, run), "ended")
				}
				report := endedReport(t, task, run, reporter, session, outcome)
				expectedTitle := report.Payload["result"].(object)["body"].(object)["title"]
				commits := countWriteCommits(t, f.db)
				must(t, e.Submit(t.Context(), report))
				want(t, commits.Load(), int32(1))
				var endID contract.UUID
				var ts contract.Timestamp
				must(t, f.peer.QueryRowContext(t.Context(), `SELECT e.id,e.ts FROM events e JOIN outbox o ON o.result_event_id=e.id
				WHERE e.kind='stage_run.ended' AND e.task_id=? AND e.stage_run_id=? AND e.causation_kind='command'
				AND e.causation_id=o.id AND e.causation_attempt=o.attempts AND o.id=? AND o.state='done'`, task, run, reporter).Scan(&endID, &ts))
				want(t, scalar[int](t, f.peer, `SELECT count(*) FROM stage_runs r JOIN invocations i ON i.stage_run_id=r.id
				WHERE r.id=? AND r.state='succeeded' AND r.running_s=60 AND r.result_schema='faro/result.research.v2'
				AND json_extract(r.result_json,'$.title')=? AND i.event_id=? AND i.n=1 AND i.cost_usd='0.91' AND i.output_tokens=3400`,
					run, expectedTitle, endID), 1)
				must(t, e.ReconcileCapacity(t.Context()))
				want(t, capacity(t, f, run), "ended")
				if fake, ok := b.(*brokertest.Fake); ok {
					want(t, fake.Releases[run], 1)
				}
				switch outcome {
				case "blocked":
					checkGateNotification(t, f, task, endID, ts)
				case "done":
					finishDelivery(t, f, e, b, task, run, endID)
				case "cancelled":
					must(t, e.Schedule(t.Context()))
					want(t, scalar[string](t, f.peer, "SELECT state FROM tasks WHERE id=?", task), "cancelled")
					want(t, scalar[int](t, f.peer, "SELECT count(*) FROM outbox WHERE id=? AND kind='start_job' AND state='cancelled' AND cancelled_by_event=?", cmd, endID), 1)
					want(t, total(t, f, "stage_runs"), 1)
					want(t, total(t, f, "gates"), 0)
				}
			})
		}
	}
}

// Join the intake, claim, and admission through their durable identities.
func claimedJob(t *testing.T, f *fixture, task contract.UUID) (run, cmd contract.UUID, session string) {
	t.Helper()
	must(t, f.peer.QueryRowContext(t.Context(), `SELECT r.id, o.id, json_extract(o.payload_json,'$.job.spec.agent.session.session_id')
		FROM events sub JOIN events queued ON queued.causation_id=sub.id JOIN events claim ON claim.task_id=sub.task_id
		JOIN events running ON running.causation_id=claim.id JOIN events created ON created.causation_id=claim.id
		JOIN stage_runs r ON created.stage_run_id=r.id JOIN events admit ON admit.stage_run_id=r.id JOIN outbox o ON o.caused_by_event=admit.id
		WHERE sub.kind='task.submitted' AND sub.task_id=? AND queued.kind='task.state_changed'
		AND json_extract(queued.payload_json,'$.to')='queued' AND claim.kind='task.claimed' AND queued.seq<claim.seq
		AND running.kind='task.state_changed' AND json_extract(running.payload_json,'$.to')='running'
		AND created.kind='stage_run.created' AND claim.seq<created.seq AND created.seq<admit.seq
		AND r.stage='execute' AND r.state='starting' AND admit.kind='stage_run.admitted' AND o.kind='start_job'`, task).Scan(&run, &cmd, &session))
	return run, cmd, session
}

func finishDelivery(t *testing.T, f *fixture, e *engine.Engine, b broker.Broker, task, source, endID contract.UUID) {
	t.Helper()
	var run contract.UUID
	must(t, f.peer.QueryRowContext(t.Context(), `SELECT r.id FROM stage_runs r JOIN events e ON e.seq=r.created_seq
		WHERE r.task_id=? AND r.stage='deliver' AND r.state='waiting' AND e.kind='stage_run.created'
		AND e.stage_run_id=r.id AND e.causation_kind='event' AND e.causation_id=?`, task, endID).Scan(&run))
	must(t, e.Schedule(t.Context()))
	var cmd contract.UUID
	f.dispatch(t, e.ClaimCommandAttempt, func(c contract.CommandRecord, attempt int64) error {
		want(t, c.Kind, contract.CommandKindStartJob)
		want(t, *c.StageRunID, run)
		want(t, attempt, int64(1))
		want(t, scalar[string](t, f.peer, `SELECT json_extract(payload_json,'$.job.spec.deliver.source_stage_run_id')
			FROM outbox WHERE id=?`, c.ID), string(source))
		cmd = c.ID
		return nil
	})
	if cmd == "" {
		t.Fatal("delivery start was never dispatched")
	}
	must(t, e.ReconcileCapacity(t.Context()))
	want(t, capacity(t, f, run), "held")
	if fake, ok := b.(*brokertest.Fake); ok {
		want(t, fake.Requests[run].Capacity, contract.JobCapacity{Key: "light", CPUTokens: 1, MemMiB: 512})
		want(t, fake.Requests[run].RequestID, cmd)
	}
	body := example[object](t, "delivery.delivered")
	r := example[contract.EventRecord](t, "event.stage-run-ended-succeeded")
	r.ID = contract.UUID(id(555))
	r.TaskID, r.StageRunID, r.CausationID, r.Ts = &task, &run, &cmd, minute
	r.Payload["result"] = object{"schema": "faro/delivery.v2", "body": body, "routing_key": "delivered", "tree_sha": nil}
	r.Payload["invocations"], r.Payload["transcript"], r.Payload["running_s"] = []object{}, nil, 0
	must(t, e.Submit(t.Context(), r))
	must(t, e.ReconcileCapacity(t.Context()))
	want(t, capacity(t, f, run), "ended")
	ref := body["ref"].(string) + "@" + body["commit"].(string)
	want(t, scalar[int](t, f.peer, `SELECT count(*) FROM tasks t JOIN stage_runs r ON r.task_id=t.id JOIN outbox o ON o.stage_run_id=r.id
		JOIN events ended ON ended.id=o.result_event_id JOIN events done ON done.causation_id=ended.id
		WHERE t.id=? AND t.state='done' AND t.outcome_code='delivered' AND json_extract(t.outcome_json,'$.delivery_ref')=?
		AND r.id=? AND r.state='succeeded' AND o.state='done' AND ended.kind='stage_run.ended'
		AND done.kind='task.state_changed' AND json_extract(done.payload_json,'$.to')='done'`, task, ref, run), 1)
}

func endedReport(t *testing.T, task, run, cmd contract.UUID, session, outcome string) contract.EventRecord {
	t.Helper()
	r := example[contract.EventRecord](t, "event.stage-run-ended-succeeded")
	r.TaskID, r.StageRunID, r.CausationID = &task, &run, &cmd
	r.Ts = minute
	r.Payload["running_s"] = 60
	i := r.Payload["invocations"].([]any)[0].(object)
	i["session_id"], i["started_at"], i["ended_at"] = session, epoch, minute
	for _, stream := range []string{"stdout", "stderr"} {
		i[stream].(object)["path"] = "runs/" + strings.ReplaceAll(string(run), "-", "") + "/inv-1." + stream
	}
	r.Payload["transcript"] = nil
	if outcome == "blocked" {
		res := r.Payload["result"].(object)
		res["routing_key"] = "blocked"
		body := res["body"].(object)
		body["status"] = "blocked"
		body["question"] = object{"text": "Which source?", "options": []object{{"id": "docs", "label": "Documentation"}}, "default_option": "docs"}
	}
	return r
}

func checkGateNotification(t *testing.T, f *fixture, task, input contract.UUID, ts contract.Timestamp) {
	t.Helper()
	ids, err := engine.NewDerivedIDs(input, ts)
	must(t, err)
	gate, opened, changed := ids.Next(), ids.Next(), ids.Next()
	command, notification := ids.Next(), ids.Next()
	want(t, scalar[int](t, f.peer, "SELECT count(*) FROM events WHERE causation_kind='event' AND causation_id=?", input), 2)
	want(t, scalar[int](t, f.peer, `SELECT count(*) FROM gates g JOIN tasks t ON t.id=g.task_id
		JOIN events o ON o.id=g.opened_event_id JOIN events s ON s.causation_id=o.causation_id
		JOIN events i ON i.id=o.causation_id
		WHERE t.id=? AND t.state='blocked' AND g.id=? AND g.kind='decision' AND g.state='open'
		AND i.id=? AND o.id=? AND o.kind='gate.opened' AND o.causation_kind='event'
		AND s.id=? AND s.kind='task.state_changed' AND s.causation_kind='event'
		AND o.task_id=t.id AND s.task_id=t.id AND i.seq<o.seq AND o.seq<s.seq
		AND json_extract(o.payload_json,'$.gate_id')=g.id AND json_extract(s.payload_json,'$.to')='blocked'`,
		task, gate, input, opened, changed), 1)
	want(t, scalar[int](t, f.peer, `SELECT count(*) FROM outbox WHERE id=? AND task_id=? AND caused_by_event=?
		AND kind='send_notification' AND state='pending' AND json_extract(payload_json,'$.template')='gate_opened'
		AND json_extract(payload_json,'$.sink')='agent'
		AND json_extract(payload_json,'$.notification_id')=? AND json_extract(payload_json,'$.about_event_id')=?`,
		command, task, input, notification, opened), 1)
	want(t, scalar[int](t, f.peer, "SELECT count(*) FROM outbox WHERE caused_by_event=?", input), 1)
}
