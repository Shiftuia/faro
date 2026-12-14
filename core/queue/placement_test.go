package queue

import (
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// Every case here has a placeable node whose totals fit the need, so the host is tried now; a check no node could take
// is admitted without placement, pinned through Evaluate (acceptance/step4).
func TestPlaceTakesTheFirstFittingNodeThenTheHostNowElseNothing(t *testing.T) {
	nodes := []NodeLoad{
		{ID: "full", CPUTokens: 8, MemMiB: 18432, UsedCPU: 6, UsedMem: 4096, Placeable: true},
		{ID: "down", CPUTokens: 8, MemMiB: 18432},
		{ID: "mini", CPUTokens: 8, MemMiB: 18432, UsedCPU: 2, UsedMem: 4096, Placeable: true},
	}
	for _, tc := range []struct {
		name     string
		need     Need
		nodes    []NodeLoad
		hostBusy bool
		where    contract.Key
		ok       bool
	}{
		{"skips a full and an unplaceable node", Need{4, 4096}, nodes, true, "mini", true},
		{"the first that fits, not the emptiest", Need{2, 4096}, nodes, true, "full", true},
		{"memory alone can refuse a node", Need{4, 16384}, nodes, true, "host", false},
		{"the host while it is free", Need{7, 4096}, nodes, false, "host", true},
		{"nowhere when the host is busy too", Need{7, 4096}, nodes, true, "host", false},
	} {
		where, ok := Place(tc.need, tc.nodes, tc.hostBusy)
		if where != tc.where || ok != tc.ok {
			t.Errorf("%s: placed %q ok=%v, want %q ok=%v", tc.name, where, ok, tc.where, tc.ok)
		}
	}
}
