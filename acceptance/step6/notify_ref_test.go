package step6_test

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/livewait"
	"github.com/Shiftuia/faro/adapters/webhook"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
	"github.com/Shiftuia/faro/dispatch"
)

// The webhook body of a task's notification carries the task's notify_ref (task 44566), the string its spec set,
// byte for byte; a task without one posts a body with no notify_ref member. Both tasks notify on their end, are
// cancelled through the write API, and one notification pass sends their task_ended through the real signed webhook
// adapter to a local receiver.
func TestWebhookNotificationCarriesTheTasksNotifyRef(t *testing.T) {
	const ref = "thread 7/ü: ✓ «réf»"
	yes := true
	cfg := withAgentSink(withGateActors(t, example[contract.Config](t, "config.example"), []string{"reviewer"}, []string{"reviewer"}))
	cfg.Notify.PerKindMinIntervalS = 0
	f := setupWithDeclarations(t, cfg, researchDeclaring(t, &yes))
	e := f.engine(minute, nil)
	withRef := intake(t, "notify-ref-webhook")
	withRef["notify_ref"] = ref
	tagged := request(t, f.handler(e), "/v1/tasks", token, withRef, 201, "")["task_id"].(string)
	plain := request(t, f.handler(e), "/v1/tasks", token, intake(t, "notify-ref-webhook-none"), 201, "")["task_id"].(string)
	for i, task := range []string{tagged, plain} {
		request(t, f.handler(e), "/v1/tasks/"+task+"/cancel", token, cancelBody("end-"+string(rune('a'+i))), 200, "")
		want(t, endRows(t, f, task), agentTarget+":1")
	}

	server, posts := receiver(t)
	clock := func() time.Time { return instant(minute) }
	adapter, err := webhook.New(server.URL+"/hooks/faro", secretFile(t, hmacSecret+"\n", 0600), livewait.Bound(t), clock)
	must(t, err)
	must(t, dispatch.NewNotifications(f.db, e, dispatch.Sinks{Agent: adapter}, f.cfg, clock).Once(t.Context()))

	got := posts()
	if len(got) != 2 {
		t.Fatalf("the receiver got %d posts, want the two task_ended", len(got))
	}
	byTask := map[string][]byte{}
	for _, p := range got {
		want(t, p.signature, signature(hmacSecret, p.timestamp, p.body))
		_, err := decode.Decode("faro/common.v1#/$defs/notification", p.body)
		must(t, err)
		var n contract.Notification
		strict := json.NewDecoder(bytes.NewReader(p.body))
		strict.DisallowUnknownFields()
		must(t, strict.Decode(&n))
		want(t, n.Template, contract.NotificationTemplateTaskEnded)
		if n.TaskID == nil {
			t.Fatalf("a task_ended body names no task: %s", p.body)
		}
		byTask[string(*n.TaskID)] = p.body
	}

	var members map[string]json.RawMessage
	must(t, json.Unmarshal(byTask[tagged], &members))
	raw, present := members["notify_ref"]
	if !present {
		t.Fatalf("the body of a task with notify_ref %q carries none: %s", ref, byTask[tagged])
	}
	var echoed string
	must(t, json.Unmarshal(raw, &echoed))
	want(t, echoed, ref)

	members = nil
	must(t, json.Unmarshal(byTask[plain], &members))
	if raw, present := members["notify_ref"]; present {
		t.Fatalf("the body of a task without notify_ref carries notify_ref %s", raw)
	}
}
