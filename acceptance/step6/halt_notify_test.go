package step6_test

import (
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// Task 1142 AC-1. Turning the halt (pause 2) on and off each sends one halt notification through
// the switch notification path, naming who did it and why; a pause 1 on and off sends none. Task
// 15686: the agent sink gets them, the chat none.
func TestHaltOnAndOffNotifyOnce(t *testing.T) {
	f := setup(t)
	f.cfg = withAgentSink(f.cfg)
	s := f.notifier(t)
	owner := contract.Actor{Kind: "human", ID: "owner-on-call"}
	set := func(key string, value int, reason string, at time.Duration) {
		t.Helper()
		s.now = instant(minute).Add(at)
		_, err := s.e.SetSwitch(t.Context(), owner, contract.SwitchRequest{Schema: "faro.switch-set.v1",
			IdempotencyKey: contract.IdempotencyKey(key), Kind: contract.SwitchKindPause, Value: &value,
			Reason: contract.ReasonText(reason)})
		must(t, err)
	}
	halts := func() []string {
		var out []string
		for _, m := range s.out.sent {
			if m.Kind == contract.NotificationTemplateHalt {
				out = append(out, notificationText(m))
			}
		}
		return out
	}

	set("drain-on", 1, "drain before maintenance", 0)
	set("drain-off", 0, "maintenance done", time.Minute)
	s.pass(t, 2*time.Minute)
	want(t, len(s.out.sent), 0)

	set("halt-on", 2, "runaway spend on primary", time.Hour)
	s.pass(t, time.Hour)
	set("halt-off", 0, "spend understood", 3*time.Hour)
	s.pass(t, 3*time.Hour)
	s.pass(t, 4*time.Hour)
	sent := halts()
	want(t, len(sent), 2)
	want(t, len(s.out.sent), 2)
	for _, m := range s.out.sent {
		want(t, m.Target, agentTarget)
	}
	for i, reason := range []string{"runaway spend on primary", "spend understood"} {
		for _, part := range []string{owner.ID, reason} {
			if !strings.Contains(sent[i], part) {
				t.Errorf("halt notification %d lacks %q:\n%s", i, part, sent[i])
			}
		}
	}
	want(t, scalar[int](t, f.peer, "SELECT count(*) FROM outbox WHERE kind='send_notification' AND json_extract(payload_json,'$.template')='halt'"), 2)
}
