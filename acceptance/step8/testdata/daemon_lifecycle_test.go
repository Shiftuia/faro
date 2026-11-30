package main_test

import (
	"context"
	"os"
	"testing"
	"testing/synctest"
	"time"

	faro "github.com/Shiftuia/faro/cmd/faro"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/engine"
	"github.com/Shiftuia/faro/worker"
)

// AC-6, AC-4. Only the initial intake is seeded. The real daemon starts
// the manager, schedules, claims, and dispatches both stages. A start sent
// by its dead instance must be reconciled through the replacement.
func TestDaemonCompositionLifecycle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := newLab(t, "hostres")
		defer b.close()
		b.pin(map[string][]byte{"research.json": read(t, "../../config/work-types/research.json")})
		b.e = engine.New(b.db, b.cfg, revision, time.Now, nil)
		task := b.intake("production-daemon-entry")
		delayed := delayFirstSubmission(b)
		deps := worker.Dependencies{
			Systemd: delayed, Process: b.process, Now: time.Now, Revision: revision, Executable: "faro",
			Instructions: func(context.Context, contract.Job) (string, string, error) {
				return roleText, stageText, nil
			},
			Checkout: func(_ context.Context, j contract.Job) error {
				return os.MkdirAll(string(j.Paths.Workspace), 0700)
			},
		}
		b.units.execPayload = worker.New(deps).Exec
		boot := func() {
			b.run, b.halt = context.WithCancel(t.Context())
			b.background("production daemon", func(ctx context.Context) error {
				return faro.Step8RunDaemon(ctx, b.db, b.cfg, revision, b.server, deps)
			})
			b.pump()
		}
		boot()
		b.until("hostres event subscriber", func() bool { return b.server.subscriptionCount() > 0 })
		b.until("submitted unit without fixture dispatch", func() bool { return len(delayed.sent) == 1 })
		run := scalar[contract.UUID](t, b.peer, "SELECT id FROM stage_runs WHERE task_id=? AND stage='execute'", task)
		j := *b.capacity(contract.Job{StageRunID: run}).Job
		counts := b.units.callCounts()
		want(t, counts.starts, 0)
		want(t, b.attempts(j, "start_job"), 1)
		b.noEnd(j)
		b.shutdown()
		subscriptions := b.server.subscriptionCount()
		boot()
		b.until("restarted hostres event subscriber", func() bool { return b.server.subscriptionCount() > subscriptions })
		b.until("daemon probing across restart", func() bool { return len(delayed.probing) == 1 })
		b.noEnd(j)
		want(t, b.attempts(j, "start_job"), 2)
		delayed.publish(b, j, true)
		want(t, b.started(j, true, true, 2).BrokerRef != nil, true)
		if b.units.callCounts().lookups <= counts.lookups {
			t.Fatal("recovery did not check unit state")
		}
		b.finish(j)
		b.terminal(j, "succeeded", "")
		b.hasResult(j)
		b.settled(j, "released")
		b.manifest(j, "succeeded")

		b.until("automatically dispatched delivery", func() bool { return b.process.count() == 2 })
		run = scalar[contract.UUID](t, b.peer, "SELECT id FROM stage_runs WHERE task_id=? AND stage='deliver'", task)
		delivery := *b.capacity(contract.Job{StageRunID: run}).Job
		b.finish(delivery)
		b.terminal(delivery, "succeeded", "")
		b.settled(delivery, "released")
		b.manifest(delivery, "succeeded")
		want(t, b.server.releaseCount(), 2)
		want(t, b.server.leaseCount(), 2)
		want(t, b.units.callCounts().starts, 2)
		want(t, scalar[string](t, b.peer, "SELECT state FROM tasks WHERE id=?", task), "done")
	})
}
