//go:build realproc

package step10_test

// `halt_realproc_linux_test.go` (task 1142, same settings): pause 2 stops the running probe; its unit and container
// are gone within `limits.stop_grace_s` (60) plus 15 s, the task is queued at `execute` with one run, and pause 0
// starts a fresh run.

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/livewait"
	"github.com/Shiftuia/faro/contract"
)

// haltMargin bounds what the stop path adds to the stop grace on a quiet host: the writer's
// commit, the stop dispatch and systemd's own bookkeeping.
const haltMargin = 15 * time.Second

// Task 1142 AC-1/AC-3. The production daemon, a real container in its transient unit: pause 2
// stops the running run now (the unit and container are gone within the stop grace plus a
// margin), the run ends stopped with stop_cause halted and no failure, its task is queued at the
// same stage with no other run, and nothing starts while the halt holds; clearing it starts the
// stage again as a fresh run that reaches running in a new container.
func TestRealprocHaltStopsTheRunningContainerAndRequeues(t *testing.T) {
	live := launchProbe(t, "stop")
	began := time.Now()
	live.setPause(t, "step10-halt-on", 2)
	live.awaitNoContainerProcesses(t, liveStopGrace+haltMargin-time.Since(began))
	live.awaitUnitInactive(t, liveStopGrace+haltMargin-time.Since(began))
	if elapsed := time.Since(began); elapsed >= liveStopGrace+haltMargin {
		t.Errorf("the halt stopped the unit after %s, want within %s", elapsed, liveStopGrace+haltMargin)
	}
	record := live.settled(t, contract.StageRunStateStopped)
	if record.StopCause == nil || *record.StopCause != contract.StopCauseHalted || record.FailureClass != nil {
		t.Fatalf("halted run ended stop_cause %v failure %v, want halted and no failure", record.StopCause, record.FailureClass)
	}
	live.awaitContainerRemoved(t)

	// Requeued at its stage, the stopped run its only run, held by the halt: the queue read is
	// the evaluation that schedules, so a halted wait there is a withheld claim.
	for range 2 {
		detail := live.detail(t)
		if detail.Task.State != contract.TaskStateQueued || detail.Task.CurrentStage == nil || *detail.Task.CurrentStage != "execute" {
			t.Fatalf("halted task is %s at %v, want queued at execute", detail.Task.State, detail.Task.CurrentStage)
		}
		if len(detail.StageRuns) != 1 {
			t.Fatalf("halted task has %d runs, want only the stopped one", len(detail.StageRuns))
		}
		if len(detail.Waits) == 0 || detail.Waits[0].Kind != contract.WaitKindHalted {
			t.Fatalf("halted task waits %+v, want halted first", detail.Waits)
		}
	}

	live.setPause(t, "step10-halt-off", 0)
	first := live.run
	livewait.Until(t, "the stage's fresh run running with a held reservation", func() bool {
		for _, run := range live.detail(t).StageRuns {
			if run.ID == first || run.Stage != "execute" {
				continue
			}
			if run.State == contract.StageRunStateFailed {
				t.Fatalf("the resumed run failed: class=%s", optional(run.FailureClass))
			}
			if run.State == contract.StageRunStateRunning && run.Capacity != nil && run.Capacity.Status == contract.BrokerStatusHeld {
				if run.Route != nil && run.Route.Source == contract.RouteSourceResume {
					t.Fatalf("the resumed run resumes the halted session: %+v", run.Route)
				}
				live.run = run.ID
				return live.readReport(t)
			}
		}
		return false
	})
	live.observePlacement(t)
}

func (l liveRun) setPause(t *testing.T, key string, value int) {
	t.Helper()
	var accepted json.RawMessage
	l.fixture.request(t, http.MethodPost, "/v1/switches", contract.SwitchRequest{Schema: "faro.switch-set.v1",
		IdempotencyKey: contract.IdempotencyKey(key), Kind: contract.SwitchKindPause, Value: &value,
		Reason: "realproc emergency stop"}, http.StatusOK, &accepted)
}

// awaitUnitInactive waits for the run's transient unit to be inactive or gone (systemd reports a
// unit it no longer knows as inactive).
func (l liveRun) awaitUnitInactive(t *testing.T, within time.Duration) {
	t.Helper()
	unit := "faro-R" + runName(l.run)[len("faro-"):] + ".service"
	var state string
	gone := livewait.Poll(t.Context(), within, func() bool {
		state = commandOutput(t, "systemctl", "--user", "show", "--property=ActiveState", "--value", unit)
		return state == "inactive" || state == "failed"
	})
	if !gone {
		t.Fatalf("unit %s still %s after %s", unit, state, within)
	}
}
