package step8_test

import (
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/brokertest"
	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
)

// Task 105467: a run's wall budget bounds what its agent runs, from the grant on. The broker holds the grant for
// grantWait, three whole budgets, so a clock that started any earlier would leave the agent nothing. The wait's own limit
// is grantLimitS, one more budget.
const (
	waitedWallS = 60
	waitedWall  = waitedWallS * time.Second
	grantWait   = 3 * waitedWall
	grantLimitS = 4 * waitedWallS
)

// waitForGrant runs fn on an execute run whose request the broker has kept queued for grantWait: still starting, shown
// as a broker wait, with no unit, no CLI process and no end.
func waitForGrant(t *testing.T, mode string, fn func(*lab, contract.Job)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		b := newLab(t, mode)
		defer b.close()
		b.cfg.Limits.WallBudgetS.S, b.cfg.Limits.WallBudgetS.M, b.cfg.Limits.WallBudgetS.L = waitedWallS, waitedWallS, waitedWallS
		b.cfg.Limits.GrantWaitS = grantLimitS
		if b.server != nil {
			b.server.initial = "queued"
		} else {
			b.fake = brokertest.NewFake(contract.BrokerStatusWaiting)
			b.local = b.fake
		}
		b.boot()
		j := b.start(b.intake("held-grant"), "execute")
		want(t, j.Timeouts.WallS, waitedWallS)
		b.waitForKind(j, contract.WaitKindBrokerWaiting)
		advance(grantWait)
		b.noEnd(j)
		want(t, b.state(j), "starting")
		want(t, b.capacity(j).Capacity.Status, broker.Status(contract.BrokerStatusWaiting))
		b.waitForKind(j, contract.WaitKindBrokerWaiting)
		want(t, b.units.callCounts().starts, 0)
		b.noPayload(j)
		fn(b, j)
	})
}

// grant makes the broker hold the capacity the run waits for.
func (b *lab) grant(j contract.Job) {
	b.t.Helper()
	if b.server != nil {
		b.server.grantQueued()
	} else {
		b.fake.Transition(j.StageRunID, contract.BrokerStatusHeld, "")
	}
	b.started(j, false, true, 1)
}

// endUnfit ends the run's turn, worked long, with a success that carries no result.
func (b *lab) endUnfit(j contract.Job, worked time.Duration) {
	b.t.Helper()
	turn := b.invocation(j)
	want(b.t, turn.input.Wall, 0)
	want(b.t, turn.input.Job.Timeouts.WallS, waitedWallS)
	advance(worked - time.Since(turn.began))
	session := turn.input.Job.Spec.Agent.Session.SessionID
	turn.answer <- worker.InvocationResult{TerminalEvent: true, SessionID: &session,
		Stdout: []byte(stdout), Stderr: []byte(stderr), Usage: processUsage, ModelReported: &reportedModel}
	b.pump()
}

func (b *lab) runningS(j contract.Job) int {
	b.t.Helper()
	return scalar[int](b.t, b.peer, "SELECT running_s FROM stage_runs WHERE id=?", j.StageRunID)
}

// AC-1. The agent of a run that waited longer than its budget still has the whole budget: its unit's backstop is
// above it, and after 50 of its 60 seconds a repair turn gets the 10 left.
func TestWallBudgetExcludesTheWaitForAGrant(t *testing.T) {
	for _, mode := range []string{"fake", "hostres"} {
		t.Run(mode, func(t *testing.T) {
			waitForGrant(t, mode, func(b *lab, j contract.Job) {
				t := b.t
				b.grant(j)
				b.units.mu.Lock()
				backstop := b.units.units[unitName(j)].spec.RuntimeMax
				b.units.mu.Unlock()
				want(t, backstop, waitedWall+time.Duration(j.Timeouts.ExitGraceS+j.Timeouts.StopGraceS)*time.Second)

				b.endUnfit(j, 50*time.Second)
				want(t, b.process.count(), 2)
				want(t, b.invocation(j).input.Wall, 10*time.Second)
				advance(5 * time.Second)
				b.finish(j)
				b.terminal(j, "succeeded", "")
				b.hasResult(j)
				want(t, b.runningS(j), 55)
			})
		})
	}
}

// AC-1. budget_exhausted after a wait means that the agent itself ran its whole budget, and the gate the owner answers
// counts those seconds alone.
func TestBudgetExhaustedAfterAWaitCountsOnlyTheAgentsTime(t *testing.T) {
	waitForGrant(t, "fake", func(b *lab, j contract.Job) {
		t := b.t
		b.grant(j)
		b.endUnfit(j, waitedWall)
		b.terminal(j, "failed", "budget_exhausted")
		want(t, b.process.count(), 1)
		want(t, b.runningS(j), waitedWallS)
		question := scalar[string](t, b.peer, "SELECT question FROM gates WHERE task_id=?", j.TaskID)
		if !strings.Contains(question, "after 60 s of its 60 s budget") {
			t.Fatalf("gate question %q, want the agent's 60 s of its 60 s budget", question)
		}
	})
}

// AC-2. A wait that outlasts limits.grant_wait_s has its own reason: hostres ends the queued request on the limit it
// carries, the run ends capacity_lost on that timeout, having run nothing, and the stage is tried again without asking
// the owner.
func TestALongWaitTheBrokerEndsIsCapacityLostNotBudgetExhausted(t *testing.T) {
	for _, mode := range []string{"fake", "hostres"} {
		t.Run(mode, func(t *testing.T) {
			waitForGrant(t, mode, func(b *lab, j contract.Job) {
				t := b.t
				if b.server != nil {
					advance(grantLimitS*time.Second - grantWait)
				} else {
					b.fake.Transition(j.StageRunID, contract.BrokerStatusLost, contract.BrokerReasonTimeout)
				}
				b.until("capacity loss", func() bool { return b.state(j) == "stopping" })
				b.stopping(j, "capacity_lost")
				want(t, *b.capacity(j).Capacity.Reason, contract.BrokerReasonTimeout)
				stop := b.stop(j)
				b.terminal(j, "failed", "capacity_lost")
				want(t, b.runningS(j), 0)
				want(t, b.units.callCounts().starts, 0)
				b.noPayload(j)
				b.retry(j, stop.ID)
				want(t, scalar[int](t, b.peer, "SELECT count(*) FROM gates WHERE task_id=?", j.TaskID), 0)
			})
		})
	}
}
