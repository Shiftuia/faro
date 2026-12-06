package notify

import (
	"testing"

	"github.com/Shiftuia/faro/contract"
)

func TestForBoundaries(t *testing.T) {
	calls := 0
	nextID := func() contract.UUID {
		calls++
		const hex = "0123456789abcdef"
		buf := []byte("0193a1b2-0000-7000-8000-000000000000")
		n := calls
		for i := len(buf) - 1; i >= len(buf)-12 && n > 0; i-- {
			buf[i] = hex[n&0xf]
			n >>= 4
		}
		return contract.UUID(buf)
	}

	in := contract.EventRecord{
		Schema:  "faro.event.v1",
		ID:      "0193a1b2-0000-7000-8000-000000000100",
		Seq:     10,
		Ts:      "2026-11-26T00:00:00.000000000Z",
		Kind:    contract.EventKindSwitchSet,
		Payload: contract.EventRecordPayload{"cause": "expired"},
	}

	ops := Routes{Sinks: []Sink{{Target: "ops"}}}
	if cmds := For(in, nil, Routes{}, nextID); len(cmds) != 0 || calls != 0 {
		t.Fatalf("no sink must emit nothing and not advance ID cursor: cmds=%+v calls=%d", cmds, calls)
	}
	if cmds := For(in, nil, ops, nil); len(cmds) != 0 {
		t.Fatalf("nil nextID must emit nothing: cmds=%+v", cmds)
	}
	rejected := []contract.EventRecord{{Kind: contract.EventKindEventRejected}}
	if cmds := For(in, rejected, ops, nextID); len(cmds) != 0 || calls != 0 {
		t.Fatalf("rejected input must emit nothing and not advance ID cursor: cmds=%+v calls=%d", cmds, calls)
	}

	cmds := For(in, nil, ops, nextID)
	if len(cmds) != 1 || calls != 2 {
		t.Fatalf("expected 1 command using 2 IDs, got %d cmds, %d calls", len(cmds), calls)
	}
	if cmds[0].StageRunID != nil {
		t.Fatalf("notification command must not carry stage_run_id: %v", *cmds[0].StageRunID)
	}
}

// Only the switch write that moves the halt on or off notifies: the same halt written again is not a
// transition, whatever level the event carries.
func TestForNotifiesOnlyHaltTransitions(t *testing.T) {
	n := 0
	nextID := func() contract.UUID {
		n++
		return contract.UUID("0193a1b2-0000-7000-8000-00000000000" + string(rune('0'+n%10)))
	}
	in := contract.EventRecord{
		Schema: "faro.event.v1", ID: "0193a1b2-0000-7000-8000-000000000100", Seq: 10,
		Ts: "2026-11-26T00:00:00.000000000Z", Kind: contract.EventKindSwitchSet,
		Payload: contract.EventRecordPayload{"kind": "pause", "value": float64(2), "cause": "operator"},
	}
	sinks := []Sink{{Target: "ops"}}
	cases := []struct {
		name   string
		routes Routes
		want   int
	}{
		{"halt written again while on", Routes{Sinks: sinks}, 0},
		{"halt turned on", Routes{Sinks: sinks, HaltStarted: true}, 1},
		{"halt turned off", Routes{Sinks: sinks, HaltEnded: true}, 1},
	}
	for _, c := range cases {
		if got := len(For(in, nil, c.routes, nextID)); got != c.want {
			t.Errorf("%s: %d notifications, want %d", c.name, got, c.want)
		}
	}
}
