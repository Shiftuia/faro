package ops

import (
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/task"
)

type seqIDs int

func (s *seqIDs) Next() contract.UUID {
	*s++
	const hex = "0123456789abcdef"
	buf := []byte("0193a1b2-0000-7000-8000-000000000000")
	n := int(*s)
	for i := len(buf) - 1; i >= len(buf)-12 && n > 0; i-- {
		buf[i] = hex[n&0xf]
		n >>= 4
	}
	return contract.UUID(buf)
}

func testCfg() contract.Config {
	return contract.Config{
		Maintenance: contract.ConfigMaintenance{
			GCEveryS:     3600,
			BackupEveryS: 86400,
		},
	}
}

func TestApplyFailClosedBoundaries(t *testing.T) {
	ts := contract.Timestamp("2026-11-26T00:00:00Z")
	baseEvent := contract.EventRecord{
		Schema: "faro.event.v1",
		ID:     "0193a1b2-0000-7000-8000-000000000001",
		Seq:    1,
		Ts:     ts,
		Actor:  contract.Actor{Kind: contract.ActorKindSystem, ID: "engine"},
	}

	t.Run("nil IDSource", func(t *testing.T) {
		ev := baseEvent
		ev.Kind = contract.EventKindSwitchSet
		if out, err := Apply(State{}, task.Input{Event: ev}, nil, testCfg(), nil); err == nil || len(out.Derived) != 0 {
			t.Fatalf("expected error on nil IDSource, got out=%+v err=%v", out, err)
		}
	})

	t.Run("non-ops event kind", func(t *testing.T) {
		ev := baseEvent
		ev.Kind = contract.EventKindTaskSubmitted
		ids := seqIDs(10)
		if _, err := Apply(State{}, task.Input{Event: ev}, nil, testCfg(), &ids); err == nil {
			t.Fatal("expected error for non-ops event kind")
		}
	})

	t.Run("unknown enum in switch.set", func(t *testing.T) {
		ev := baseEvent
		ev.Kind = contract.EventKindSwitchSet
		ids := seqIDs(10)
		in := task.Input{Event: ev, Payload: contract.EventPayloadSwitchSet{
			SwitchID: "0193a1b2-0000-7000-8000-000000000010",
			Kind:     contract.SwitchKind("bogus"),
			Cause:    contract.EventPayloadSwitchSetCauseOperator,
			Reason:   "bad",
		}}
		if _, err := Apply(State{}, in, nil, testCfg(), &ids); err == nil {
			t.Fatal("expected fail-closed error for unknown switch kind")
		}
	})

	t.Run("timestamp overflow on scheduled maintenance", func(t *testing.T) {
		ev := baseEvent
		ev.Ts = "9999-12-31T23:59:59Z"
		ev.Kind = contract.EventKindCommandFinished
		ids := seqIDs(10)
		in := task.Input{Event: ev, Payload: contract.EventPayloadCommandFinished{
			CommandID: "0193a1b2-0000-7000-8000-000000000020",
			Kind:      contract.EventPayloadCommandFinishedKindRunMaintenance,
			Ok:        true,
			Result:    contract.MaintenanceResult{Kind: contract.MaintenanceKindGC},
		}}
		matched := &contract.CommandPayloadRunMaintenance{
			Kind:    contract.MaintenanceKindGC,
			Trigger: contract.CommandPayloadRunMaintenanceTriggerSchedule,
		}
		if out, err := Apply(State{}, in, matched, testCfg(), &ids); err == nil || len(out.Commands) != 0 {
			t.Fatalf("expected overflow error, got out=%+v err=%v", out, err)
		}
	})

	t.Run("command.finished ok=true with error rejected", func(t *testing.T) {
		ev := baseEvent
		ev.Kind = contract.EventKindCommandFinished
		ids := seqIDs(10)
		in := task.Input{Event: ev, Payload: contract.EventPayloadCommandFinished{
			CommandID: "0193a1b2-0000-7000-8000-000000000021",
			Kind:      contract.EventPayloadCommandFinishedKindSendNotification,
			Ok:        true,
			Error:     &contract.EventPayloadCommandFinishedError{Code: contract.EventPayloadCommandFinishedErrorCodeInternal},
		}}
		out, err := Apply(State{}, in, nil, testCfg(), &ids)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(out.Derived) != 1 || out.Derived[0].Event.Kind != contract.EventKindEventRejected {
			t.Fatalf("expected event.rejected, got %+v", out.Derived)
		}
	})

	t.Run("non-system actor cannot expire switch", func(t *testing.T) {
		ev := baseEvent
		ev.Kind = contract.EventKindSwitchSet
		ev.Actor = contract.Actor{Kind: contract.ActorKindHuman, ID: "maintainer"}
		exp := contract.Timestamp("2026-11-26T00:00:00.000000000Z")
		one := 1
		zero := 0
		s := State{Switches: []Switch{{
			ID:        "0193a1b2-0000-7000-8000-000000000030",
			Kind:      contract.SwitchKindPause,
			Value:     &one,
			SetSeq:    5,
			CreatedAt: "2026-11-25T23:00:00.000000000Z",
			ExpiresAt: &exp,
		}}}
		seq := contract.Seq(5)
		ids := seqIDs(10)
		in := task.Input{Event: ev, Payload: contract.EventPayloadSwitchSet{
			SwitchID:      "0193a1b2-0000-7000-8000-000000000031",
			Kind:          contract.SwitchKindPause,
			Value:         &zero,
			Reason:        "expired",
			Cause:         contract.EventPayloadSwitchSetCauseExpired,
			ExpiresSetSeq: &seq,
		}}
		out, err := Apply(s, in, nil, testCfg(), &ids)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(out.Derived) != 1 || out.Derived[0].Payload.(contract.EventPayloadEventRejected).ReasonCode != contract.RejectReasonNotAllowedActor {
			t.Fatalf("expected not_allowed_actor rejection, got %+v", out.Derived)
		}
	})
}
