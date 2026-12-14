package step3_test

import (
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// Task 28726, AC-1: no check request asks to be granted now any more, so there is no decline to tell apart from a
// loss. A starting check's reservation that ends on a wait timeout is a capacity loss like any other: the run stops
// capacity_lost, never not_placed, whatever its placement.
func TestAStartingChecksTimedOutReservationIsACapacityLoss(t *testing.T) {
	for _, placement := range []contract.Key{"", "host", "mini"} {
		t.Run("placement "+string(placement), func(t *testing.T) {
			d := placedDevWorld(t)
			check := toCheck(t, d)
			d.advance(time.Second)
			admitPlaced(t, d, check, placement)
			d.advance(time.Second)
			gen, rev := d.nextRev(check)
			d.accept(d.observed(check, gen, rev, capacityTimedOut))
			d.mustRun(check, contract.StageRunStateStopping, causeLost)
		})
	}
}
