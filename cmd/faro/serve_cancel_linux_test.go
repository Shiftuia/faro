//go:build linux

package main

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// A task cancelled during its turn, whose container removal is refused, is
// never settled on an assumed teardown: the payload surfaces the unconfirmed
// removal (exit 1, worker_exec_failed), the daemon keeps retrying the
// container's close without settling the run, and once a removal succeeds the
// run settles stopped with no failure and the task cancelled (run-isolation:
// "The container's end is confirmed, never assumed").
func TestServeSettlesACancelledRunOnlyOnceItsContainerIsGone(t *testing.T) {
	t.Parallel()
	f := newServeFixture(t)
	bin := faroExecutable(t, f.root)
	installFakePodman(t, f.root)
	writeFixtureFile(t, f.path("hold-turn"), nil)
	writeFixtureFile(t, f.path("fail-removal"), nil)
	startFakeBroker(t, f.path("hostres.sock"))
	manager := &fakeUserManager{}
	manager.start = f.launchUnit(t, manager, bin)
	startFixtureBus(t, f.path("bus"), manager)
	f.start(t, bin)
	client := unixClient(t, f.path("api/faro.sock"))
	taskID := cancelDuringTurn(t, f, client)

	var exitCode int32
	eventually(t, "the payload's exit", func() bool {
		manager.mu.Lock()
		defer manager.mu.Unlock()
		exitCode = manager.status
		return manager.state == "failed" || manager.state == "inactive"
	})
	refusals := func() int { return len(strings.Fields(readOptional(f.path("rm-failures")))) }
	atExit := refusals()
	if log := readOptional(f.path("payload.log")); exitCode != 1 || !strings.Contains(log, "worker_exec_failed") {
		t.Errorf("payload with a refused removal exited %d, want 1 with worker_exec_failed:\n%s", exitCode, log)
	}
	// Two refusals after the payload's own: a close the daemon retried, not
	// merely tried once on its way to settling the run.
	eventually(t, "the daemon's retry of the refused container close", func() bool { return refusals() >= atExit+2 })
	if run, _ := executeRun(t, client, taskID); run != nil && (endedRun(run.State) || run.Capacity != nil && run.Capacity.Settled) {
		t.Errorf("daemon ended the run (%s) while its container's removal was still refused", run.State)
	}

	fixtureMust(t, os.Remove(f.path("fail-removal")))
	var run *contract.StageRunRecord
	var task contract.TaskState
	eventually(t, "the run settled once its container is gone", func() bool {
		run, task = executeRun(t, client, taskID)
		return run != nil && run.Capacity != nil && run.Capacity.Settled && endedRun(run.State)
	})
	if run.State != contract.StageRunStateStopped || run.FailureClass != nil || task != contract.TaskStateCancelled {
		t.Errorf("cancelled run settled %s (failure %v), task %s; want stopped with no failure, task cancelled\ndaemon:\n%s",
			run.State, run.FailureClass, task, readOptional(f.path("faro.log")))
	}
}

// cancelDuringTurn submits a research task and cancels it once its payload's
// model turn is running.
func cancelDuringTurn(t *testing.T, f serveFixture, client *http.Client) contract.UUID {
	t.Helper()
	eventually(t, "shipped serve listeners", func() bool {
		status, _, err := apiRequest(t.Context(), client, http.MethodGet, "/v1/health", nil)
		return err == nil && status == http.StatusOK
	})
	spec := contractExample[map[string]any](t, "task-spec.research")
	spec["idempotency_key"], spec["title"] = "serve:cancel-during-turn", "Cancelled research"
	status, raw, err := apiRequest(t.Context(), client, http.MethodPost, "/v1/tasks", fixtureJSON(t, spec))
	fixtureMust(t, err)
	if status != http.StatusCreated {
		t.Fatalf("task intake: HTTP %d %s", status, raw)
	}
	var created struct {
		TaskID contract.UUID `json:"task_id"`
	}
	fixtureMust(t, json.Unmarshal(raw, &created))
	eventually(t, "the payload's model turn", func() bool {
		_, err := os.Stat(f.path("in-turn"))
		return err == nil
	})
	cancel := contract.CancelRequest{
		Schema: "faro.task-cancel.v1", Reason: "cancel during the turn", IdempotencyKey: "serve:cancel-during-turn:cancel",
	}
	status, raw, err = apiRequest(t.Context(), client, http.MethodPost, "/v1/tasks/"+string(created.TaskID)+"/cancel", fixtureJSON(t, cancel))
	fixtureMust(t, err)
	if status != http.StatusOK {
		t.Fatalf("task cancel: HTTP %d %s", status, raw)
	}
	return created.TaskID
}

// executeRun is the task's first execute run, nil before it has one, and the
// task's own state.
func executeRun(t *testing.T, client *http.Client, taskID contract.UUID) (*contract.StageRunRecord, contract.TaskState) {
	t.Helper()
	status, raw, err := apiRequest(t.Context(), client, http.MethodGet, "/v1/tasks/"+string(taskID), nil)
	fixtureMust(t, err)
	if status != http.StatusOK {
		t.Fatalf("GET /v1/tasks/%s: HTTP %d %s", taskID, status, raw)
	}
	var detail contract.TaskDetail
	fixtureMust(t, json.Unmarshal(raw, &detail))
	for i, record := range detail.StageRuns {
		if record.Stage == "execute" && record.Attempt == 1 {
			return &detail.StageRuns[i], detail.Task.State
		}
	}
	return nil, detail.Task.State
}

func endedRun(state contract.StageRunState) bool {
	return state == contract.StageRunStateStopped || state == contract.StageRunStateFailed || state == contract.StageRunStateSucceeded
}
