package step7_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract/decode"
)

// Find the broker's spelling in keys as well as values, including text that
// embeds it. A broker_ref is the only public field whose contents are opaque.
func containsNativeKind(value any, kind string, skipDetail bool) bool {
	switch node := value.(type) {
	case string:
		return strings.Contains(node, kind)
	case []any:
		for _, item := range node {
			if containsNativeKind(item, kind, skipDetail) {
				return true
			}
		}
	case map[string]any:
		for key, item := range node {
			if key == "broker_ref" && skipDetail {
				continue
			}
			if strings.Contains(key, kind) || containsNativeKind(item, kind, skipDetail) {
				return true
			}
		}
	}
	return false
}

func TestNativeEventKindStaysInOpaqueBrokerDetail(t *testing.T) {
	for _, tc := range []struct {
		name string
		doc  object
	}{
		{"warning-without-reservation", warning(1)},
		{"alert-without-reservation", alert(1)},
		{"warning-with-reservation", event(1, 74, "lease_confirm_denied", "warning",
			object{"cause": "not_granted", "lease_state": "expired", "peer_pid": 12345})},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scenario(t, func(t *testing.T, b *lab) {
				if tc.name == "warning-with-reservation" {
					b.seedView(b.prepare("public-event"), 50, "granted", 0, 1)
					tc.doc["lease_id"], tc.doc["session_id"] = id(50), old
				}
				b.start()
				b.next(events).stream(t, tc.doc)
				b.waitFor("public broker event", func() bool { return b.cursor() == "0/1" })
				equal(t, b.imports(), 1)
				equal(t, b.notifications(), 1)
				kind := tc.doc["kind"].(string)
				for _, record := range []struct {
					name, schema, raw string
				}{
					{"import", "faro/event.v1#/$defs/payload/broker_event_imported",
						value[string](t, b.peer, "SELECT payload_json FROM events WHERE kind='broker.event_imported'")},
					{"notification", "faro/command.v1#/$defs/payload/send_notification",
						value[string](t, b.peer, `SELECT o.payload_json FROM outbox o JOIN events e ON e.id=o.caused_by_event
							WHERE e.kind='broker.event_imported' AND o.kind='send_notification'`)},
				} {
					_, err := decode.Decode(record.schema, []byte(record.raw))
					must(t, err)
					var payload object
					must(t, json.Unmarshal([]byte(record.raw), &payload))
					if containsNativeKind(payload, kind, true) {
						t.Errorf("%s payload exposes native event kind %q outside broker_ref", record.name, kind)
					}
					if record.name == "import" && !containsNativeKind(payload["event"].(object)["broker_ref"], kind, false) {
						t.Errorf("import lost native event kind %q from its opaque detail", kind)
					}
				}
			})
		})
	}
}
