package step4_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
	"github.com/Shiftuia/faro/core/ops"
	"github.com/Shiftuia/faro/core/task"
	"github.com/Shiftuia/faro/notify"
)

// Present the appended input and its actual derived events as contract records,
// routed to one sink named the configured target that takes every template:
// the agent sink, since the chat takes no per-event notification (task 15686).
func notifications(t *testing.T, in task.Input, derived []task.Derived, cfg contract.Config, source *ids) []contract.CommandRecord {
	t.Helper()
	return notifyRoutes(t, in, derived, routesTo(target(cfg)), source)
}

// notifyRoutes runs notify.For over the input and its derived events, as the
// writer appends them, with the given routes.
func notifyRoutes(t *testing.T, in task.Input, derived []task.Derived, r notify.Routes, source *ids) []contract.CommandRecord {
	t.Helper()
	record := func(e contract.EventRecord, p any) contract.EventRecord {
		dec := json.NewDecoder(strings.NewReader(encoded(t, p)))
		dec.UseNumber()
		if err := dec.Decode(&e.Payload); err != nil {
			t.Fatal(err)
		}
		return e
	}
	events := make([]contract.EventRecord, 0, len(derived))
	for i, d := range derived {
		d.Event.Seq = in.Event.Seq + contract.Seq(i+1) // The writer appends derived rows in order.
		events = append(events, record(d.Event, d.Payload))
	}
	return notify.For(record(in.Event, in.Payload), events, r, source.Next)
}

// target is the configured notification target, "" when notifications are off.
func target(cfg contract.Config) string {
	if cfg.Notify.Target == nil {
		return ""
	}
	return *cfg.Notify.Target
}

// routesTo is one agent sink named target taking every template, or no sink
// when target is "".
func routesTo(target string) notify.Routes {
	if target == "" {
		return notify.Routes{}
	}
	return notify.Routes{Sinks: []notify.Sink{{Kind: contract.NotificationSinkAgent, Target: target}}}
}

func requireNotification(t *testing.T, cmds []contract.CommandRecord, in contract.EventRecord, template contract.NotificationTemplate, about contract.UUID, target string) contract.CommandPayloadSendNotification {
	t.Helper()
	equal(t, "notification count", len(cmds), 1)
	requireCommandEnvelope(t, cmds[0], in)
	equal(t, "immediate notification", cmds[0].NotBefore, (*contract.Timestamp)(nil))
	equal(t, "notification command", cmds[0].Kind, contract.CommandKindSendNotification)
	wire, err := decode.Decode("faro/command.v1#/$defs/payload/send_notification", []byte(encoded(t, cmds[0].Payload)))
	if err != nil {
		t.Fatal(err)
	}
	n := *wire.(*contract.CommandPayloadSendNotification)
	// The command names where it goes, never which tool sends it.
	var members map[string]any
	if err := json.Unmarshal([]byte(encoded(t, cmds[0].Payload)), &members); err != nil {
		t.Fatal(err)
	}
	for member := range members {
		switch member {
		case "notification_id", "target", "sink", "template", "about_event_id", "failed_sends":
		default:
			t.Errorf("notification payload carries %q", member)
		}
	}
	equal(t, "first send", n.FailedSends, 0)
	equal(t, "notification template", n.Template, template)
	equal(t, "event to render", n.AboutEventID, about)
	equal(t, "notification target", n.Target, target)
	if n.Sink == nil || *n.Sink != contract.NotificationSinkAgent {
		t.Errorf("an agent notification names sink %v", n.Sink)
	}
	return n
}

// AC-12. The imported event is already a writer record. The same
// otherwise-notifiable input produces no command without a target.
func TestFR68NotificationInputs(t *testing.T) {
	cfg := snapshot(t).Config
	imported := example[contract.EventRecord](t, "event.broker-event-imported")
	for _, target := range []string{target(cfg), ""} {
		cmds := notify.For(imported, nil, routesTo(target), (&ids{50000}).Next)
		if target == "" {
			equal(t, "disabled notifications", len(cmds), 0)
		} else {
			requireNotification(t, cmds, imported, "broker_event", imported.ID, target)
		}
	}
	in := switchSet(490, at(49), "pause", ptr(1), nil)
	source := &ids{50000}
	out := applyOps(t, ops.State{}, in, cfg, source)
	requireAccepted(t, out)
	equal(t, "operator switch notifications", len(notifications(t, in, out.Derived, cfg, source)), 0)
}

// AC-12. Preserve other open alerts on every transition.
func TestFR68AlertLifecycle(t *testing.T) {
	cfg := snapshot(t).Config
	cfg.Notify.Target = ptr("ops")
	other := contract.EventPayloadAlertRaised{AlertID: id(2), Kind: "disk_low", Severity: "warning", Subject: "data"}
	state := ops.State{Alerts: map[contract.UUID]contract.EventPayloadAlertRaised{other.AlertID: other}}
	alert := contract.EventPayloadAlertRaised{AlertID: id(1), Kind: "broker_unreachable", Severity: "alert", Subject: "capacity-service"}
	duplicate := alert
	duplicate.AlertID = id(3)
	clearAlert := contract.EventPayloadAlertCleared{AlertID: alert.AlertID}
	for _, tc := range []struct {
		name   string
		in     task.Input
		accept bool
	}{
		{"raise", input(500, at(50), "alert.raised", alert), true},
		{"duplicate open condition", input(502, at(51), "alert.raised", duplicate), false},
		{"unknown ID", input(504, at(52), "alert.cleared", contract.EventPayloadAlertCleared{AlertID: id(4)}), false},
		{"clear", input(506, at(53), "alert.cleared", clearAlert), true},
		{"already cleared", input(508, at(54), "alert.cleared", clearAlert), false},
		{"condition recurs", input(510, at(55), "alert.raised", duplicate), true},
	} {
		t.Log(tc.name)
		in := tc.in
		source := &ids{50000 + int(in.Event.Seq)*10}
		out := applyOps(t, state, in, cfg, source)
		cmds := notifications(t, in, out.Derived, cfg, source)
		if !tc.accept {
			equal(t, "state on rejection", out.State, state)
			equal(t, "derived events", len(out.Derived), 1)
			equal(t, "rejected event", out.Derived[0].Event.Kind, contract.EventKindEventRejected)
			equal(t, "aggregate commands", len(out.Commands), 0)
			equal(t, "rejection notifications", len(cmds), 0)
			continue
		}
		requireAccepted(t, out)
		requireNotification(t, cmds, in.Event, "alert", in.Event.ID, "ops")
		equal(t, "other alert", out.State.Alerts[other.AlertID], other)
		if in.Event.Kind == "alert.raised" {
			p := in.Payload.(contract.EventPayloadAlertRaised)
			equal(t, "open alerts", len(out.State.Alerts), 2)
			equal(t, "raised alert", out.State.Alerts[p.AlertID], p)
		} else {
			equal(t, "open alerts after clear", len(out.State.Alerts), 1)
			delete(out.State.Alerts, other.AlertID)
			equal(t, "input after editing returned alerts", state.Alerts[other.AlertID], other)
			out.State.Alerts[other.AlertID] = other
		}
		state = out.State
	}
}

// AC-12. Replaying the input gives notify.For the real
// gate.opened event and the ID cursor already advanced by task.Apply.
func TestFR27GateNotificationReplay(t *testing.T) {
	s := snapshot(t)
	state, env := researchTask(t, s, id(1), "running", "execute")
	state.Runs = []task.Run{{Record: contract.StageRunRecord{ID: id(2), TaskID: id(1), Stage: "execute", Kind: "execute",
		State: "running", Attempt: 1, Role: ptr(contract.Key("research")), Route: route("primary-account"), CreatedAt: at(0), StartedAt: ptr(at(1))}}}
	in := input(88, at(60), "stage_run.ended", contract.EventPayloadStageRunEnded{State: "failed", RunningS: 59,
		Invocations: []contract.Invocation{}, Failure: &contract.EventPayloadStageRunEndedFailure{Class: "auth", Signature: contract.SHA256(strings.Repeat("a", 64)),
			ValidatorErrors: []contract.EventPayloadStageRunEndedFailureValidatorErrorsElem{}}})
	in.Event.TaskID, in.Event.StageRunID = ptr(id(1)), ptr(id(2))
	in.Event.CausationID, in.Event.CausationKind, in.Event.CausationAttempt = ptr(id(3)), ptr(contract.EventRecordCausationKindCommand), ptr(1)
	replay := func() string {
		source := &ids{50000}
		out, err := task.Apply(state, in, env, source)
		if err != nil {
			t.Fatal(err)
		}
		var opened contract.UUID
		for _, ev := range out.Derived {
			if ev.Event.Kind == "gate.opened" {
				opened = ev.Event.ID
			}
		}
		if opened == "" {
			t.Fatal("missing derived gate.opened")
		}
		lastAggregateID := source.n
		cmds := notifications(t, in, out.Derived, s.Config, source)
		n := requireNotification(t, cmds, in.Event, "gate_opened", opened, target(s.Config))
		freshIDs := make(map[contract.UUID]bool)
		for i := lastAggregateID + 1; i <= source.n; i++ {
			freshIDs[id(i)] = true
		}
		if !freshIDs[cmds[0].ID] || !freshIDs[n.NotificationID] || cmds[0].ID == n.NotificationID {
			t.Fatalf("notification IDs %s and %s must be distinct and come from the shared cursor after Apply", cmds[0].ID, n.NotificationID)
		}
		return encoded(t, []any{out, cmds})
	}
	equal(t, "replayed aggregate and commands", replay(), replay())
}
