package queue

import (
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// A check no node fits now is placed nowhere: it waits for the host in the broker, never in faro.
func TestPlaceTakesTheFirstFittingNodeElseNowhere(t *testing.T) {
	nodes := []NodeLoad{
		{ID: "full", CPUTokens: 8, MemMiB: 18432, UsedCPU: 6, UsedMem: 4096, Placeable: true},
		{ID: "down", CPUTokens: 8, MemMiB: 18432},
		{ID: "mini", CPUTokens: 8, MemMiB: 18432, UsedCPU: 2, UsedMem: 4096, Placeable: true},
	}
	for _, tc := range []struct {
		name  string
		need  Need
		nodes []NodeLoad
		where contract.Key
	}{
		{"skips a full and an unplaceable node", Need{4, 4096}, nodes, "mini"},
		{"the first that fits, not the emptiest", Need{2, 4096}, nodes, "full"},
		{"memory alone can refuse a node", Need{4, 16384}, nodes, ""},
		{"no node holds the whole need", Need{16, 4096}, nodes, ""},
		{"no node at all", Need{1, 1}, nil, ""},
	} {
		if where := Place(tc.need, tc.nodes); where != tc.where {
			t.Errorf("%s: placed %q, want %q", tc.name, where, tc.where)
		}
	}
}
