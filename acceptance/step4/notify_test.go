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

// Present the appended input and its actual derived events as contract records.
func notifications(t *testing.T, in task.Input, derived []task.Derived, cfg contract.Config, source *ids) []contract.CommandRecord {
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
	return notify.For(record(in.Event, in.Payload), events, cfg.Notify.Discord.DefaultTarget, source.Next)
}

func requireNotification(t *testing.T, cmds []contract.CommandRecord, template contract.NotificationTemplate, about contract.UUID, cfg contract.Config) contract.CommandPayloadSendNotification {
	t.Helper()
	equal(t, "notification count", len(cmds), 1)
	equal(t, "notification command", cmds[0].Kind, contract.CommandKindSendNotification)
	wire, err := decode.Decode("faro/command.v1#/$defs/payload/send_notification", []byte(encoded(t, cmds[0].Payload)))
	if err != nil {
		t.Fatal(err)
	}
	n := *wire.(*contract.CommandPayloadSendNotification)
	equal(t, "notification template", n.Template, template)
	equal(t, "event to render", n.AboutEventID, about)
	equal(t, "notification target", n.Target, cfg.Notify.Discord.DefaultTarget)
	return n
}

// AC-12 / FR-68 / FR-81. Clear just the addressed open alert.
func TestFR68AlertLifecycle(t *testing.T) {
	cfg := snapshot(t).Config
	cfg.Notify.Discord.DefaultTarget = "ops"
	other := contract.EventPayloadAlertRaised{AlertID: id(2), Kind: "disk_low", Severity: "warning", Subject: "data"}
	state := ops.State{Alerts: map[contract.UUID]contract.EventPayloadAlertRaised{other.AlertID: other}}
	alert := contract.EventPayloadAlertRaised{AlertID: id(1), Kind: "hostres_unreachable", Severity: "alert", Subject: "hostres"}
	for _, in := range []task.Input{
		input(500, at(50), "alert.raised", alert),
		input(501, at(51), "alert.cleared", contract.EventPayloadAlertCleared{AlertID: alert.AlertID}),
	} {
		source := &ids{50000 + int(in.Event.Seq)*10}
		out := applyOps(t, state, in, cfg, source)
		requireAccepted(t, out)
		requireNotification(t, notifications(t, in, out.Derived, cfg, source), "alert", in.Event.ID, cfg)
		got, open := out.State.Alerts[alert.AlertID]
		equal(t, "open after "+string(in.Event.Kind), open, in.Event.Kind == "alert.raised")
		if open {
			equal(t, "raised alert", got, alert)
		}
		equal(t, "other alert", out.State.Alerts[other.AlertID], other)
		if in.Event.Kind == "alert.cleared" {
			delete(out.State.Alerts, other.AlertID)
			equal(t, "input after editing returned alerts", state.Alerts[other.AlertID], other)
		}
		state = out.State
	}
}

// AC-12 / FR-27 / FR-68. Replaying the input gives notify.For the real
// gate.opened event and the ID cursor already advanced by task.Apply.
func TestFR27GateNotificationReplay(t *testing.T) {
	s := snapshot(t)
	state, env := researchTask(t, s, id(1), "running", "execute")
	state.Runs = []task.Run{{Record: contract.StageRunRecord{ID: id(2), TaskID: id(1), Stage: "execute", Kind: "execute",
		State: "running", Attempt: 1, Role: ptr(contract.Key("dev")), Route: route("claude-max"), CreatedAt: at(0), StartedAt: ptr(at(1))}}}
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
		n := requireNotification(t, cmds, "gate_opened", opened, s.Config)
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
