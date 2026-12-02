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
