package step4_test

import (
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
	"github.com/Shiftuia/faro/core/task"
	"github.com/Shiftuia/faro/notify"
)

// twoSinks are two sinks that take every template, in route order: the chat
// takes no per-event notification (task 15686), so per-sink ids and order are
// pinned on two agent-kind sinks.
var twoSinks = []notify.Sink{{Kind: contract.NotificationSinkAgent, Target: "agent"}, {Kind: contract.NotificationSinkAgent, Target: "agent-2"}}

// requireSink checks that a command names the sink it was built for, which
// alone picks the Notifier that sends it and every retry of it.
func requireSink(t *testing.T, p contract.CommandPayloadSendNotification, sink notify.Sink) {
	t.Helper()
	if p.Sink == nil {
		t.Fatalf("a send_notification for %q names no sink", sink.Target)
	}
	equal(t, "sink", *p.Sink, sink.Kind)
	equal(t, "target", p.Target, sink.Target)
}

// sendPayload decodes a send_notification command's payload as the dispatcher does.
func sendPayload(t *testing.T, c contract.CommandRecord) contract.CommandPayloadSendNotification {
	t.Helper()
	equal(t, "command kind", c.Kind, contract.CommandKindSendNotification)
	wire, err := decode.Decode("faro/command.v1#/$defs/payload/send_notification", []byte(encoded(t, c.Payload)))
	if err != nil {
		t.Fatal(err)
	}
	return *wire.(*contract.CommandPayloadSendNotification)
}

// derivedOf returns the id of the one derived event of kind whose payload's
// `to` is to ("" matches any).
func derivedOf(t *testing.T, out task.Output, kind contract.EventKind, to string) contract.UUID {
	t.Helper()
	var found []contract.UUID
	for _, d := range out.Derived {
		if d.Event.Kind != kind {
			continue
		}
		if to != "" && !strings.Contains(encoded(t, d.Payload), `"to":"`+to+`"`) {
			continue
		}
		found = append(found, d.Event.ID)
	}
	if len(found) != 1 {
		t.Fatalf("derived %s to %q: %v", kind, to, found)
	}
	return found[0]
}

// cancelBlocked cancels a research task blocked at a failure gate, which
// ends it.
func cancelBlocked(t *testing.T) (task.Input, task.Output, contract.UUID) {
	t.Helper()
	g := failureGate(t)
	state, env := blockedTask(t, snapshot(t), g)
	in := input(90, at(90), "task.cancelled", contract.EventPayloadTaskCancelled{Reason: "operator request"})
	in.Event.TaskID, in.Event.Actor = ptr(g.TaskID), contract.Actor{Kind: "human", ID: "reviewer"}
	return in, applyTask(t, state, in, env), g.TaskID
}

// failRunning ends a running research task's run with an auth failure, which
// opens a failure gate and blocks the task: no end.
func failRunning(t *testing.T) (task.Input, task.Output) {
	t.Helper()
	state, env := researchTask(t, snapshot(t), id(1), "running", "execute")
	state.Runs = []task.Run{{Record: contract.StageRunRecord{ID: id(2), TaskID: id(1), Stage: "execute", Kind: "execute",
		State: "running", Attempt: 1, Role: ptr(contract.Key("research")), Route: route("primary-account"), CreatedAt: at(0), StartedAt: ptr(at(1))}}}
	in := input(88, at(60), "stage_run.ended", contract.EventPayloadStageRunEnded{State: "failed", RunningS: 59,
		Invocations: []contract.Invocation{}, Failure: &contract.EventPayloadStageRunEndedFailure{Class: "auth", Signature: contract.SHA256(strings.Repeat("a", 64)),
			ValidatorErrors: []contract.EventPayloadStageRunEndedFailureValidatorErrorsElem{}}})
	in.Event.TaskID, in.Event.StageRunID = ptr(id(1)), ptr(id(2))
	in.Event.CausationID, in.Event.CausationKind, in.Event.CausationAttempt = ptr(id(3)), ptr(contract.EventRecordCausationKindCommand), ptr(1)
	return in, applyTask(t, state, in, env)
}

// A task's end builds one task_ended per sink that takes it, about the state
// change that ended it, each with its own command and notification ids drawn
// from the shared cursor in sink order; a task that does not notify on its
// end, a sink that does not take the template, or no sink builds none, and a
// state change that ends nothing never builds one.
func TestTaskEndNotifiesEachSinkThatTakesIt(t *testing.T) {
	in, out, taskID := cancelBlocked(t)
	ended := derivedOf(t, out, contract.EventKindTaskStateChanged, "cancelled")

	source := &ids{60000}
	cmds := notifyRoutes(t, in, out.Derived, notify.Routes{Sinks: twoSinks, NotifyOnEnd: true}, source)
	equal(t, "task_ended commands", len(cmds), 2)
	for i, c := range cmds {
		requireCommandEnvelope(t, c, in.Event)
		p := sendPayload(t, c)
		equal(t, "template", p.Template, contract.NotificationTemplate("task_ended"))
		equal(t, "about", p.AboutEventID, ended)
		requireSink(t, p, twoSinks[i])
		equal(t, "first send", p.FailedSends, 0)
		equal(t, "task", *c.TaskID, taskID)
		equal(t, "command id", c.ID, id(60001+2*i))
		equal(t, "notification id", p.NotificationID, id(60002+2*i))
	}

	for name, r := range map[string]notify.Routes{
		"off for the task": {Sinks: twoSinks},
		"no sink":          {NotifyOnEnd: true},
		"no sink takes it": {Sinks: []notify.Sink{{Kind: contract.NotificationSinkAgent, Target: "agent", Templates: []contract.NotificationTemplate{"gate_opened"}}}, NotifyOnEnd: true},
	} {
		source := &ids{60000}
		if cmds := notifyRoutes(t, in, out.Derived, r, source); len(cmds) != 0 || source.n != 60000 {
			t.Errorf("%s: %d commands, cursor at %d", name, len(cmds), source.n)
		}
	}
	only := notifyRoutes(t, in, out.Derived, notify.Routes{NotifyOnEnd: true, Sinks: []notify.Sink{
		{Kind: contract.NotificationSinkChat, Target: "faro-gates", Templates: []contract.NotificationTemplate{"gate_opened"}},
		{Kind: contract.NotificationSinkAgent, Target: "agent", Templates: []contract.NotificationTemplate{"task_ended"}},
	}}, &ids{60000})
	equal(t, "filtered sinks", len(only), 1)
	requireSink(t, sendPayload(t, only[0]), notify.Sink{Kind: contract.NotificationSinkAgent, Target: "agent"})

	t.Run("done", func(t *testing.T) {
		done := example[contract.EventRecord](t, "event.task-state-changed")
		end := example[contract.EventRecord](t, "event.stage-run-ended-succeeded")
		end.TaskID = done.TaskID
		cmds := notify.For(end, []contract.EventRecord{done}, notify.Routes{Sinks: twoSinks, NotifyOnEnd: true}, (&ids{60000}).Next)
		equal(t, "task_ended commands", len(cmds), 2)
		for i, c := range cmds {
			p := sendPayload(t, c)
			equal(t, "template", p.Template, contract.NotificationTemplate("task_ended"))
			equal(t, "about", p.AboutEventID, done.ID)
			requireSink(t, p, twoSinks[i])
		}
	})

	t.Run("blocked is no end", func(t *testing.T) {
		in, out := failRunning(t)
		opened := derivedOf(t, out, contract.EventKindGateOpened, "")
		cmds := notifyRoutes(t, in, out.Derived, notify.Routes{Sinks: twoSinks, NotifyOnEnd: true}, &ids{60000})
		equal(t, "gate notifications", len(cmds), 2)
		for i, c := range cmds {
			p := sendPayload(t, c)
			equal(t, "template", p.Template, contract.NotificationTemplateGateOpened)
			equal(t, "about", p.AboutEventID, opened)
			requireSink(t, p, twoSinks[i])
		}
	})
}

// notify.Sinks lists the chat sink, when notify.target is set, then the
// agent sink with its template filter, each naming its kind; a config without
// an agent sink keeps its one chat sink, and an agent sink alone is a sink of
// its own. A gate the agent sink does not take reaches no sink: the chat takes
// none (task 15686).
func TestSinksFollowTheConfiguredTemplates(t *testing.T) {
	cfg := snapshot(t).Config
	cfg.Notify.Target = ptr("faro-gates")
	chatOnly := notify.Sinks(cfg.Notify)
	equal(t, "chat only", len(chatOnly), 1)
	equal(t, "chat kind", chatOnly[0].Kind, contract.NotificationSinkChat)
	equal(t, "chat target", chatOnly[0].Target, "faro-gates")

	cfg.Notify.Agent = &contract.ConfigNotifyAgent{Target: "agent", URL: "https://hooks.invalid/faro",
		SecretFile: "/run/faro/webhook.secret", Templates: []contract.NotificationTemplate{"task_ended"}}
	sinks := notify.Sinks(cfg.Notify)
	equal(t, "both sinks", len(sinks), 2)
	equal(t, "chat first", sinks[0].Kind, contract.NotificationSinkChat)
	equal(t, "agent second", sinks[1], notify.Sink{Kind: contract.NotificationSinkAgent, Target: "agent", Templates: []contract.NotificationTemplate{"task_ended"}})

	in, out := failRunning(t)
	cmds := notifyRoutes(t, in, out.Derived, notify.Routes{Sinks: sinks, NotifyOnEnd: true}, &ids{60000})
	equal(t, "a gate the agent sink does not take", len(cmds), 0)

	cfg.Notify.Target, cfg.Notify.Discord = nil, nil
	cfg.Notify.Agent.Templates = nil
	equal(t, "agent sink alone", notify.Sinks(cfg.Notify), []notify.Sink{{Kind: contract.NotificationSinkAgent, Target: "agent"}})
	cfg.Notify.Agent = nil
	equal(t, "no sink", len(notify.Sinks(cfg.Notify)), 0)
}

// Task 15686 AC-1. With the chat and an agent sink that takes every template
// configured, a gate opening, a task's end, an imported broker event and a
// halt each build their notification for the agent sink alone: the chat (the
// Discord sink) takes no per-event notification.
func TestTheChatTakesNoPerEventNotification(t *testing.T) {
	cfg := snapshot(t).Config
	cfg.Notify.Target = ptr("faro-gates")
	cfg.Notify.Agent = &contract.ConfigNotifyAgent{Target: "agent", URL: "https://hooks.invalid/faro",
		SecretFile: "/run/faro/webhook.secret"}
	sinks := notify.Sinks(cfg.Notify)
	agentOnly := func(name string, cmds []contract.CommandRecord, template contract.NotificationTemplate) {
		t.Helper()
		equal(t, name+" commands", len(cmds), 1)
		p := sendPayload(t, cmds[0])
		equal(t, name+" template", p.Template, template)
		requireSink(t, p, sinks[1])
	}

	gateIn, gateOut := failRunning(t)
	agentOnly("gate", notifyRoutes(t, gateIn, gateOut.Derived, notify.Routes{Sinks: sinks, NotifyOnEnd: true}, &ids{60000}),
		contract.NotificationTemplateGateOpened)
	endIn, endOut, _ := cancelBlocked(t)
	agentOnly("task end", notifyRoutes(t, endIn, endOut.Derived, notify.Routes{Sinks: sinks, NotifyOnEnd: true}, &ids{60000}),
		contract.NotificationTemplateTaskEnded)
	imported := example[contract.EventRecord](t, "event.broker-event-imported")
	agentOnly("broker event", notify.For(imported, nil, notify.Routes{Sinks: sinks}, (&ids{60000}).Next),
		contract.NotificationTemplateBrokerEvent)
	halt := switchSet(600, at(600), "pause", ptr(2), nil)
	agentOnly("halt", notifyRoutes(t, halt, nil, notify.Routes{Sinks: sinks, HaltStarted: true}, &ids{60000}),
		contract.NotificationTemplateHalt)
}
