package worker

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// closeTestRuntime is an AgentRuntime whose turn and close are the test's; nil ones end at once without error.
type closeTestRuntime struct {
	run    func(context.Context) (InvocationResult, error)
	close  func() error
	closes int
}

func (r *closeTestRuntime) Run(ctx context.Context, _ Invocation) (InvocationResult, error) {
	if r.run == nil {
		return InvocationResult{}, nil
	}
	return r.run(ctx)
}

func (r *closeTestRuntime) Close(context.Context, contract.Job) error {
	r.closes++
	if r.close == nil {
		return nil
	}
	return r.close()
}

func (*closeTestRuntime) Sweep(context.Context, func(context.Context, contract.UUID) (bool, error)) error {
	return nil
}

// closeTestProcess names the payload's process; no host process runs where the AgentRuntime isolates every turn.
type closeTestProcess struct{}

func (closeTestProcess) Identity() (contract.EventPayloadStageRunStartedProcess, error) {
	return contract.EventPayloadStageRunStartedProcess{Pid: 42, PidStartTime: 1, BootID: "boot-fixture"}, nil
}

func (closeTestProcess) Run(context.Context, Invocation) (InvocationResult, error) {
	return InvocationResult{}, errors.New("a host process ran for a container job")
}

// closeTestJob is the shipped start job's agent job, its paths under dir and its run directory holding the job and
// prompt Exec reads.
func closeTestJob(t *testing.T, dir string) contract.Job {
	t.Helper()
	raw, err := os.ReadFile("../contracts/examples/command.start-job.json")
	if err != nil {
		t.Fatal(err)
	}
	var example struct {
		Instance struct {
			Payload contract.CommandPayloadStartJob
		}
	}
	if err := json.Unmarshal(raw, &example); err != nil {
		t.Fatal(err)
	}
	job := example.Instance.Payload.Job
	job.Paths = contract.JobPaths{RunDir: contract.AbsPath(filepath.Join(dir, "run")),
		Workspace: contract.AbsPath(filepath.Join(dir, "workspace")), TempRoot: contract.AbsPath(filepath.Join(dir, "tmp"))}
	job.Spec.Agent.Session = contract.AgentSpecSession{Mode: contract.AgentSpecSessionModeNew, SessionID: job.Spec.Agent.Session.SessionID}
	job.Spec.Agent.Permissions = []contract.Permission{}
	for _, d := range []string{string(job.Paths.RunDir), string(job.Paths.Workspace), string(job.Paths.TempRoot)} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	encoded, err := json.Marshal(job)
	if err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string][]byte{jobFile: encoded, promptFile: []byte("prompt\n")} {
		if err := os.WriteFile(filepath.Join(string(job.Paths.RunDir), name), body, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return job
}

func closeTestWorker(rt AgentRuntime) *Worker {
	return New(Dependencies{
		Process: closeTestProcess{}, AgentRuntime: rt, Runners: map[contract.CLI]Runner{contract.CLISubscription: nil},
		Now: func() time.Time { return time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC) },
	})
}

// A payload cancelled during its turn is a clean interruption only when both the turn's teardown and the container's
// close are confirmed: exit.json then records it interrupted, with no typed failure and no turn, and Exec returns nil.
// A teardown the runtime could not confirm, or a failed close after any turn, reaches Exec's caller, and a cancelled
// one still stamps no spawn_error (INV-3).
func TestExecReportsATeardownOrCloseItCouldNotConfirm(t *testing.T) {
	errClose, errTeardown := errors.New("container still present"), errors.New("remove container after interruption")
	for _, tc := range []struct {
		name     string
		cancel   bool
		turnErr  error // nil: the runtime confirms the cancel with ctx's own error
		closeErr error
		want     error
	}{
		{"cancel confirmed", true, nil, nil, nil},
		{"cancel whose close fails", true, nil, errClose, errClose},
		{"cancel whose teardown fails", true, errTeardown, nil, errTeardown},
		{"settled turn whose close fails", false, nil, errClose, errClose},
	} {
		t.Run(tc.name, func(t *testing.T) {
			job := closeTestJob(t, t.TempDir())
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			rt := &closeTestRuntime{close: func() error { return tc.closeErr }}
			rt.run = func(rctx context.Context) (InvocationResult, error) {
				if !tc.cancel {
					return InvocationResult{TerminalEvent: true}, nil
				}
				cancel()
				if tc.turnErr != nil {
					return InvocationResult{}, tc.turnErr
				}
				return InvocationResult{}, rctx.Err()
			}
			err := closeTestWorker(rt).Exec(ctx, string(job.Paths.RunDir))
			if !errors.Is(err, tc.want) {
				t.Errorf("Exec = %v, want %v", err, tc.want)
			}
			if rt.closes != 1 {
				t.Errorf("Exec closed the container %d times, want once", rt.closes)
			}
			raw, err := os.ReadFile(filepath.Join(string(job.Paths.RunDir), exitFile))
			if err != nil {
				t.Fatal(err)
			}
			var exit exitRecord
			if err := json.Unmarshal(raw, &exit); err != nil {
				t.Fatal(err)
			}
			if tc.cancel && (!exit.Interrupted || exit.Failure != nil || len(exit.Invocations) != 0) {
				t.Errorf("exit.json = interrupted %t, failure %+v, %d invocations; want interrupted, no failure, no turn",
					exit.Interrupted, exit.Failure, len(exit.Invocations))
			}
		})
	}
}

// closeTestState takes the reports collection submits; every other State call is a test failure, a nil interface's.
type closeTestState struct {
	State
	reports int
	ended   contract.EventPayloadStageRunEnded
}

var errCloseTestReported = errors.New("the run's end was reported")

func (s *closeTestState) StageRun(_ context.Context, run contract.UUID) (contract.StageRunRecord, error) {
	return contract.StageRunRecord{ID: run}, nil
}

func (s *closeTestState) Submit(_ context.Context, report contract.EventRecord) error {
	s.reports++
	ended, err := decodePayload[contract.EventPayloadStageRunEnded]("faro/event.v1#/$defs/payload/stage_run_ended", report.Payload)
	if err != nil {
		return err
	}
	s.ended = ended
	return errCloseTestReported
}

func (s *closeTestState) SubmitCompletion(ctx context.Context, _, ended contract.EventRecord) error {
	return s.Submit(ctx, ended)
}

// closeTestCompletedTurn leaves the run directory a payload's finished turn leaves: entered, with a result that fits
// the job's own contract and an exit that records no failure.
func closeTestCompletedTurn(t *testing.T, job contract.Job) {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal([]byte(`{"status":"done","title":"t","summary":"s","document_md":"d","sources":[],
		"findings":[],"open_questions":[],"question":null}`), &body); err != nil {
		t.Fatal(err)
	}
	result := contract.EventPayloadStageRunEndedResult{Schema: job.Spec.Agent.Result.ID, RoutingKey: "done", Body: body}
	for name, v := range map[string]any{execFile: map[string]any{}, resultFile: result, exitFile: exitRecord{Invocations: []contract.Invocation{}}} {
		if err := writeJSON(filepath.Join(string(job.Paths.RunDir), name), v); err != nil {
			t.Fatal(err)
		}
	}
}

// A run collected after its unit ended reports its end only once its own container's close is confirmed: a failed
// close leaves the run to be collected again with nothing reported, and the next collection whose close succeeds
// reports the finished turn as succeeded with its result (run-isolation: "The container's end is confirmed, never
// assumed").
func TestCollectionWaitsForAConfirmedContainerClose(t *testing.T) {
	job := closeTestJob(t, t.TempDir())
	closeTestCompletedTurn(t, job)
	closeErr := errors.New("container still present")
	rt := &closeTestRuntime{close: func() error { return closeErr }}
	state := &closeTestState{}
	w := closeTestWorker(rt)
	w.deps.State = state
	h := &handling{w: w, cmd: contract.CommandRecord{Kind: contract.CommandKindStartJob}, attempt: 1, run: job.StageRunID}
	started := contract.Timestamp("2026-12-01T11:00:00Z")
	now := view{record: contract.StageRunRecord{ID: job.StageRunID, State: contract.StageRunStateRunning, StartedAt: &started}}
	code := 0
	unit := Unit{State: UnitInactive, ExitCode: &code}

	for range 2 {
		if done, err := h.collect(t.Context(), job, now, unit); done || err != nil || state.reports != 0 {
			t.Fatalf("collection with the close failing = (%t, %v) after %d reports, want (false, nil) and none",
				done, err, state.reports)
		}
	}
	closeErr = nil
	if _, err := h.collect(t.Context(), job, now, unit); !errors.Is(err, errCloseTestReported) || state.reports != 1 {
		t.Errorf("collection once the close succeeds = %v after %d reports, want the end reported once", err, state.reports)
	}
	if state.ended.State != contract.TerminalStageRunStateSucceeded || state.ended.Failure != nil ||
		state.ended.Result == nil || state.ended.Result.RoutingKey != "done" {
		t.Errorf("reported end = %s, failure %+v, result %+v; want succeeded with the done result",
			state.ended.State, state.ended.Failure, state.ended.Result)
	}
	if rt.closes != 3 {
		t.Errorf("collection closed the container %d times, want once per collection", rt.closes)
	}
}
