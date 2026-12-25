package notify

import (
	"slices"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

func TestActionGateReachesChatAndAgentWhileOtherGatesReachAgentOnly(t *testing.T) {
	chatTarget := "faro-gates"
	sinks := Sinks(contract.ConfigNotify{
		Target: &chatTarget,
		Agent:  &contract.ConfigNotifyAgent{Target: "agent", URL: "https://hooks.invalid/faro", SecretFile: "/run/faro/secret"},
	})
	if len(sinks) != 2 {
		t.Fatalf("sinks = %d, want 2 (chat and agent)", len(sinks))
	}

	taskID := contract.UUID("0193a1b2-2000-7000-8000-000000000001")
	in := contract.EventRecord{
		Schema: "faro.event.v1",
		ID:     "0193a1b2-2000-7000-8000-000000000010",
		Seq:    10,
		Ts:     "2026-12-25T10:00:00.000000000Z",
		Kind:   contract.EventKindTaskSubmitted,
		TaskID: &taskID,
	}
	nextID := func() func() contract.UUID {
		n := 0
		return func() contract.UUID {
			n++
			const hex = "0123456789abcdef"
			buf := []byte("0193a1b2-2000-7000-8000-000000000000")
			v := n
			for i := len(buf) - 1; i >= len(buf)-12 && v > 0; i-- {
				buf[i] = hex[v&0xf]
				v >>= 4
			}
			return contract.UUID(buf)
		}
	}

	for _, tc := range []struct {
		kind      contract.GateKind
		wantSinks []string
	}{
		{contract.GateKindAction, []string{"chat", "agent"}},
		{contract.GateKindDecision, []string{"agent"}},
		{contract.GateKindFailure, []string{"agent"}},
	} {
		t.Run(string(tc.kind), func(t *testing.T) {
			derived := []contract.EventRecord{{
				Schema:  "faro.event.v1",
				ID:      "0193a1b2-2000-7000-8000-000000000020",
				Seq:     11,
				Ts:      in.Ts,
				Kind:    contract.EventKindGateOpened,
				TaskID:  &taskID,
				Payload: contract.EventRecordPayload{"gate_id": "0193a1b2-2000-7000-8000-000000000030", "kind": string(tc.kind)},
			}}
			cmds := For(in, derived, Routes{Sinks: sinks}, nextID())
			var got []string
			for _, c := range cmds {
				s, _ := c.Payload["sink"].(string)
				got = append(got, s)
			}
			if !slices.Equal(got, tc.wantSinks) {
				t.Fatalf("gate %s routed to sinks %v, want %v", tc.kind, got, tc.wantSinks)
			}
		})
	}

	t.Run("discuss emits no notification", func(t *testing.T) {
		ans := contract.EventRecord{
			Schema: "faro.event.v1",
			ID:     "0193a1b2-2000-7000-8000-000000000040",
			Seq:    12,
			Ts:     "2026-12-25T10:05:00.000000000Z",
			Kind:   contract.EventKindGateAnswered,
			TaskID: &taskID,
		}
		if cmds := For(ans, nil, Routes{Sinks: sinks}, nextID()); len(cmds) != 0 {
			t.Fatalf("discuss emitted %d notifications, want 0", len(cmds))
		}
	})

	t.Run("AnswerCommand adds reason placeholder for NeedsReason option", func(t *testing.T) {
		const gid = "0193a1b2-2000-7000-8000-000000000030"
		if got, want := AnswerCommand(contract.GateKindAction, gid, "discuss"), "faro gate answer "+gid+" discuss --reason <note>"; got != want {
			t.Errorf("discuss command = %q, want %q", got, want)
		}
		if got, want := AnswerCommand(contract.GateKindAction, gid, "done"), "faro gate answer "+gid+" done"; got != want {
			t.Errorf("done command = %q, want %q", got, want)
		}
		if got, want := AnswerCommand(contract.GateKindAction, gid, "cancel"), "faro gate answer "+gid+" cancel"; got != want {
			t.Errorf("cancel command = %q, want %q", got, want)
		}
	})
}
