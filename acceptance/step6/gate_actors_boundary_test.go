package step6_test

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/contract"
)

func withGateActors(t *testing.T, cfg contract.Config, decision, failure []string) contract.Config {
	t.Helper()
	var doc object
	must(t, json.Unmarshal([]byte(encoded(t, cfg)), &doc))
	doc["gates"].(object)["allowed_actors"] = object{"decision": decision, "failure": failure}
	var out contract.Config
	must(t, json.Unmarshal([]byte(encoded(t, doc)), &out))
	return out
}

// TestGateActorsFromConfig opens real gates and verifies same-kind callers can
// have different permissions. The gate persists its authorization snapshot.
func TestGateActorsFromConfig(t *testing.T) {
	const decider, responder = "Case Review", "on-call-β"
	for _, tc := range []struct{ kind, outcome, allowed, denied string }{
		{"decision", "blocked", decider, responder}, {"failure", "invalid-output", responder, decider},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			cfg := brokerConfig(t, example[contract.Config](t, "config.example"), "none")
			cfg = withGateActors(t, cfg, []string{decider}, []string{responder})
			f := setupWithDeclarations(t, cfg, map[string][]byte{"research.json": file(t, "../../config/work-types/research.json")})
			for i, actor := range []string{decider, responder} {
				client := f.cfg.Clients[0]
				client.Name = contract.Key([]string{"decider", "responder"}[i])
				client.Actor = contract.Actor{Kind: "human", ID: actor}
				client.TokenSHA256 = digest(actor)
				client.May = []contract.ConfigClientsElemMayElem{"answer_gates"}
				f.cfg.Clients = append(f.cfg.Clients, client)
			}
			now := instant(epoch)
			e := f.brokerEngine(func() time.Time { return now }, broker.NewNone())
			task := contract.UUID(request(t, f.handler(e), "/v1/tasks", token, intake(t, "gate-"+tc.kind), 201, "")["task_id"].(string))
			must(t, e.Schedule(t.Context()))
			run, cmd, session := claimedJob(t, f, task)
			_, err := e.ClaimCommandAttempt(t.Context(), string(cmd), 0, epoch)
			must(t, err)
			must(t, e.ReconcileCapacity(t.Context()))
			start := startedReport(t, f, task, run, cmd)
			start.Ts, start.Payload["session_id"] = epoch, session
			must(t, e.Submit(t.Context(), start))

			now = instant(minute)
			end := endedReport(t, task, run, cmd, session, tc.outcome)
			if tc.outcome == "invalid-output" {
				end.Payload["result"].(object)["body"].(object)["status"] = "unknown-status"
			}
			must(t, e.Submit(t.Context(), end))
			gate := scalar[string](t, f.peer, "SELECT id FROM gates WHERE task_id=? AND kind=? AND state='open'", task, tc.kind)
			dbJSON := scalar[string](t, f.peer, "SELECT allowed_actors_json FROM gates WHERE id=?", gate)
			eventJSON := scalar[string](t, f.peer, "SELECT json_extract(payload_json,'$.allowed_actors') FROM events WHERE task_id=? AND kind='gate.opened'", task)
			for _, raw := range []string{dbJSON, eventJSON} {
				var allowed []string
				must(t, json.Unmarshal([]byte(raw), &allowed))
				if !slices.Equal(allowed, []string{tc.allowed}) {
					t.Fatalf("gate actors = %q, want only %q", allowed, tc.allowed)
				}
			}

			path := "/v1/gates/" + gate + "/answer"
			request(t, f.handler(e), path, tc.denied, answer("denied"), 403, "not_allowed_actor")
			want(t, scalar[string](t, f.peer, "SELECT state FROM gates WHERE id=?", gate), "open")
			request(t, f.handler(e), path, tc.allowed, answer("accepted"), 200, "")
			want(t, scalar[string](t, f.peer, "SELECT answer_actor_id FROM gates WHERE id=?", gate), tc.allowed)
		})
	}
}
