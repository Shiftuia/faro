package step9_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
	"github.com/Shiftuia/faro/worker"
)

func jobFixture(t *testing.T, f fakeCLI, n int) (contract.CommandRecord, contract.Job) {
	t.Helper()
	example := example[struct{ Payload struct{ Job contract.Job } }](t, "command.start-job")
	job := example.Payload.Job
	job.StageRunID = contract.UUID(fmt.Sprintf("0193a1b2-c3d4-7e5f-8a9b-%012x", n+32))
	hex := strings.ReplaceAll(string(job.StageRunID), "-", "")
	job.Paths = contract.JobPaths{
		RunDir:    contract.AbsPath(filepath.Join(f.root, "runs", hex)),
		Workspace: contract.AbsPath(filepath.Join(f.root, "work.space", hex)),
		TempRoot:  contract.AbsPath(filepath.Join(f.root, "tmp")),
	}
	job.Spec.Agent.TokenFile = contract.AbsPath(f.tokenFile)
	job.Spec.Agent.Session = contract.AgentSpecSession{Mode: contract.AgentSpecSessionModeNew, SessionID: job.Spec.Agent.Session.SessionID}
	job.Spec.Agent.DecisionAutoDefault = nil
	job.WorkspaceKind = contract.WorkspaceKindDir
	job.Repos = []contract.JobReposElem{}
	job.Timeouts = contract.JobTimeouts{WallS: 30, StallS: 15, ExitGraceS: 5, StopGraceS: 1, ResumeMinS: 1}
	return contract.CommandRecord{
		ID:   contract.UUID(fmt.Sprintf("0193a1b2-c3d4-7e5f-8a9b-%012x", n+64)),
		Kind: contract.CommandKindStartJob, TaskID: &job.TaskID, StageRunID: &job.StageRunID,
	}, job
}

func withSession(raw []byte, sentinel, session string) []byte {
	return bytes.ReplaceAll(raw, []byte("00000000-0000-4000-8000-0000000000"+sentinel), []byte(session))
}

func research(t *testing.T, raw []byte) []byte {
	return changeResult(t, raw, func(event map[string]json.RawMessage) {
		event["structured_output"] = shipped.ResearchDone[json.RawMessage](t)
	})
}

type collected struct {
	Invocations []contract.Invocation
	Failure     *contract.EventPayloadStageRunEndedFailure
	Watchdog    string
}

func exitRecord(t *testing.T, job contract.Job) collected {
	t.Helper()
	var out collected
	must(t, json.Unmarshal(read(t, runFile(job, "exit.json")), &out))
	return out
}

func runFile(job contract.Job, name string) string {
	return filepath.Join(string(job.Paths.RunDir), name)
}

func assertNoResult(t *testing.T, job contract.Job) {
	t.Helper()
	_, err := os.Stat(runFile(job, "result.json"))
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("failed run left a result.json, stat error %v", err)
	}
}

func checkCapture(t *testing.T, job contract.Job, record contract.Invocation, stdout, stderr []byte) {
	t.Helper()
	for _, item := range []struct {
		suffix string
		ref    contract.FileRef
		raw    []byte
	}{
		{"stdout", record.Stdout, stdout},
		{"stderr", record.Stderr, stderr},
	} {
		path := runFile(job, fmt.Sprintf("inv-%d.%s", record.N, item.suffix))
		stat, err := os.Stat(path)
		must(t, err)
		eq(t, item.suffix+" permissions", stat.Mode().Perm(), 0600)
		eq(t, item.suffix+" bytes", string(read(t, path)), string(item.raw))
		eq(t, item.suffix+" length", item.ref.Bytes, len(item.raw))
		eq(t, item.suffix+" SHA256", item.ref.SHA256, hash(item.raw))
		eq(t, item.suffix+" relative path", string(item.ref.Path), "runs/"+filepath.Base(string(job.Paths.RunDir))+"/"+filepath.Base(path))
	}
}

type stateFake struct {
	run    broker.Run
	record contract.StageRunRecord
	end    contract.EventPayloadStageRunEnded
}

func (s *stateFake) BrokerRun(context.Context, contract.UUID) (broker.Run, error) { return s.run, nil }
func (s *stateFake) StageRun(context.Context, contract.UUID) (contract.StageRunRecord, error) {
	return s.record, nil
}
func (*stateFake) EndedRuns(context.Context) ([]contract.UUID, error) { return nil, nil }

// OpenGateOn answers that a gate is open on every run, so no run here ever has its workspace removed.
func (*stateFake) OpenGateOn(context.Context, contract.UUID) (bool, error)      { return true, nil }
func (*stateFake) RaiseAlert(context.Context, contract.AlertKind, string) error { return nil }
func (*stateFake) ClearAlert(context.Context, contract.AlertKind, string) error { return nil }

func (s *stateFake) SubmitCompletion(ctx context.Context, start, end contract.EventRecord) error {
	if err := s.Submit(ctx, start); err != nil {
		return err
	}
	return s.Submit(ctx, end)
}

func (s *stateFake) Submit(_ context.Context, event contract.EventRecord) error {
	raw, err := json.Marshal(event.Payload)
	if err != nil {
		return err
	}
	switch event.Kind { //nolint:exhaustive // The fixture accepts only worker reports.
	case contract.EventKindStageRunStarted:
		value, err := decode.Decode("faro/event.v1#/$defs/payload/stage_run_started", raw)
		if err != nil {
			return err
		}
		start := value.(*contract.EventPayloadStageRunStarted)
		s.record.StartedAt, s.record.State = &event.Ts, contract.StageRunStateRunning
		s.record.SessionID, s.record.PromptSHA256 = start.SessionID, start.PromptSHA256
	case contract.EventKindStageRunEnded:
		value, err := decode.Decode("faro/event.v1#/$defs/payload/stage_run_ended", raw)
		if err != nil {
			return err
		}
		s.end = *value.(*contract.EventPayloadStageRunEnded)
		s.record.State = contract.StageRunState(s.end.State)
		s.record.EndedAt, s.record.Invocations, s.record.Transcript = &event.Ts, s.end.Invocations, s.end.Transcript
		if s.end.Failure != nil {
			s.record.FailureClass = &s.end.Failure.Class
		}
	case contract.EventKindStageRunUnitQuiesced:
		s.run.Quiesced = true
	default:
		return fmt.Errorf("unexpected worker report %s", event.Kind)
	}
	return nil
}

type unitFake struct {
	worker        *worker.Worker
	err           error
	starts, stops int
	view          worker.Unit
	spec          worker.UnitSpec
	backstop      bool
	reportLive    bool
	payload       func(context.Context, string) error
}

func (u *unitFake) StartTransientUnit(ctx context.Context, spec worker.UnitSpec) error {
	u.starts++
	u.spec = spec
	if u.backstop {
		u.view = worker.Unit{State: worker.UnitFailed, TimedOut: true}
		return nil
	}
	if u.reportLive {
		u.view = worker.Unit{State: worker.UnitActive}
		return nil
	}
	u.finish(ctx)
	return nil
}

func (u *unitFake) finish(ctx context.Context) {
	payload := u.payload
	if payload == nil {
		payload = u.worker.Exec
	}
	u.err = payload(ctx, u.spec.Launch.Argv[len(u.spec.Launch.Argv)-1])
	u.view = worker.Unit{State: worker.UnitInactive}
}
func (*unitFake) ListJobs(context.Context) ([]worker.UnitJob, error)     { return nil, nil }
func (u *unitFake) GetUnit(context.Context, string) (worker.Unit, error) { return u.view, nil }
func (*unitFake) CancelJob(context.Context, int) error                   { return errors.New("unexpected queued job") }
func (u *unitFake) StopUnit(context.Context, string) error               { u.stops++; return nil }

func startWorker(t *testing.T, f fakeCLI, cmd contract.CommandRecord, job contract.Job, units *unitFake) (*worker.Worker, *stateFake, contract.CommandRecord) {
	t.Helper()
	return startWorkerWithProcess(t, f, cmd, job, units, bind().process)
}

func startWorkerWithProcess(t *testing.T, f fakeCLI, cmd contract.CommandRecord, job contract.Job, units *unitFake, process worker.Process) (*worker.Worker, *stateFake, contract.CommandRecord) {
	t.Helper()
	return startWorkerWith(t, f, cmd, job, units, process, bind().runners)
}

func startWorkerWith(
	t *testing.T, f fakeCLI, cmd contract.CommandRecord, job contract.Job, units *unitFake,
	process worker.Process, runners map[contract.CLI]worker.Runner, options ...func(*worker.Dependencies),
) (*worker.Worker, *stateFake, contract.CommandRecord) {
	t.Helper()
	launcher := broker.NewNone()
	obs, err := launcher.Request(t.Context(), broker.Request{RunID: job.StageRunID})
	must(t, err)
	stage := example[contract.StageRunRecord](t, "stage-run.research")
	stage.ID, stage.TaskID, stage.State = job.StageRunID, job.TaskID, contract.StageRunStateStarting
	stage.Attempt, stage.Route = job.Attempt, &job.Spec.Agent.Route
	stage.StartedAt, stage.EndedAt, stage.SessionID = nil, nil, nil
	stage.Result, stage.ResultSchema, stage.RoutingKey, stage.Transcript = nil, nil, nil, nil
	stage.Invocations = []contract.Invocation{}
	state := &stateFake{
		record: stage,
		run:    broker.Run{ID: job.StageRunID, TaskID: job.TaskID, Job: &job, State: stage.State, Ref: obs.Ref, Capacity: &obs},
	}
	cmd.Payload = parseObject(t, encode(t, map[string]any{"job": job}))
	deps := worker.Dependencies{
		State: state, Systemd: units, Launcher: launcher.(broker.Launcher), Process: process, Runners: runners,
		Now: time.Now, Executable: filepath.Join(f.root, "faro"), Build: contract.FaroBuild{Version: "v0.0.0-test", Commit: contract.GitSHA(strings.Repeat("a", 40))},
		Instructions: func(context.Context, contract.Job) (string, error) {
			return "Pinned role instruction.", nil
		},
	}
	for _, option := range options {
		option(&deps)
	}
	w := worker.New(deps)
	units.worker = w
	return w, state, cmd
}

func parseObject(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var out map[string]any
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	must(t, d.Decode(&out))
	return out
}

func runWorker(t *testing.T, f fakeCLI, cmd contract.CommandRecord, job contract.Job, units *unitFake) (*worker.Worker, *stateFake, contract.CommandRecord) {
	t.Helper()
	w, state, cmd := startWorker(t, f, cmd, job, units)
	must(t, w.Handle(f.testContext(t), cmd, 1))
	must(t, units.err)
	eq(t, "unit starts", units.starts, 1)
	return w, state, cmd
}
