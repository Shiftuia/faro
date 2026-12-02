package step6_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/api"
	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
)

const escalationReason = "The findings require a follow-up investigation."

func escalationFixture(t *testing.T) *fixture {
	t.Helper()
	raw := shipped.WorkType(t, "research")
	var child, parent object
	must(t, json.Unmarshal(raw, &child))
	must(t, json.Unmarshal(raw, &parent))
	child["name"] = "follow-up"
	child["intake"].(object)["aliases"] = []object{}
	for _, item := range parent["edges"].([]any) {
		edge := item.(object)
		if edge["from"] == "execute" && edge["on"] == "done" {
			edge["to"] = object{"stage": nil, "gate": nil, "end": nil,
				"escalate": object{"work_type": "follow-up", "reason": escalationReason}}
		}
	}
	// Remove the now-unreachable delivery stage from the parent graph.
	parent["stages"] = parent["stages"].([]any)[:1]
	var edges []any
	for _, item := range parent["edges"].([]any) {
		if item.(object)["from"] == "execute" {
			edges = append(edges, item)
		}
	}
	parent["edges"] = edges
	parent["terminal_outcomes"] = []string{"escalated"}

	cfg := brokerConfig(t, example[contract.Config](t, "config.example"), "none")
	role := cfg.Roles["research"]
	role.WorkTypes = append(role.WorkTypes, "follow-up")
	cfg.Roles["research"] = role
	return setupWithDeclarations(t, cfg, map[string][]byte{
		"research.json": []byte(encoded(t, parent)), "follow-up.json": []byte(encoded(t, child)),
	})
}

func detail(t *testing.T, h http.Handler, task contract.UUID) object {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/tasks/"+string(task), nil)
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("GET task %s returned %d: %s", task, w.Code, w.Body)
	}
	_, err := decode.Decode("faro/api-read.v1#/$defs/task_detail", w.Body.Bytes())
	must(t, err)
	var body object
	must(t, json.Unmarshal(w.Body.Bytes(), &body))
	return body["task"].(object)
}

// TestEscalationCommit either publishes both linked tasks or neither. Injecting
// a failure at each write catches a split transaction in either write order.
// INV-9
func TestEscalationCommit(t *testing.T) {
	for _, failure := range []struct{ name, trigger string }{
		{"none", ""},
		{"child-insert", "BEFORE INSERT ON tasks WHEN NEW.parent_task_id IS NOT NULL"},
		{"parent-end", "BEFORE UPDATE OF state ON tasks WHEN NEW.state='escalated'"},
	} {
		t.Run(failure.name, func(t *testing.T) {
			f := escalationFixture(t)
			now := instant(epoch)
			b := broker.NewNone()
			clock := func() time.Time { return now }
			e := f.brokerEngine(clock, b)
			parentReply := request(t, f.handler(e), "/v1/tasks", token, intake(t, "escalation-parent"), 201, "")
			parent := contract.UUID(parentReply["task_id"].(string))
			parentPin := parentReply["work_type"].(object)
			must(t, e.Schedule(t.Context()))
			run, cmd, session := claimedJob(t, f, parent)
			_, err := e.ClaimCommandAttempt(t.Context(), string(cmd), 0, epoch)
			must(t, err)
			must(t, e.ReconcileCapacity(t.Context()))
			start := startedReport(t, f, parent, run, cmd)
			start.Ts, start.Payload["session_id"] = epoch, session
			must(t, e.Submit(t.Context(), start))
			want(t, scalar[string](t, f.peer, "SELECT state FROM stage_runs WHERE id=?", run), "running")

			now = instant(minute)
			end := endedReport(t, parent, run, cmd, session, "done")
			lastResult := encoded(t, end.Payload["result"])
			beforeEvents := total(t, f, "events")
			if failure.trigger != "" {
				write(t, f.db, "CREATE TRIGGER fail_escalation "+failure.trigger+" BEGIN SELECT RAISE(ABORT,'injected escalation fault'); END")
				commits := countWriteCommits(t, f.db)
				err := e.Submit(t.Context(), end)
				if err == nil || !strings.Contains(err.Error(), "injected escalation fault") {
					t.Fatalf("stage report returned %v, want the injected SQLite failure", err)
				}
				want(t, commits.Load(), int32(0))
				want(t, total(t, f, "tasks"), 1)
				want(t, total(t, f, "events"), beforeEvents)
				want(t, scalar[string](t, f.peer, "SELECT state FROM tasks WHERE id=?", parent), "running")
				want(t, scalar[string](t, f.peer, "SELECT state FROM stage_runs WHERE id=?", run), "running")
				want(t, scalar[string](t, f.peer, "SELECT state FROM outbox WHERE id=?", cmd), "dispatched")
				write(t, f.db, "DROP TRIGGER fail_escalation")
				e = f.brokerEngine(clock, b)
			}

			commits := countWriteCommits(t, f.db)
			must(t, e.Submit(t.Context(), end))
			want(t, commits.Load(), int32(1))
			must(t, f.brokerEngine(clock, b).Submit(t.Context(), end))
			want(t, commits.Load(), int32(1))
			want(t, total(t, f, "tasks"), 2)
			want(t, scalar[int](t, f.peer, "SELECT count(*) FROM tasks WHERE parent_task_id=?", parent), 1)
			child := scalar[contract.UUID](t, f.peer, "SELECT id FROM tasks WHERE parent_task_id=?", parent)
			want(t, scalar[int](t, f.peer, "SELECT count(*) FROM events WHERE task_id=? AND kind='task.submitted'", child), 1)
			want(t, scalar[string](t, f.peer, "SELECT state FROM tasks WHERE id=?", parent), "escalated")
			want(t, scalar[string](t, f.peer, "SELECT closed_at FROM tasks WHERE id=?", parent), minute)
			want(t, scalar[string](t, f.peer, "SELECT state FROM tasks WHERE id=?", child), "queued")
			want(t, encoded(t, end.Payload["result"]), lastResult)

			h := api.NewReadHandler(f.peer, f.cfg)
			childTask := detail(t, h, child)
			want(t, childTask["parent_task_id"], any(string(parent)))
			want(t, childTask["work_type"].(object)["name"], any("follow-up"))
			escalation := childTask["spec"].(object)["escalation"].(object)
			want(t, escalation["reason"], any(escalationReason))
			want(t, encoded(t, escalation["last_result"]), lastResult)
			parentTask := detail(t, h, contract.UUID(childTask["parent_task_id"].(string)))
			want(t, parentTask["id"], any(string(parent)))
			want(t, parentTask["parent_task_id"], nil)
			want(t, encoded(t, parentTask["work_type"]), encoded(t, parentPin))

			request(t, f.handler(e), "/v1/tasks/"+string(child)+"/cancel", token, cancelBody("end-child"), 200, "")
			must(t, e.Schedule(t.Context()))
			want(t, detail(t, h, child)["state"], any("cancelled"))
			want(t, encoded(t, detail(t, h, parent)), encoded(t, parentTask))
			want(t, total(t, f, "tasks"), 2)

			rerunSpec := intake(t, "explicit-rerun")
			rerunSpec["parent_task_id"], rerunSpec["rerun_of_task_id"] = child, parent
			rerun := request(t, f.handler(e), "/v1/tasks", token, rerunSpec, 201, "")
			rerunID := contract.UUID(rerun["task_id"].(string))
			if rerunID == parent || rerunID == child {
				t.Fatalf("rerun reused task %s", rerunID)
			}
			rerunTask := detail(t, h, rerunID)
			want(t, rerunTask["parent_task_id"], any(string(child)))
			want(t, rerunTask["rerun_of_task_id"], any(string(parent)))
			want(t, encoded(t, rerunTask["work_type"]), encoded(t, parentPin))
			want(t, encoded(t, detail(t, h, parent)), encoded(t, parentTask))
			replay := request(t, f.handler(e), "/v1/tasks", token, rerunSpec, 200, "")
			want(t, replay["task_id"], rerun["task_id"])
			want(t, total(t, f, "tasks"), 3)

			t.Run("rerun-requires-child", func(t *testing.T) {
				events := total(t, f, "events")
				incomplete := intake(t, "rerun-missing-child")
				incomplete["rerun_of_task_id"] = parent
				r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/tasks", strings.NewReader(encoded(t, incomplete)))
				r.Header.Set("Content-Type", "application/json")
				r.Header.Set("Authorization", "Bearer "+token)
				w := httptest.NewRecorder()
				f.handler(e).ServeHTTP(w, r)
				if w.Code < 400 || w.Code >= 500 {
					t.Fatalf("rerun without its child link returned %d: %s", w.Code, w.Body)
				}
				_, err := decode.Decode("faro/api-write.v1#/$defs/error", w.Body.Bytes())
				must(t, err)
				want(t, total(t, f, "tasks"), 3)
				want(t, total(t, f, "events"), events)
				want(t, encoded(t, detail(t, h, parent)), encoded(t, parentTask))
			})
		})
	}
}
