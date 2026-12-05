package step6_test

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/livewait"
	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/dispatch"
	"github.com/Shiftuia/faro/engine"
	"github.com/Shiftuia/faro/notify"
)

// agentTarget names the agent sink in every fixture here; the chat sink
// keeps config.example's notify.target.
const agentTarget = "agent"

// withAgentSink adds the agent sink, taking templates (every template when
// none are given).
func withAgentSink(cfg contract.Config, templates ...contract.NotificationTemplate) contract.Config {
	cfg.Notify.Agent = &contract.ConfigNotifyAgent{Target: agentTarget, URL: "http://127.0.0.1:9/hooks/faro",
		SecretFile: "/run/faro/webhook.secret", Templates: templates}
	return cfg
}

// researchDeclaring is the shipped research declaration with notify_on_end
// set to value, or without the member when value is nil.
func researchDeclaring(t *testing.T, value *bool) map[string][]byte {
	t.Helper()
	var d map[string]any
	must(t, json.Unmarshal(shipped.WorkType(t, "research"), &d))
	delete(d, "notify_on_end")
	if value != nil {
		d["notify_on_end"] = *value
	}
	return map[string][]byte{"research.json": []byte(encoded(t, d))}
}

// sinkFake is a Notifier fake safe to call from the dispatcher's own
// goroutines: it reports every send on arrived, then waits for hold when one
// is set, then runs during (a send that takes time moves the fake clock
// there), then records the message and answers with fail's error, if any. It
// counts the sends in flight at once, at most one per sink.
type sinkFake struct {
	mu          sync.Mutex
	sent        []notify.Message
	fail        func(notify.Message) error
	during      func(notify.Message)
	hold        chan struct{}
	arrived     chan notify.Message
	inFlight    int
	maxInFlight int
}

func newSinkFake() *sinkFake { return &sinkFake{arrived: make(chan notify.Message, 64)} }

func (s *sinkFake) Send(ctx context.Context, m notify.Message) (string, error) {
	s.mu.Lock()
	s.inFlight++
	s.maxInFlight = max(s.maxInFlight, s.inFlight)
	hold, fail, during := s.hold, s.fail, s.during
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.inFlight--
		s.mu.Unlock()
	}()
	s.arrived <- m
	if hold != nil {
		select {
		case <-hold:
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	if during != nil {
		during(m)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sent = append(s.sent, m)
	if fail != nil {
		if err := fail(m); err != nil {
			return "", err
		}
	}
	return "sink-" + strconv.Itoa(len(s.sent)), nil
}

func (s *sinkFake) messages() []notify.Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]notify.Message(nil), s.sent...)
}

// next waits for the next send to reach the fake; the bound covers a failure only.
func (s *sinkFake) next(t *testing.T, what string) notify.Message {
	t.Helper()
	select {
	case m := <-s.arrived:
		return m
	case <-time.After(livewait.Bound(t)):
		t.Fatalf("%s never reached its sink", what)
		return notify.Message{}
	}
}

// sinks is the writer and the notification sender with a chat and a webhook
// sink over one fake clock, which a fake's send may move while the
// dispatcher's goroutines read it.
type sinks struct {
	mu         sync.Mutex
	now        time.Time
	e          *engine.Engine
	chat, hook *sinkFake
	n          *dispatch.Notifications
}

func (f *fixture) sinks(t *testing.T) *sinks {
	t.Helper()
	return f.sinksWith(newSinkFake(), newSinkFake())
}

// sinksWith builds the sinks over f.cfg with chat as the chat sink and hook
// as the agent sink, either nil for a sink the daemon does not have.
func (f *fixture) sinksWith(chat, hook *sinkFake) *sinks {
	s := &sinks{now: instant(minute), chat: chat, hook: hook}
	adapters := dispatch.Sinks{}
	if chat != nil {
		adapters.Chat = chat
	}
	if hook != nil {
		adapters.Agent = hook
	}
	s.e = engine.New(f.db, f.cfg, commitSHA(), s.clock, nil)
	s.n = dispatch.NewNotifications(f.db, s.e, adapters, f.cfg, s.clock)
	return s
}

func (s *sinks) clock() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.now
}

// set moves the fake clock to offset past the fixture's start.
func (s *sinks) set(offset time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.now = instant(minute).Add(offset)
}

// advance moves the fake clock on by d, as a send that takes d does.
func (s *sinks) advance(d time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.now = s.now.Add(d)
}

func (s *sinks) pass(t *testing.T, offset time.Duration) {
	t.Helper()
	s.set(offset)
	must(t, s.n.Once(t.Context()))
}

// endRows lists a task's queued task_ended rows by target, "target:count" in
// target order, "" for none.
func endRows(t *testing.T, f *fixture, task string) string {
	t.Helper()
	return scalar[string](t, f.peer, `SELECT coalesce(group_concat(target||':'||n, ','), '') FROM (
		SELECT json_extract(payload_json,'$.target') AS target, count(*) AS n FROM outbox
		WHERE kind='send_notification' AND task_id=? AND json_extract(payload_json,'$.template')='task_ended'
		GROUP BY 1 ORDER BY 1)`, task)
}

// A task notifies on its end exactly when its spec says so, or, when the spec
// leaves it out or null, when its work type declares so (off by default); the
// end then queues one task_ended per sink, only the chat's with no agent sink.
func TestTaskEndNotificationFollowsTheWorkTypeAndTheTask(t *testing.T) {
	yes, no := true, false
	type override struct {
		name  string
		set   bool
		value any
	}
	for _, declared := range []*bool{nil, &yes, &no} {
		for _, o := range []override{{"absent", false, nil}, {"null", true, nil}, {"true", true, true}, {"false", true, false}} {
			for _, agentSink := range []bool{true, false} {
				name := "declared " + map[*bool]string{nil: "absent", &yes: "true", &no: "false"}[declared] + "/task " + o.name
				if !agentSink {
					name += "/chat only"
				}
				t.Run(name, func(t *testing.T) {
					cfg := withGateActors(t, example[contract.Config](t, "config.example"), []string{"reviewer"}, []string{"reviewer"})
					if agentSink {
						cfg = withAgentSink(cfg)
					}
					f := setupWithDeclarations(t, cfg, researchDeclaring(t, declared))
					e := f.engine(minute, nil)
					spec := intake(t, "notify-on-end")
					if o.set {
						spec["notify_on_end"] = o.value
					}
					task := request(t, f.handler(e), "/v1/tasks", token, spec, 201, "")["task_id"].(string)
					request(t, f.handler(e), "/v1/tasks/"+task+"/cancel", token, cancelBody("end-it"), 200, "")
					want(t, scalar[string](t, f.peer, "SELECT state FROM tasks WHERE id=?", task), "cancelled")

					effective := declared != nil && *declared
					if b, ok := o.value.(bool); ok {
						effective = b
					}
					expected := ""
					switch {
					case effective && agentSink:
						expected = agentTarget + ":1," + *cfg.Notify.Target + ":1"
					case effective:
						expected = *cfg.Notify.Target + ":1"
					}
					want(t, endRows(t, f, task), expected)
				})
			}
		}
	}
}

// deliveredTask takes a research task from intake through its delivery with
// broker none, as TestIntakeThroughRunEnd does, and returns it with the
// delivery's ref@commit.
func deliveredTask(t *testing.T, f *fixture) (contract.UUID, string) {
	t.Helper()
	now := instant(epoch)
	b := broker.NewNone()
	e := f.brokerEngine(func() time.Time { return now }, b)
	task := contract.UUID(request(t, f.handler(e), "/v1/tasks", token, intake(t, "delivered-end"), 201, "")["task_id"].(string))
	must(t, e.Schedule(t.Context()))
	run, cmd, session := claimedJob(t, f, task)
	n, err := e.ClaimCommandAttempt(t.Context(), string(cmd), 0, epoch)
	must(t, err)
	want(t, n, int64(1))
	must(t, e.ReconcileCapacity(t.Context()))
	start := startedReport(t, f, task, run, cmd)
	start.Ts = epoch
	start.Payload["session_id"] = session
	must(t, e.Submit(t.Context(), start))
	now = instant(minute)
	must(t, e.Submit(t.Context(), endedReport(t, task, run, cmd, session, "done")))
	endID := scalar[string](t, f.peer, "SELECT id FROM events WHERE kind='stage_run.ended' AND stage_run_id=?", run)
	must(t, e.ReconcileCapacity(t.Context()))
	finishDelivery(t, f, e, b, task, run, contract.UUID(endID))
	body := example[object](t, "delivery.delivered")
	return task, body["ref"].(string) + "@" + body["commit"].(string)
}

// requireTaskEnded checks the one message a sink got for a task's end: the
// task's identity and the facts the end reports, structured and in its text.
func requireTaskEnded(t *testing.T, f *fixture, m notify.Message, target string, task contract.UUID, end contract.TaskEnd) {
	t.Helper()
	want(t, m.Kind, contract.NotificationTemplate("task_ended"))
	want(t, m.Target, target)
	want(t, m.ID, contract.UUID(scalar[string](t, f.peer, `SELECT json_extract(payload_json,'$.notification_id') FROM outbox
		WHERE kind='send_notification' AND task_id=? AND json_extract(payload_json,'$.template')='task_ended'
		AND json_extract(payload_json,'$.target')=?`, task, target)))
	if m.TaskID == nil || *m.TaskID != task || m.GateID != nil {
		t.Fatalf("message ids: task %v gate %v", m.TaskID, m.GateID)
	}
	if seq := scalar[int64](t, f.peer, "SELECT seq FROM tasks WHERE id=?", task); m.Seq == nil || int64(*m.Seq) != seq {
		t.Fatalf("message seq %v, task seq %d", m.Seq, seq)
	}
	if m.TaskEnd == nil {
		t.Fatal("a task_ended message without its task end")
	}
	want(t, encoded(t, *m.TaskEnd), encoded(t, end))
	text := notificationText(m)
	parts := []string{end.Title, string(end.WorkType), string(end.Outcome.Code), "faro task show " + string(task)}
	if end.Outcome.DeliveryRef != nil {
		parts = append(parts, *end.Outcome.DeliveryRef)
	}
	if end.FailureClass != nil {
		parts = append(parts, string(*end.FailureClass))
	}
	if end.CostUSD != nil {
		parts = append(parts, string(*end.CostUSD))
	}
	for _, part := range parts {
		if !strings.Contains(text, part) {
			t.Errorf("task_ended message lacks %q:\n%s", part, text)
		}
	}
	if utf8Len := len([]rune(text)); utf8Len > 2000 {
		t.Errorf("task_ended message of %d characters", utf8Len)
	}
}

// A delivered task's end reaches each sink once with its title, work type,
// outcome, delivery ref, the cost its invocations reported, its duration and
// the command that shows it.
func TestTaskEndedMessageReportsTheDelivery(t *testing.T) {
	cfg := withAgentSink(brokerConfig(t, example[contract.Config](t, "config.example"), "none"))
	f := setupWithDeclarations(t, cfg, researchDeclaring(t, new(true)))
	task, ref := deliveredTask(t, f)
	want(t, endRows(t, f, string(task)), agentTarget+":1,"+*cfg.Notify.Target+":1")

	s := f.sinks(t)
	s.pass(t, time.Hour)
	cost := contract.Decimal("0.91")
	end := contract.TaskEnd{
		Title: example[contract.TaskSpec](t, "task-spec.research").Title, WorkType: "research",
		Outcome: contract.Outcome{Code: "delivered", DeliveryRef: &ref}, CostUSD: &cost, DurationS: 60,
	}
	for _, sink := range []struct {
		target string
		fake   *sinkFake
	}{{*cfg.Notify.Target, s.chat}, {agentTarget, s.hook}} {
		sent := sink.fake.messages()
		want(t, len(sent), 1)
		requireTaskEnded(t, f, sent[0], sink.target, task, end)
	}
}

// A task blocked at a failure gate and cancelled by its answer reports the
// gate and the class its failed run ended with, no delivery and no cost.
func TestTaskEndedAtAFailureGateNamesItsClass(t *testing.T) {
	f := setup(t)
	f.cfg = withAgentSink(f.cfg)
	f.failureGate(t, 10)
	write(t, f.db, "UPDATE tasks SET notify_on_end=1 WHERE id=?", id(10))
	request(t, f.handler(f.engine(gateTime, nil)), "/v1/gates/"+id(310)+"/answer", token, answer("end-at-gate"), 200, "")
	want(t, scalar[string](t, f.peer, "SELECT state FROM tasks WHERE id=?", id(10)), "cancelled")

	s := f.sinks(t)
	s.pass(t, time.Hour)
	g := example[contract.GateRecord](t, "gate.failure")
	gate := contract.UUID(id(310))
	end := contract.TaskEnd{
		Title: example[contract.TaskSpec](t, "task-spec.research").Title, WorkType: "research",
		Outcome: contract.Outcome{Code: "cancelled", GateID: &gate}, FailureClass: g.Context.FailureClass,
		DurationS: int(instant(gateTime).Sub(instant(epoch)) / time.Second),
	}
	for _, sink := range []struct {
		target string
		fake   *sinkFake
	}{{*f.cfg.Notify.Target, s.chat}, {agentTarget, s.hook}} {
		sent := sink.fake.messages()
		want(t, len(sent), 1)
		requireTaskEnded(t, f, sent[0], sink.target, contract.UUID(id(10)), end)
	}
}

// An end the writer already recorded queues nothing more when its report
// comes again, as a worker resends it after a crash, nor after a restart; the
// rows a crash left unsent are sent once per sink and never again.
func TestReplayedTaskEndNotifiesOnce(t *testing.T) {
	cfg := withAgentSink(brokerConfig(t, example[contract.Config](t, "config.example"), "none"))
	f := setupWithDeclarations(t, cfg, researchDeclaring(t, new(true)))
	task, _ := deliveredTask(t, f)
	rows := endRows(t, f, string(task))
	want(t, rows, agentTarget+":1,"+*cfg.Notify.Target+":1")

	var ended contract.EventRecord
	var payload string
	must(t, f.peer.QueryRowContext(t.Context(), `SELECT id, ts, task_id, stage_run_id, actor_kind, actor_id, causation_id,
		causation_kind, causation_attempt, payload_json FROM events WHERE kind='stage_run.ended' AND task_id=?
		ORDER BY seq DESC LIMIT 1`, task).Scan(&ended.ID, &ended.Ts, &ended.TaskID, &ended.StageRunID, &ended.Actor.Kind,
		&ended.Actor.ID, &ended.CausationID, &ended.CausationKind, &ended.CausationAttempt, &payload))
	dec := json.NewDecoder(strings.NewReader(payload))
	dec.UseNumber()
	must(t, dec.Decode(&ended.Payload))
	ended.Schema, ended.Kind = "faro.event.v1", contract.EventKindStageRunEnded

	restarted := f.brokerEngine(func() time.Time { return instant(minute).Add(time.Minute) }, broker.NewNone())
	must(t, restarted.Startup(t.Context()))
	events := total(t, f, "events")
	must(t, restarted.Submit(t.Context(), ended))
	want(t, endRows(t, f, string(task)), rows)
	want(t, total(t, f, "events"), events)

	s := f.sinks(t)
	s.pass(t, time.Hour)
	s.pass(t, 2*time.Hour)
	want(t, len(s.chat.messages()), 1)
	want(t, len(s.hook.messages()), 1)
	want(t, scalar[string](t, f.peer, `SELECT group_concat(state||'/'||attempts, ',') FROM outbox
		WHERE kind='send_notification' AND task_id=?`, task), "done/1,done/1")
}

// A webhook that hangs does not hold back the chat: with two alerts due to
// both sinks, the chat sends both while the webhook's first send still waits
// for its answer, which sending in one seq order across sinks never does.
func TestHungWebhookNeverHoldsTheChat(t *testing.T) {
	f := setup(t)
	f.cfg = withAgentSink(f.cfg)
	f.cfg.Notify.PerKindMinIntervalS = 0
	s := f.sinks(t)
	release := make(chan struct{})
	s.hook.hold = release
	for _, subject := range []string{"first", "second"} {
		must(t, s.e.RaiseAlert(t.Context(), contract.AlertKindDiskLow, subject))
	}
	done := make(chan error, 1)
	go func() { done <- s.n.Once(t.Context()) }()
	hung := s.hook.next(t, "the webhook's first alert")
	want(t, hung.Kind, contract.NotificationTemplateAlert)
	for _, which := range []string{"first", "second"} {
		sent := s.chat.next(t, "the chat's "+which+" alert while the webhook hangs")
		want(t, sent.Kind, contract.NotificationTemplateAlert)
	}
	close(release)
	select {
	case err := <-done:
		must(t, err)
	case <-time.After(livewait.Bound(t)):
		t.Fatal("the pass never ended after the webhook answered")
	}
	want(t, scalar[string](t, f.peer, `SELECT group_concat(target||'/'||state, ',') FROM (SELECT json_extract(payload_json,'$.target')
		AS target, state FROM outbox WHERE kind='send_notification' ORDER BY target, seq)`),
		agentTarget+"/done,"+agentTarget+"/done,"+*f.cfg.Notify.Target+"/done,"+*f.cfg.Notify.Target+"/done")
}

// A refusal by the webhook fails only the webhook's row and alerts only its
// target; the chat's copy of the same alert is sent and recorded.
func TestRefusedWebhookAlertsOnlyItsTarget(t *testing.T) {
	f := setup(t)
	f.cfg = withAgentSink(f.cfg)
	f.cfg.Notify.PerKindMinIntervalS = 0
	s := f.sinks(t)
	s.hook.fail = func(notify.Message) error {
		return &notify.Failure{Code: contract.EventPayloadCommandFinishedErrorCodeRejected, Detail: "status 400"}
	}
	must(t, s.e.RaiseAlert(t.Context(), contract.AlertKindDiskLow, "run-root"))
	s.pass(t, 0)
	want(t, len(s.chat.messages()), 1)
	want(t, len(s.hook.messages()), 1)
	state := func(target string) string {
		return scalar[string](t, f.peer, `SELECT o.state||'/'||coalesce(json_extract(e.payload_json,'$.error.code'),'ok') FROM outbox o
			JOIN events e ON e.id=o.result_event_id WHERE o.kind='send_notification' AND json_extract(o.payload_json,'$.target')=?
			AND json_extract(o.payload_json,'$.template')='alert' ORDER BY o.seq LIMIT 1`, target)
	}
	want(t, state(*f.cfg.Notify.Target), "done/ok")
	want(t, state(agentTarget), "failed/rejected")
	alerts := func(subject string) int {
		return scalar[int](t, f.peer, `SELECT count(*) FROM alerts WHERE kind='notification_failed' AND subject=?
			AND cleared_event_id IS NULL`, subject)
	}
	want(t, alerts(agentTarget), 1)
	want(t, alerts(*f.cfg.Notify.Target), 0)
}

// The per-template interval counts per sink: one alert goes to both sinks in
// the same pass, and the next waits the interval in each.
func TestRateLimitIsPerSink(t *testing.T) {
	f := setup(t)
	f.cfg = withAgentSink(f.cfg)
	f.cfg.Notify.PerKindMinIntervalS = 600
	s := f.sinks(t)
	must(t, s.e.RaiseAlert(t.Context(), contract.AlertKindDiskLow, "first"))
	s.pass(t, 0)
	want(t, len(s.chat.messages()), 1)
	want(t, len(s.hook.messages()), 1)
	must(t, s.e.RaiseAlert(t.Context(), contract.AlertKindDiskLow, "second"))
	s.pass(t, 599*time.Second)
	want(t, len(s.chat.messages()), 1)
	want(t, len(s.hook.messages()), 1)
	s.pass(t, 600*time.Second)
	want(t, len(s.chat.messages()), 2)
	want(t, len(s.hook.messages()), 2)
}
