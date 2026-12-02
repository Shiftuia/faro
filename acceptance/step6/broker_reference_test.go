package step6_test

import (
	"encoding/json"
	"testing"

	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/contract"
)

// An earlier adopted reference may name the current reservation. A stale
// observation with a different reference never gives a worker that authority.
func TestStartReportRequiresAdoptedBrokerReference(t *testing.T) {
	const (
		host         = "test-broker"
		adopted      = `{ "ticket" : "\u0061", "version" : 1 }`
		current      = `{ "ticket" : "\u0061", "version" : 2 }`
		neverAdopted = `{"ticket":"someone-else","version":1}`
	)
	for _, tc := range []struct {
		name, ref, state string
	}{
		{"previously-adopted", adopted, "running"},
		{"ignored-stale-observation", neverAdopted, "starting"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setup(t)
			e := f.engine(epoch, nil)
			task := contract.UUID(request(t, f.handler(e), "/v1/tasks", token, intake(t, "reference-fence"), 201, "")["task_id"].(string))
			must(t, e.Schedule(t.Context()))
			run, cmd, session := claimedJob(t, f, task)
			claimed, err := e.ClaimCommandAttempt(t.Context(), string(cmd), 0, epoch)
			must(t, err)
			want(t, claimed, int64(1))
			must(t, e.InitBrokerCursor(t.Context(), host, contract.UUID(id(700)), 0))
			observe := func(key contract.IdempotencyKey, ref string, version int) {
				t.Helper()
				must(t, e.ObserveCapacity(t.Context(), host, 0, run, key, func(broker.Run) (broker.Observation, bool, error) {
					return broker.Observation{Ref: contract.BrokerRef(ref), Status: "held", Version: version}, true, nil
				}))
			}
			observe("first-reference", adopted, 1)
			observe("updated-reference", current, 2)
			observe("stale-reference", neverAdopted, 1)
			saved, err := e.BrokerRun(t.Context(), run)
			must(t, err)
			want(t, string(saved.Ref), current)
			want(t, saved.Capacity.Version, 2)

			report := startedReport(t, f, task, run, cmd)
			report.Ts, report.Payload["session_id"] = epoch, session
			report.Payload["broker_ref"] = json.RawMessage(tc.ref)
			must(t, e.Submit(t.Context(), report))
			want(t, scalar[string](t, f.peer, "SELECT state FROM stage_runs WHERE id=?", run), tc.state)
			if tc.state == "starting" {
				reportID := scalar[contract.UUID](t, f.peer, `SELECT id FROM events WHERE kind='stage_run.started'
					AND causation_kind='command' AND causation_id=? AND causation_attempt=?`, cmd, claimed)
				want(t, scalar[int](t, f.peer, "SELECT count(*) FROM events WHERE causation_id=? AND kind='event.rejected'", reportID), 1)
				want(t, scalar[string](t, f.peer, `SELECT json_extract(payload_json,'$.reason_code') FROM events
					WHERE causation_kind='event' AND causation_id=? AND kind='event.rejected'`, reportID), "invalid_transition")
			}
			want(t, scalar[string](t, f.peer, "SELECT broker_ref FROM stage_runs WHERE id=?", run), current)
		})
	}
}
