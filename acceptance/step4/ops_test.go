package step4_test

import (
	"fmt"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
	"github.com/Shiftuia/faro/core/ops"
	"github.com/Shiftuia/faro/core/queue"
	"github.com/Shiftuia/faro/core/task"
)

func finished(t *testing.T, seq int, commandID contract.UUID, kind contract.MaintenanceKind, ok bool) task.Input {
	t.Helper()
	p := contract.EventPayloadCommandFinished{CommandID: commandID, Kind: "run_maintenance", Ok: ok}
	if ok {
		result := contract.MaintenanceResult{Kind: kind}
		if kind == "gc" {
			result.GC = &contract.MaintenanceResultGC{BytesFreed: 42}
		} else {
			result.Backup = &contract.MaintenanceResultBackup{Path: "/backups/faro.db", Bytes: 1024, EventCount: 20, IntegrityOk: true}
		}
		p.Result = result
	} else {
		p.Error = &contract.EventPayloadCommandFinishedError{Code: "internal"}
	}
	return completionInput(t, seq, p)
}

func completionInput(t *testing.T, seq int, p contract.EventPayloadCommandFinished) task.Input {
	t.Helper()
	// Match the nested result representation returned to the writer on replay.
	wire, err := decode.Decode("faro/event.v1#/$defs/payload/command_finished", []byte(encoded(t, p)))
	if err != nil {
		t.Fatal(err)
	}
	in := input(seq, at(713), "command.finished", *wire.(*contract.EventPayloadCommandFinished))
	in.Event.CausationID, in.Event.CausationKind, in.Event.CausationAttempt = &p.CommandID, ptr(contract.EventRecordCausationKindCommand), ptr(1)
	return in
}

// AC-7 / H-6 / D-118. The writer supplies the payload of the completed
// command. A failed finish has no result from which to infer the kind.
func TestH6ScheduledMaintenanceCadence(t *testing.T) {
	cfg := snapshot(t).Config
	for _, kind := range []contract.MaintenanceKind{"gc", "backup"} {
		for _, ok := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/ok=%t", kind, ok), func(t *testing.T) {
				periodic := contract.CommandPayloadRunMaintenance{Kind: kind, Trigger: "schedule"}
				trigger := contract.CommandPayloadRunMaintenanceTriggerOperator
				if kind == "backup" {
					trigger = "pre_migration"
				}
				adHoc := contract.CommandPayloadRunMaintenance{Kind: kind, Trigger: trigger}
				out, err := ops.Apply(ops.State{}, finished(t, 301, id(2), kind, ok), &adHoc, cfg, &ids{40000})
				if err != nil {
					t.Fatal(err)
				}
				requireAccepted(t, out)
				for _, c := range out.Commands {
					if c.Record.Kind == "run_maintenance" {
						t.Fatalf("%s completion emitted %+v", trigger, c)
					}
				}
				in := finished(t, 302, id(1), kind, ok)
				out, err = ops.Apply(out.State, in, &periodic, cfg, &ids{41000})
				if err != nil {
					t.Fatal(err)
				}
				requireAccepted(t, out)
				var successors []task.Command
				for _, c := range out.Commands {
					if c.Record.Kind == "run_maintenance" {
						successors = append(successors, c)
					}
				}
				equal(t, "scheduled successors", len(successors), 1)
				c := successors[0]
				equal(t, "successor payload", c.Payload, periodic)
				interval := cfg.Maintenance.GCEveryS
				if kind == "backup" {
					interval = cfg.Maintenance.BackupEveryS
				}
				equal(t, "next due from finish ts", c.Record.NotBefore, ptr(at(713+interval)))
				requireCommandEnvelope(t, c.Record, in.Event)
			})
		}
	}
	t.Run("send_notification", func(t *testing.T) {
		in := completionInput(t, 303, contract.EventPayloadCommandFinished{
			CommandID: id(3), Kind: "send_notification", Ok: true,
			Result: contract.NotificationResult{Adapter: "discord", MessageRef: ptr("message-3")},
		})
		out := applyOps(t, ops.State{}, in, cfg, &ids{41000})
		requireAccepted(t, out)
		equal(t, "commands after notification completion", len(out.Commands), 0)
	})
}

// AC-8 / D-107 / H-4. Exercise the actual writes, including a NUL after a
// valid prefix (SQLite length alone cannot detect it).
func TestD107OpsText(t *testing.T) {
	cfg := snapshot(t).Config
	for _, field := range []string{"switch.reason", "alert.subject"} {
		for _, tc := range []struct {
			name, text string
			valid      bool
		}{
			{"unicode", "В работе · 🛠", true}, {"leading NUL", "\x00hidden", false},
			{"embedded NUL", "visible\x00hidden", false}, {"C0", "job\x1b[2J", false},
			{"DEL", "repo\x7f", false}, {"C1", "repo\u0085name", false},
		} {
			t.Run(field+"/"+tc.name, func(t *testing.T) {
				in := switchSet(300, at(0), "pause", ptr(1), nil)
				if field == "switch.reason" {
					p := in.Payload.(contract.EventPayloadSwitchSet)
					p.Reason = contract.ReasonText(tc.text)
					in.Payload = p
				} else {
					in = input(300, at(0), "alert.raised", contract.EventPayloadAlertRaised{
						AlertID: id(8), Kind: "hostres_unreachable", Severity: "alert", Subject: tc.text})
				}
				s := ops.State{}
				out, err := ops.Apply(s, in, nil, cfg, &ids{30000})
				if !tc.valid {
					requireSchemaInvalid(t, s, out, err)
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				requireAccepted(t, out)
				if field == "switch.reason" {
					equal(t, "switch rows", len(out.State.Switches), 1)
					equal(t, "accepted switch ID", out.State.Switches[0].ID, in.Payload.(contract.EventPayloadSwitchSet).SwitchID)
				} else {
					equal(t, "stored subject", out.State.Alerts[id(8)].Subject, tc.text)
				}
			})
		}
	}
}

func expiry(t *testing.T, s queue.Snapshot, seq, predecessor int, kind contract.SwitchKind, value *int) task.Input {
	t.Helper()
	d, _ := evaluate(t, s)
	if d == nil || d.Event.Kind != "switch.set" || d.Event.Actor.Kind != "system" {
		t.Fatalf("want system expiry, got %+v", d)
	}
	p := d.Payload.(contract.EventPayloadSwitchSet)
	equal(t, "expired row seq", p.ExpiresSetSeq, ptr(contract.Seq(predecessor)))
	equal(t, "expiry cause", p.Cause, contract.EventPayloadSwitchSetCauseExpired)
	equal(t, "expiry kind", p.Kind, kind)
	equal(t, "restore switch default", p.Value, value)
	// Supply only writer-assigned identity and time, preserving the proposed fence.
	in := *d
	in.Event.ID, in.Event.Seq, in.Event.Ts = id(10000+seq), contract.Seq(seq), s.Now
	p.SwitchID = id(20000 + seq)
	in.Payload = p
	return in
}

func requireRejectedExpiry(t *testing.T, state ops.State, stale task.Input, cfg contract.Config) ops.State {
	t.Helper()
	source := &ids{40000}
	out := applyOps(t, state, stale, cfg, source)
	equal(t, "replacement retained", out.State, state)
	equal(t, "stale derived events", len(out.Derived), 1)
	rejection := out.Derived[0]
	equal(t, "stale input event", rejection.Event.Kind, contract.EventKindEventRejected)
	p := rejection.Payload.(contract.EventPayloadEventRejected)
	equal(t, "rejected kind", p.RejectedKind, "switch.set")
	equal(t, "expiry rejection reason", p.ReasonCode, contract.RejectReasonInvalidTransition)
	equal(t, "stale commands", len(out.Commands), 0)
	equal(t, "stale expiry notifications", len(notifications(t, stale, out.Derived, cfg, source)), 0)
	return out.State
}

// AC-9 / R-11 / V-7 / D-113. Actually apply A's stale expiry to B's state.
func TestR11StaleSwitchExpiry(t *testing.T) {
	s := snapshot(t)
	const ten, eleven = 10 * 3600, 11 * 3600
	setSwitch(t, &s, switchSet(512, at(0), "pause", ptr(1), ptr(at(ten))))
	s.Now = at(ten)
	stale := expiry(t, s, 515, 512, "pause", ptr(0))
	setSwitch(t, &s, switchSet(514, s.Now, "pause", ptr(1), ptr(at(eleven))))
	state := ops.State{Switches: s.Switches}
	state = requireRejectedExpiry(t, state, stale, s.Config)
	s.Switches = state.Switches
	s.Queued = []queue.Task{candidate(1, 1, "p2")}
	d, waits := evaluate(t, s)
	if d != nil {
		t.Fatalf("replacement expired early: %+v", d)
	}
	w := waitFor(t, waits, id(1), "paused")
	equal(t, "replacement active until eleven", w.Until, ptr(at(eleven)))

	s.Queued = nil
	s.Now = at(eleven)
	// Even when B itself is due, a delayed proposal naming A cannot expire B.
	delayed := stale
	delayed.Event.Ts, delayed.Event.Seq, delayed.Event.ID = s.Now, 519, id(10519)
	delayedPayload := delayed.Payload.(contract.EventPayloadSwitchSet)
	delayedPayload.SwitchID = id(20519)
	delayed.Payload = delayedPayload
	fresh := expiry(t, s, 521, 514, "pause", ptr(0))
	// B is still active. Its own seq passes the identity fence, but its
	// deadline has not elapsed at this input timestamp.
	early := fresh
	early.Event.ID, early.Event.Seq, early.Event.Ts = id(10517), 517, "2026-11-26T10:59:59.999999999Z"
	earlyPayload := early.Payload.(contract.EventPayloadSwitchSet)
	earlyPayload.SwitchID = id(20517)
	early.Payload = earlyPayload
	state = requireRejectedExpiry(t, state, early, s.Config)
	state = requireRejectedExpiry(t, state, delayed, s.Config)
	source := &ids{41000}
	out := applyOps(t, state, fresh, s.Config, source)
	requireAccepted(t, out)
	equal(t, "ops expiry commands", len(out.Commands), 0)
	cmds := notifications(t, fresh, out.Derived, s.Config, source)
	requireNotification(t, cmds, fresh.Event, "switch_expired", fresh.Event.ID, s.Config.Notify.Discord.DefaultTarget)
	s.Switches = out.State.Switches
	s.Queued = []queue.Task{candidate(1, 1, "p2")}
	d, waits = evaluate(t, s)
	decision(t, d, waits, "task.claimed", id(1), nil)
}

// A valid operator input with a newer writer sequence must still respect the
// active row's creation time.
func TestSwitchReplacementCannotPredateCreation(t *testing.T) {
	s := snapshot(t)
	created := contract.Timestamp("2026-11-26T10:01:00.000000000Z")
	setSwitch(t, &s, switchSet(512, created, "pause", ptr(1), nil))
	state := ops.State{Switches: s.Switches}

	t.Run("one nanosecond early", func(t *testing.T) {
		in := switchSet(513, "2026-11-26T10:00:59.999999999Z", "pause", ptr(0), nil)
		before := encoded(t, state)
		out := applyOps(t, state, in, s.Config, &ids{40000})
		equal(t, "switch state on rejection", encoded(t, out.State), before)
		equal(t, "commands on rejection", len(out.Commands), 0)
		equal(t, "derived events", len(out.Derived), 1)
		rejection := out.Derived[0]
		equal(t, "derived event kind", rejection.Event.Kind, contract.EventKindEventRejected)
		equal(t, "causing input", rejection.Event.CausationID, &in.Event.ID)
		p := rejection.Payload.(contract.EventPayloadEventRejected)
		equal(t, "rejected kind", p.RejectedKind, "switch.set")
		equal(t, "rejection reason", p.ReasonCode, contract.RejectReasonInvalidTransition)
		*out.State.Switches[0].Value = 0
		equal(t, "input state after editing rejected output", encoded(t, state), before)
	})

	t.Run("exact creation time", func(t *testing.T) {
		in := switchSet(513, created, "pause", ptr(0), nil)
		out := applyOps(t, state, in, s.Config, &ids{40000})
		requireAccepted(t, out)
		equal(t, "switch rows after replacement", len(out.State.Switches), 2)
		equal(t, "old switch superseded at", out.State.Switches[0].SupersededAt, &created)
		replacement := out.State.Switches[1]
		equal(t, "new switch created at", replacement.CreatedAt, created)
		equal(t, "new switch remains active", replacement.SupersededAt, (*contract.Timestamp)(nil))
		equal(t, "new pause value", replacement.Value, ptr(0))
	})
}
