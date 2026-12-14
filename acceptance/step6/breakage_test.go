package step6_test

import (
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// accountSwitch turns the one configured account off (1) or back on (0) as the owner does.
func (r *discordRig) accountSwitch(t *testing.T, key string, value int) {
	t.Helper()
	subject := contract.Key("primary-account")
	_, err := r.e.SetSwitch(t.Context(), contract.Actor{Kind: "human", ID: "reviewer"}, contract.SwitchRequest{
		Schema: "faro.switch-set.v1", IdempotencyKey: contract.IdempotencyKey(key), Kind: contract.SwitchKindAccountOff,
		Subject: &subject, Value: &value, Reason: "account maintenance"})
	must(t, err)
}

func openNoAccountAlerts(t *testing.T, r *discordRig) int {
	t.Helper()
	return scalar[int](t, r.f.peer, "SELECT count(*) FROM alerts WHERE kind='no_runnable_account' AND cleared_event_id IS NULL")
}

// at is an instant before the day's digest slot: 01:00 UTC on 2026-12-13 plus offset.
func at(offset time.Duration) string {
	return instant("2026-12-13T01:00:00.000000000Z").Add(offset).Format("2006-01-02T15:04:05.000000000Z")
}

// Task 15686 AC-1, rule a. Work waiting while no account can run it (the only
// account is off) for more than 30 minutes posts one message when the
// condition starts and one when it clears, never a repeat.
func TestNoRunnableAccountPostsOnceWhenItStartsAndOnceWhenItClears(t *testing.T) {
	r := newDiscordRig(t, false, nil)
	r.now = instant(at(0))
	r.f.waiting(t, r.f.db, 10, "execute", "p2")
	r.accountSwitch(t, "account-off", 1)
	r.pass(t, at(0))
	r.pass(t, at(29*time.Minute))
	want(t, len(r.hook.contents()), 0)
	want(t, openNoAccountAlerts(t, r), 0)

	r.pass(t, at(31*time.Minute))
	want(t, len(r.hook.contents()), 1)
	want(t, openNoAccountAlerts(t, r), 1)
	r.pass(t, at(45*time.Minute))
	r.start(t)
	r.pass(t, at(50*time.Minute))
	want(t, len(r.hook.contents()), 1)

	r.now = instant(at(55 * time.Minute))
	r.accountSwitch(t, "account-on", 0)
	r.pass(t, at(55*time.Minute))
	posts := r.hook.contents()
	want(t, len(posts), 2)
	want(t, openNoAccountAlerts(t, r), 0)
	if posts[0] == posts[1] || strings.TrimSpace(posts[0]) == "" || strings.TrimSpace(posts[1]) == "" {
		t.Errorf("the start and the clear post %q and %q", posts[0], posts[1])
	}
	r.pass(t, at(2*time.Hour))
	want(t, len(r.hook.contents()), 2)
}

// The delay is the configured one, and with no work waiting an account that
// is off for hours alerts nothing.
func TestNoRunnableAccountNeedsWaitingWorkAndItsDelay(t *testing.T) {
	t.Run("nothing waits", func(t *testing.T) {
		r := newDiscordRig(t, false, nil)
		r.now = instant(at(0))
		r.accountSwitch(t, "account-off", 1)
		r.pass(t, at(0))
		r.pass(t, at(3*time.Hour))
		want(t, len(r.hook.contents()), 0)
		want(t, openNoAccountAlerts(t, r), 0)
	})
	t.Run("a configured delay", func(t *testing.T) {
		r := newDiscordRig(t, false, func(cfg *contract.Config) { cfg.Notify.Discord.NoAccountAfterMin = 90 })
		r.now = instant(at(0))
		r.f.waiting(t, r.f.db, 10, "execute", "p2")
		r.accountSwitch(t, "account-off", 1)
		r.pass(t, at(0))
		r.pass(t, at(89*time.Minute))
		want(t, len(r.hook.contents()), 0)
		r.pass(t, at(91*time.Minute))
		want(t, len(r.hook.contents()), 1)
	})
}

// Task 15686 AC-1. With the agent sink beside the chat, an alert of another
// kind, the halt and a task's end reach the agent sink and never Discord.
func TestDiscordGetsNoPerEventPost(t *testing.T) {
	r := newDiscordRig(t, true, nil)
	r.now = instant(at(0))
	must(t, r.e.RaiseAlert(t.Context(), contract.AlertKindDiskLow, "run-root"))
	value := 2
	_, err := r.e.SetSwitch(t.Context(), contract.Actor{Kind: "human", ID: "reviewer"}, contract.SwitchRequest{
		Schema: "faro.switch-set.v1", IdempotencyKey: "halt-on", Kind: contract.SwitchKindPause, Value: &value, Reason: "halt"})
	must(t, err)
	spec := intake(t, "ends-with-a-notification")
	spec["notify_on_end"] = true
	task := request(t, r.f.handler(r.e), "/v1/tasks", token, spec, 201, "")["task_id"].(string)
	request(t, r.f.handler(r.e), "/v1/tasks/"+task+"/cancel", token, cancelBody("end-it"), 200, "")
	r.pass(t, at(time.Minute))
	r.pass(t, at(time.Hour))
	want(t, len(r.hook.contents()), 0)
	got := map[contract.NotificationTemplate]int{}
	for _, m := range r.agent.sent {
		got[m.Kind]++
	}
	for _, template := range []contract.NotificationTemplate{contract.NotificationTemplateAlert,
		contract.NotificationTemplateHalt, contract.NotificationTemplateTaskEnded} {
		want(t, got[template], 1)
	}
	want(t, scalar[int](t, r.f.peer, `SELECT count(*) FROM outbox WHERE kind='send_notification'
		AND json_extract(payload_json,'$.sink')='chat'`), 0)
}
