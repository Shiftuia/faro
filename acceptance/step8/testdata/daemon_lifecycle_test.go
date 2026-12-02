package main_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	faro "github.com/Shiftuia/faro/cmd/faro"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/engine"
	"github.com/Shiftuia/faro/worker"
)

// AC-1, AC-6, G-1a, G-1g. The replacement daemon collects the result
// whether or not the original start reached the writer. The result can
// survive on disk on its own because the payload publishes it first.
func TestDaemonCompositionCollectsResultOnStartup(t *testing.T) {
	for _, mode := range []string{"running", "starting-result-without-exit"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				b, systemd, boot, task := daemonLab(t)
				defer b.close()
				starting := mode == "starting-result-without-exit"
				b.units.setBadProbe(starting)
				boot()
				b.until("hostres event subscriber", func() bool { return b.server.subscriptionCount() > 0 })
				j := daemonJob(b, task, "execute", 1)
				if !starting {
					b.started(j, false, true, 1)
					b.units.setBadProbe(true)
				}
				b.finish(j)
				b.waitInactive(j)
				result := read(t, b.file(j, "result.json"))
				if starting {
					must(t, os.Remove(b.file(j, "exit.json")))
					want(t, b.state(j), "starting")
					want(t, b.countEvent(j, "stage_run.started"), 0)
				} else {
					want(t, b.state(j), "running")
				}
				b.noEnd(j)
				b.shutdown()

				systemd.restart(j, starting)
				b.units.setBeforeStop(func(ctx context.Context, name string) error {
					if name == unitName(j) {
						if b.countEvent(j, "stage_run.ended") == 0 {
							t.Error("StopUnit was called before the pre-crash result was collected")
						}
						<-ctx.Done()
						return ctx.Err()
					}
					return nil
				})
				boot()
				b.until("complete pre-crash result to commit while StopUnit cannot return", func() bool {
					return b.countEvent(j, "stage_run.ended") != 0
				})
				b.terminal(j, "succeeded", "")
				b.hasResult(j)
				b.settled(j, "released")
				b.manifest(j, "succeeded")
				want(t, string(read(t, b.file(j, "result.json"))), string(result))
				want(t, scalar[int](t, b.peer, "SELECT count(*) FROM stage_runs WHERE task_id=? AND stage='execute'", task), 1)
				if !starting {
					b.logs(j)
				}

				delivery := daemonJob(b, task, "deliver", 1)
				b.finish(delivery)
				b.terminal(delivery, "succeeded", "")
				b.settled(delivery, "released")
				want(t, b.server.releaseCount(), 2)
				want(t, b.units.callCounts().starts, 2)
				want(t, b.process.count(), 1)
				want(t, b.deliverer.memory.Writes(), 1)
				want(t, scalar[string](t, b.peer, "SELECT state FROM tasks WHERE id=?", task), "done")
			})
		})
	}
}

// AC-1, G-1d, G-1g. A missing, incomplete, or semantically invalid result
// takes the crash-only path. A stop request alone does not prove quiescence.
// INV-13
func TestDaemonCompositionStopsAndRetriesOnStartup(t *testing.T) {
	for _, mode := range []string{"live-no-result", "live-partial-result", "live-before-started", "prepared-before-submission", "absent", "invalid-result", "result-in-restart-grace"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				b, systemd, boot, task := daemonLab(t)
				defer b.close()
				prepared := mode == "prepared-before-submission"
				beforeStarted := mode == "live-before-started"
				b.units.setBadProbe(beforeStarted)
				if prepared {
					systemd.beforeSubmit = make(chan struct{}, 1)
				}
				boot()
				j := daemonJob(b, task, "execute", 1)
				switch {
				case prepared:
					b.until("prepared grant before systemd submission", func() bool { return len(systemd.beforeSubmit) == 1 })
					want(t, b.units.callCounts().starts, 0)
					want(t, b.capacity(j).Capacity.Status, contract.BrokerStatusHeld)
					b.noPayload(j)
				case beforeStarted:
					b.invocation(j)
				default:
					b.invocation(j)
					b.started(j, false, true, 1)
					b.units.setBadProbe(true)
				}
				if prepared || beforeStarted {
					want(t, b.state(j), "starting")
					want(t, b.countEvent(j, "stage_run.started"), 0)
				}
				workspaceFile := filepath.Join(string(j.Paths.Workspace), "crash-evidence.txt")
				const evidence = "work left by the interrupted run"
				must(t, os.WriteFile(workspaceFile, []byte(evidence), 0600))
				jobFile := read(t, b.file(j, "job.json"))
				switch mode {
				case "live-partial-result":
					must(t, os.WriteFile(b.file(j, "result.json"), []byte(`{"schema":`), 0600))
				case "invalid-result":
					b.invocation(j).answer <- worker.InvocationResult{
						TerminalEvent: true, Result: invalidBlockedResult(t), Usage: processUsage,
					}
					b.waitInactive(j)
					_ = read(t, b.file(j, "result.json"))
				case "absent":
					b.interrupt(j)
					b.waitInactive(j)
					b.units.settle(j, "absent")
				}
				b.noEnd(j)
				live := b.units.live(unitName(j))
				want(t, live, !prepared && mode != "absent" && mode != "invalid-result")
				b.shutdown()

				systemd.restart(j, mode == "live-no-result" || mode == "result-in-restart-grace")
				commits := b.watchCommits(j)
				b.server.setBeforeRelease(func() {
					if got := b.countEvent(j, "stage_run.unit_quiesced"); got != 1 {
						t.Errorf("broker release saw %d committed unit quiescence events, want 1", got)
					}
				})
				boot()
				if live {
					b.until("startup StopUnit for the old run", func() bool { return b.units.stopped(j) })
					time.Sleep(2 * time.Second)
					want(t, b.units.live(unitName(j)), true)
					want(t, b.countEvent(j, "stage_run.unit_quiesced"), 0)
					want(t, b.capacity(j).Capacity.Status, contract.BrokerStatusHeld)
					want(t, b.server.releaseCount(), 0)
					b.noEnd(j)
					want(t, scalar[int](t, b.peer, "SELECT count(*) FROM stage_runs WHERE task_id=?", task), 1)
					if mode == "result-in-restart-grace" {
						b.finish(j)
						b.waitInactive(j)
					} else {
						b.interrupt(j)
					}
				}

				b.terminal(j, "failed", "lost")
				want(t, scalar[string](t, b.peer, `SELECT coalesce(json_extract(payload_json, '$.failure.reason'),
json_extract(payload_json, '$.reason'), json_extract(payload_json, '$.failure.error_code'), '')
FROM events WHERE stage_run_id=? AND kind='stage_run.ended'`, j.StageRunID), "daemon_restart")
				b.quiescencePrecedesEnd(j)
				b.settled(j, "released")
				want(t, b.server.releaseCount(), 1)
				b.server.setBeforeRelease(nil)
				want(t, scalar[bool](t, b.peer, "SELECT result_json IS NULL FROM stage_runs WHERE id=?", j.StageRunID), true)
				commits.require(t, "stage_run.ended", "stage_run.created")
				b.retry(j, "")

				next := daemonJob(b, task, "execute", 2)
				b.invocation(next)
				want(t, next.StageRunID == j.StageRunID, false)
				want(t, next.Paths.RunDir == j.Paths.RunDir, false)
				want(t, next.Paths.Workspace == j.Paths.Workspace, false)
				_, err := os.Stat(filepath.Join(string(next.Paths.Workspace), filepath.Base(workspaceFile)))
				want(t, errors.Is(err, os.ErrNotExist), true)
				want(t, string(read(t, workspaceFile)), evidence)
				want(t, string(read(t, b.file(j, "job.json"))), string(jobFile))
				if mode == "result-in-restart-grace" {
					result := example[contract.EventRecord](t, "event.stage-run-ended-succeeded").Payload["result"]
					equalJSON(t, read(t, b.file(j, "result.json")), encode(t, result))
				}
				starts := 2
				if prepared {
					starts = 1
				}
				want(t, b.units.callCounts().maxLive, 1)
				want(t, b.units.callCounts().starts, starts)
				want(t, b.process.count(), starts)
			})
		})
	}
}

// AC-3, AC-4, G-2c. Cancel commits before the daemon dies and before its
// stop is claimed. Startup dispatches that stop without listing jobs.
func TestDaemonCompositionRestartsAfterCancelCommit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, systemd, boot, task := daemonLab(t)
		defer b.close()
		b.server.initial = "queued"
		boot()
		j := daemonJob(b, task, "execute", 1)
		b.until("queued reservation", func() bool { return b.capacity(j).Capacity != nil })
		want(t, b.attempts(j, "start_job"), 1)
		b.cancel(task)
		b.stopping(j, "cancel")
		want(t, b.attempts(j, "stop_job"), 0)
		stop := scalar[contract.UUID](t, b.peer, "SELECT id FROM outbox WHERE stage_run_id=? AND kind='stop_job'", j.StageRunID)
		b.shutdown()

		systemd.restart(j, true)
		b.checkReleaseAfterQuiescence(j)
		boot()
		b.until("startup stop to complete with job listing unavailable", func() bool {
			return systemd.failedJobLists() != 0 || b.countEvent(j, "stage_run.ended") != 0
		})
		want(t, systemd.failedJobLists(), 0)
		b.cancelled(j, "stopped", "", 1)
		b.quiescencePrecedesEnd(j)
		b.settled(j, "cancelled")
		want(t, b.terminalCommand(j), stop)
		want(t, b.attempts(j, "stop_job"), 1)
		want(t, b.attempts(j, "start_job"), 1)
		want(t, b.commandState(j, "start_job"), "cancelled")
		want(t, b.commandState(j, "stop_job"), "done")
		want(t, b.units.callCounts().starts, 0)
		want(t, b.server.releaseCount(), 1)
		b.noPayload(j)
	})
}

// AC-4, AC-5, L-2. Crash after the loss stop sent SIGTERM. The same stop
// owns the outcome once the replacement daemon confirms inactivity.
func TestDaemonCompositionRestartsAfterSIGTERM(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, systemd, boot, task := daemonLab(t)
		defer b.close()
		boot()
		j := daemonJob(b, task, "execute", 1)
		b.started(j, false, true, 1)
		b.server.endAll("revoked", "operator_revoke")
		b.until("SIGTERM from the old daemon", func() bool { return b.units.stopped(j) })
		b.stopping(j, "capacity_lost")
		want(t, b.attempts(j, "stop_job"), 1)
		stop := scalar[contract.UUID](t, b.peer, "SELECT id FROM outbox WHERE stage_run_id=? AND kind='stop_job'", j.StageRunID)
		want(t, b.units.live(unitName(j)), true)
		b.noEnd(j)
		want(t, scalar[int](t, b.peer, "SELECT count(*) FROM stage_runs WHERE task_id=?", task), 1)
		b.shutdown()
		b.interrupt(j)
		b.waitInactive(j)

		systemd.restart(j, true)
		boot()
		b.terminal(j, "failed", "capacity_lost")
		b.quiescencePrecedesEnd(j)
		b.settled(j, "revoked")
		b.retry(j, stop)
		want(t, systemd.failedJobLists(), 0)
		want(t, b.terminalCommand(j), stop)
		want(t, b.attempts(j, "stop_job"), 2)
		want(t, b.attempts(j, "start_job"), 1)
		want(t, b.commandState(j, "start_job"), "cancelled")
		want(t, b.countEvent(j, "stage_run.started"), 1)
		want(t, b.server.releaseCount(), 0)
		want(t, b.units.callCounts().maxLive, 1)
	})
}

func daemonLab(t *testing.T) (*lab, *restartSystemd, func(), contract.UUID) {
	t.Helper()
	b := newLab(t, "hostres")
	b.pin(shipped.WorkTypes(t))
	b.e = engine.New(b.db, b.cfg, revision, time.Now, nil)
	task := b.intake("production-daemon-entry")
	systemd := &restartSystemd{unitFake: b.units}
	deps := worker.Dependencies{
		Systemd: systemd, Process: b.process, Now: time.Now, Revision: revision, Executable: "faro",
		Deliverers: map[contract.Key]worker.Deliverer{"vault": b.deliverer},
		Instructions: func(context.Context, contract.Job) (string, string, error) {
			return roleText, stageText, nil
		},
	}
	setFixtureCheckout(&deps, func(_ context.Context, j contract.Job, _ repoPins) error {
		return os.MkdirAll(string(j.Paths.Workspace), 0700)
	})
	b.units.execPayload = worker.New(deps).Exec
	boot := func() {
		b.run, b.halt = context.WithCancel(t.Context())
		b.background("production daemon", func(ctx context.Context) error {
			return faro.Step8RunDaemon(ctx, b.db, b.cfg, revision, b.server, deps)
		})
		b.pump()
	}
	return b, systemd, boot, task
}

func daemonJob(b *lab, task contract.UUID, stage string, attempt int) contract.Job {
	b.t.Helper()
	var j contract.Job
	b.until("automatic dispatch of "+stage, func() bool {
		raw := scalar[string](b.t, b.peer, `SELECT coalesce((
SELECT json_extract(o.payload_json,'$.job') FROM outbox o JOIN stage_runs r ON r.id=o.stage_run_id
WHERE r.task_id=? AND r.stage=? AND r.attempt=? AND o.kind='start_job' AND o.attempts>0), '')`, task, stage, attempt)
		if raw == "" {
			return false
		}
		j = parse[contract.Job](b.t, []byte(raw))
		return true
	})
	return j
}

// The replacement can stop the old unit and read its state while job listing
// is unavailable. A fresh launch restores normal job listing for that run.
type restartSystemd struct {
	*unitFake
	original     string
	listDown     bool
	failedLists  int
	beforeSubmit chan struct{}
}

func (s *restartSystemd) restart(j contract.Job, listDown bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.badProbe = false
	s.beforeSubmit = nil
	s.original, s.listDown = unitName(j), listDown
	s.failedLists = 0
}

func (s *restartSystemd) failedJobLists() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.failedLists
}

func (s *restartSystemd) ListJobs(ctx context.Context) ([]worker.UnitJob, error) {
	s.mu.Lock()
	down := s.listDown
	if down {
		s.failedLists++
	}
	s.mu.Unlock()
	if down {
		return nil, errors.New("job listing is unavailable during startup")
	}
	return s.unitFake.ListJobs(ctx)
}

func (s *restartSystemd) StartTransientUnit(ctx context.Context, spec worker.UnitSpec) error {
	s.mu.Lock()
	beforeSubmit := s.beforeSubmit
	duplicate := spec.Name == s.original
	if !duplicate {
		s.listDown = false
	}
	s.mu.Unlock()
	if beforeSubmit != nil {
		beforeSubmit <- struct{}{}
		<-ctx.Done()
		return ctx.Err()
	}
	if duplicate {
		s.t.Errorf("startup resubmitted the old unit %s", spec.Name)
		return errors.New("old unit was submitted again")
	}
	return s.unitFake.StartTransientUnit(ctx, spec)
}
