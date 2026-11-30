package step8_test

import (
	"reflect"
	"testing"
)

// K-41. A submitted run needs its fence while a later stop can still race
// its start, but terminal completion must release the map entry and channel.
func TestTerminalRunDropsSubmittedFence(t *testing.T) {
	for _, outcome := range []string{"succeeded", "stopped"} {
		t.Run(outcome, func(t *testing.T) {
			scenario(t, "none", func(b *lab) {
				j := b.start(b.intake("fence-"+outcome), "execute")
				b.started(j, false, true, 1)
				b.invocation(j)
				// This leak is internal. Read the map after the virtual clock has
				// brought the handlers to rest, without adding a production port.
				retained := func() bool {
					b.pump()
					fences := reflect.ValueOf(b.worker).Elem().FieldByName("fences")
					return fences.MapIndex(reflect.ValueOf(j.StageRunID)).IsValid()
				}
				want(t, retained(), true)
				if outcome == "stopped" {
					b.cancel(j.TaskID)
					b.stop(j)
					b.until("stop reached the live unit", func() bool { return b.units.stopped(j) })
					want(t, retained(), true)
					b.interrupt(j)
				} else {
					b.finish(j)
				}
				b.terminal(j, outcome, "")
				b.manifest(j, outcome)
				if retained() {
					t.Fatalf("worker retained the submitted fence for %s run %s after its handler finished", outcome, j.StageRunID)
				}
			})
		})
	}
}
