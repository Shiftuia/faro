package delivertest_test

import (
	"testing"

	"github.com/Shiftuia/faro/worker"
	"github.com/Shiftuia/faro/worker/delivertest"
)

func TestMemoryPassesTheDelivererSuite(t *testing.T) {
	delivertest.Run(t, func(*testing.T) (worker.Deliverer, delivertest.Target) {
		m := delivertest.NewMemory()
		return m, m
	})
}

// A Deliverer shaped like neither the vault nor the in-memory notes branch, one create-only branch per task with
// its own rejection key and no races, passes the same suite: a branch in a local clone or on a forge is one more
// adapter behind the port, not a change to it.
func TestBranchShapedDelivererPassesTheDelivererSuite(t *testing.T) {
	delivertest.Run(t, func(*testing.T) (worker.Deliverer, delivertest.Target) {
		b := delivertest.NewBranch()
		return b, b
	})
}
