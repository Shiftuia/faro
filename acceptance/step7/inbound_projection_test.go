package step7_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	osexec "os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
	wire "github.com/Shiftuia/hostres/contractv1"
)

// Read the examples from the same module version the adapter was built against.
func pinnedExamples(t *testing.T, kinds ...string) map[string]map[string]object {
	t.Helper()
	cmd := osexec.CommandContext(t.Context(), "go", "list", "-m", "-f", "{{.Dir}}", "github.com/Shiftuia/hostres")
	cmd.Dir = "../.."
	cmd.Env = append(os.Environ(), "GOPROXY=off", "GOWORK=off", "GOTOOLCHAIN=local")
	out, err := cmd.Output()
	must(t, err)
	dir := strings.TrimSpace(string(out))
	if dir == "" {
		t.Fatal("the pinned hostres module has no directory")
	}
	results := make(map[string]map[string]object, len(kinds))
	for _, kind := range kinds {
		path := filepath.Join(dir, "contracts", "examples", kind)
		entries, err := os.ReadDir(path)
		must(t, err)
		documents := map[string]object{}
		for _, entry := range entries {
			name := entry.Name()
			if entry.IsDir() || !strings.HasSuffix(name, ".json") || strings.HasPrefix(name, "invalid-") {
				continue
			}
			raw := read(t, filepath.Join(path, name))
			_, err := wire.Decode(kind+".schema.json", raw)
			must(t, err)
			var doc object
			must(t, json.Unmarshal(raw, &doc))
			documents[name] = doc
		}
		if len(documents) == 0 {
			t.Fatalf("no valid %s examples at the pin", kind)
		}
		results[kind] = documents
	}
	return results
}

type capacityProjection struct {
	status  broker.Status
	reason  broker.Reason
	settled bool
}

// The native states and reasons are input facts. Expected outcomes are Faro
// port values expressed independently of the adapter's projection functions.
var inboundCapacity = map[string]capacityProjection{
	"queued/":                   {"waiting", "", false},
	"granted/":                  {"held", "", false},
	"draining/session_expired":  {"lost", "expired", false},
	"released/client_release":   {"ended", "released", true},
	"expired/session_expired":   {"lost", "expired", true},
	"expired/host_reboot":       {"lost", "revoked", true},
	"cancelled/client_cancel":   {"lost", "cancelled", true},
	"cancelled/session_expired": {"lost", "expired", true},
	"timed_out/wait_timeout":    {"lost", "timeout", true},
	"rejected/infeasible":       {"lost", "denied", true},
	"revoked/operator_revoke":   {"lost", "revoked", true},
}

func (b *lab) projectThroughPort(view object, atPin bool) broker.Observation {
	t := b.t
	t.Helper()
	b.startPort()
	cmd := b.prepare("inbound-projection")
	post, pass := b.submitThroughPort(cmd)
	// Change the wire fixture's identity to the actual admitted request.
	view["host_id"], view["session_id"], view["lease_id"] = host, old, id(50)
	view["request"], view["tenant"], view["class"], view["session_holder"] = b.expectedSubmit(cmd), "faro", "work", "faro"
	if grant, ok := view["grant"].(object); ok {
		if env, ok := grant["env"].(object); ok {
			env["HOSTRES_LEASE"] = id(50)
		}
	}
	if atPin {
		post.json(t, http.StatusCreated, "lease", view)
	} else {
		raw := encode(t, view)
		if _, err := wire.Decode("lease.schema.json", []byte(raw)); err == nil {
			t.Fatal("future-minor fixture unexpectedly passed strict decoding at the pin")
		}
		post.answer <- reply{code: http.StatusCreated, kind: "application/json", body: raw}
	}
	b.finishPass(pass)
	run, err := b.engine.BrokerRun(t.Context(), *cmd.StageRunID)
	must(t, err)
	if run.Capacity == nil {
		t.Fatal("adapter did not publish a capacity observation")
	}
	raw := encode(t, run.Capacity)
	_, err = decode.Decode("faro/common.v1#/$defs/broker_observation", []byte(raw))
	must(t, err)
	return *run.Capacity
}

// Every pinned lease and wait example crosses the adapter. Standalone
// wait samples ride in a queued reply, the transport the adapter reads in step 7.
func TestPinnedInboundCapacityProjections(t *testing.T) {
	fixtures := pinnedExamples(t, "lease", "wait-status")
	var embeddedWaits, settledGrants int
	for name, view := range fixtures["lease"] {
		t.Run("lease/"+name, func(t *testing.T) {
			scenario(t, func(t *testing.T, b *lab) {
				end, _ := view["end_reason"].(string)
				key := fmt.Sprintf("%s/%s", view["state"], end)
				want, ok := inboundCapacity[key]
				if !ok {
					t.Fatalf("fixture %s has no port expectation for %s", name, key)
				}
				if wait := view["wait"]; wait != nil {
					embeddedWaits++
					_, err := wire.Decode("wait-status.schema.json", []byte(encode(t, wait)))
					must(t, err)
				}
				got := b.projectThroughPort(view, true)
				equal(t, got.Status, want.status)
				equal(t, got.Settled, want.settled)
				var reason broker.Reason
				if got.Reason != nil {
					reason = *got.Reason
				}
				equal(t, reason, want.reason)
				equal(t, got.Version, int(view["rev"].(float64)))
				if wait := view["waited_ms"]; wait != nil {
					if got.WaitedMs == nil {
						t.Fatal("observation lost wait accounting")
					}
					equal(t, *got.WaitedMs, int(wait.(float64)))
				} else {
					equal(t, got.WaitedMs, nil)
				}
				if view["granted_at"] != nil && want.settled {
					settledGrants++
					if got.WaitedMs == nil || view["usage"] == nil {
						t.Fatal("settled grant fixture did not prove wait and usage accounting")
					}
					var ref struct{ View struct{ Usage object } }
					must(t, json.Unmarshal(got.Ref, &ref))
					if len(ref.View.Usage) == 0 {
						t.Fatal("adapter reference lost terminal usage")
					}
					usage := view["usage"].(object)
					for key, expected := range usage {
						equal(t, ref.View.Usage[key], expected)
					}
					if cpu := usage["cpu_usec"]; cpu != nil {
						if got.Usage == nil {
							t.Fatal("observation lost measured CPU usage")
						}
						equal(t, got.Usage.CPUMs, int(cpu.(float64))/1000)
					}
				}
			})
		})
	}
	if embeddedWaits == 0 || settledGrants == 0 {
		t.Fatal("pinned matrix must include embedded waits and settled grants")
	}
	for name, wait := range fixtures["wait-status"] {
		t.Run("wait/"+name, func(t *testing.T) {
			scenario(t, func(t *testing.T, b *lab) {
				view := wireFile(t, "queued")
				view["wait"] = wait
				got := b.projectThroughPort(view, true)
				equal(t, got.Status, contract.BrokerStatusWaiting)
				equal(t, got.Settled, false)
				equal(t, got.Reason, nil)
			})
		})
	}
}

func TestFutureMinorInboundCapacityProjections(t *testing.T) {
	t.Run("wait-reasons", func(t *testing.T) {
		scenario(t, func(t *testing.T, b *lab) {
			view := wireFile(t, "queued")
			wait := view["wait"].(object)
			wait["reasons"].([]any)[0].(object)["reason"] = "future_wait_reason"
			wait["wait_ms_by_reason"].(object)["future_wait_reason"] = 5
			_, err := wire.Decode("wait-status.schema.json", []byte(encode(t, wait)))
			if err == nil {
				t.Fatal("pinned wait schema unexpectedly accepts a future reason")
			}
			view["wait_ms_by_reason"] = object{"cpu_capacity": 13, "future_wait_reason": 5, "another_future_reason": 7}
			got := b.projectThroughPort(view, false)
			equal(t, got.Status, contract.BrokerStatusWaiting)
			var ref struct {
				View struct {
					Waits map[string]int `json:"wait_ms_by_reason"`
					Wait  struct {
						Reasons []struct{ Reason string } `json:"reasons"`
					} `json:"wait"`
				}
			}
			must(t, json.Unmarshal(got.Ref, &ref))
			equal(t, len(ref.View.Waits), 2)
			equal(t, ref.View.Waits["cpu_capacity"], 13)
			equal(t, ref.View.Waits["unknown"], 12)
			if reasons := ref.View.Wait.Reasons; len(reasons) != 1 || reasons[0].Reason != "unknown" {
				t.Fatalf("projected wait reasons = %+v, want one reason named unknown", reasons)
			}
		})
	})
	t.Run("state-and-field", func(t *testing.T) {
		scenario(t, func(t *testing.T, b *lab) {
			view := wireFile(t, "queued")
			view["state"], view["future_field"] = "future_state", 1
			got := b.projectThroughPort(view, false)
			equal(t, got.Status, contract.BrokerStatusLost)
			if got.Reason == nil {
				t.Fatal("unknown state has no Faro reason")
			}
			equal(t, *got.Reason, contract.BrokerReasonUnknown)
			equal(t, got.Settled, false)
			if bytes.Contains(got.Ref, []byte("future_field")) {
				t.Error("adapter retained an unrecognized lease field")
			}
		})
	})
}

func TestPinnedInboundWarningAndAlertProjections(t *testing.T) {
	fixtures := pinnedExamples(t, "event")["event"]
	// The pin also has examples of info records. Include an alert without a
	// reservation so event import is covered regardless of its subject.
	fixtures["no-reservation-alert"] = alert(1)
	importable := 0
	for name, event := range fixtures {
		severity := event["severity"]
		if severity != "warning" && severity != "alert" {
			continue
		}
		importable++
		t.Run(name, func(t *testing.T) {
			scenario(t, func(t *testing.T, b *lab) {
				event["host_id"], event["instance_id"], event["seq"] = host, instance, 1
				if _, leaseScoped := event["lease_id"]; leaseScoped {
					b.seedView(b.prepare("projection-event"), 50, "granted", 0, 1)
					event["lease_id"], event["session_id"] = id(50), old
				}
				b.start()
				b.next(events).stream(t, event)
				b.waitFor("imported warning or alert", func() bool { return b.cursor() == "0/1" })
				equal(t, b.imports(), 1)
				equal(t, b.notifications(), 1)
				raw := value[string](t, b.peer, "SELECT payload_json FROM events WHERE kind='broker.event_imported'")
				_, err := decode.Decode("faro/event.v1#/$defs/payload/broker_event_imported", []byte(raw))
				must(t, err)
				var payload object
				must(t, json.Unmarshal([]byte(raw), &payload))
				ref := payload["event"].(object)
				equal(t, ref["event_id"], event["event_id"])
				equal(t, ref["severity"], severity)
				equal(t, ref["host_id"], event["host_id"])
			})
		})
	}
	if importable < 2 {
		t.Fatal("event matrix did not exercise both pinned imports and alerts")
	}
}
