package codex_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/livewait"
	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/adapters/claudecli"
	"github.com/Shiftuia/faro/adapters/codexcli"
	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
	"github.com/Shiftuia/faro/worker"
)

// workerState is the engine's side of one run as the worker sees it: it keeps the end report.
type workerState struct {
	run    broker.Run
	record contract.StageRunRecord
	end    *contract.EventPayloadStageRunEnded
}

func (s *workerState) BrokerRun(context.Context, contract.UUID) (broker.Run, error) {
	return s.run, nil
}
func (s *workerState) StageRun(context.Context, contract.UUID) (contract.StageRunRecord, error) {
	return s.record, nil
}
func (*workerState) EndedRuns(context.Context) ([]contract.UUID, error) { return nil, nil }

// OpenGateOn answers that a gate is open on every run, so no run here ever has its workspace removed.
func (*workerState) OpenGateOn(context.Context, contract.UUID) (bool, error)      { return true, nil }
func (*workerState) RaiseAlert(context.Context, contract.AlertKind, string) error { return nil }
func (*workerState) ClearAlert(context.Context, contract.AlertKind, string) error { return nil }

func (s *workerState) SubmitCompletion(ctx context.Context, started, ended contract.EventRecord) error {
	if err := s.Submit(ctx, started); err != nil {
		return err
	}
	return s.Submit(ctx, ended)
}

func (s *workerState) Submit(_ context.Context, event contract.EventRecord) error {
	raw, err := json.Marshal(event.Payload)
	if err != nil {
		return err
	}
	switch event.Kind { //nolint:exhaustive // The fixture accepts only worker reports.
	case contract.EventKindStageRunStarted:
		if _, err := decode.Decode("faro/event.v1#/$defs/payload/stage_run_started", raw); err != nil {
			return err
		}
		s.record.StartedAt, s.record.State = &event.Ts, contract.StageRunStateRunning
	case contract.EventKindStageRunEnded:
		value, err := decode.Decode("faro/event.v1#/$defs/payload/stage_run_ended", raw)
		if err != nil {
			return err
		}
		s.end = value.(*contract.EventPayloadStageRunEnded)
		s.record.State, s.record.EndedAt = contract.StageRunState(s.end.State), &event.Ts
	case contract.EventKindStageRunUnitQuiesced:
		s.run.Quiesced = true
	default:
		return fmt.Errorf("unexpected worker report %s", event.Kind)
	}
	return nil
}

// units starts each unit by running the worker's payload in this process, to its end.
type units struct {
	w    *worker.Worker
	err  error
	view worker.Unit
}

func (u *units) StartTransientUnit(ctx context.Context, spec worker.UnitSpec) error {
	u.err = u.w.Exec(ctx, spec.Launch.Argv[len(spec.Launch.Argv)-1])
	u.view = worker.Unit{State: worker.UnitInactive}
	return nil
}
func (*units) ListJobs(context.Context) ([]worker.UnitJob, error)     { return nil, nil }
func (u *units) GetUnit(context.Context, string) (worker.Unit, error) { return u.view, nil }
func (*units) CancelJob(context.Context, int) error                   { return errors.New("unexpected queued job") }
func (*units) StopUnit(context.Context, string) error                 { return nil }

// runCodexStage runs job through a worker whose registry holds the Claude and Codex runners, to its
// collection, and returns the end report; options complete the worker's dependencies.
func runCodexStage(t *testing.T, f *fakeCodex, job contract.Job, options ...func(*worker.Dependencies)) *contract.EventPayloadStageRunEnded {
	t.Helper()
	launcher := broker.NewNone()
	obs, err := launcher.Request(t.Context(), broker.Request{RunID: job.StageRunID})
	must(t, err)
	record := shipped.Instance[contract.StageRunRecord](t, "stage-run.research")
	record.ID, record.TaskID, record.State = job.StageRunID, job.TaskID, contract.StageRunStateStarting
	record.Attempt, record.Route = job.Attempt, &job.Spec.Agent.Route
	record.StartedAt, record.EndedAt, record.SessionID = nil, nil, nil
	record.Result, record.ResultSchema, record.RoutingKey, record.Transcript = nil, nil, nil, nil
	record.Invocations = []contract.Invocation{}
	state := &workerState{
		record: record,
		run:    broker.Run{ID: job.StageRunID, TaskID: job.TaskID, Job: &job, State: record.State, Ref: obs.Ref, Capacity: &obs},
	}
	u := &units{}
	deps := worker.Dependencies{
		State: state, Systemd: u, Launcher: launcher.(broker.Launcher), Process: worker.HostProcess{},
		Runners: map[contract.CLI]worker.Runner{contract.CLISubscription: claudecli.New(), contract.CLICodex: codexcli.New()},
		Now:     time.Now, Executable: filepath.Join(f.root, "faro"), Build: contract.FaroBuild{Version: "v0.0.0-test", Commit: contract.GitSHA(strings.Repeat("a", 40))},
		Instructions: func(context.Context, contract.Job) (string, error) { return "Pinned role instruction.", nil },
	}
	for _, option := range options {
		option(&deps)
	}
	w := worker.New(deps)
	u.w = w
	payload, err := json.Marshal(map[string]any{"job": job})
	must(t, err)
	var body map[string]any
	d := json.NewDecoder(bytes.NewReader(payload))
	d.UseNumber()
	must(t, d.Decode(&body))
	cmd := contract.CommandRecord{
		ID: "0193a1b2-c3d4-7e5f-8a9b-0000000008a3", Kind: contract.CommandKindStartJob,
		TaskID: &job.TaskID, StageRunID: &job.StageRunID, Payload: body,
	}
	must(t, w.Handle(livewait.Context(t), cmd, 1))
	must(t, u.err)
	if state.end == nil {
		t.Fatal("no end report")
	}
	return state.end
}

// AC-1, AC-3: a stage routed {cli: codex} runs through the payload's registry entry for codex,
// not the Claude runner beside it, and ends succeeded with the final message as its result; the
// invocation records the thread, its tokens and a null cost, and the transcript, the thread's
// rollout under the account's home, survives collection.
func TestCodexRouteRunsAStageThroughTheWorker(t *testing.T) {
	f := newFakeCodex(t)
	a := newAccount(t, f.root)
	job := codexJob(t, f.root, a)
	f.plan(t, succeed(t, researchBody(t)))
	end := runCodexStage(t, f, job)
	if end.State != contract.TerminalStageRunStateSucceeded || end.Failure != nil || end.Result == nil {
		t.Fatalf("end %s, failure %+v, result %v; want succeeded with the result", end.State, end.Failure, end.Result)
	}
	if end.Result.Schema != job.Spec.Agent.Result.ID || end.Result.RoutingKey != contract.StageOutcomeDone {
		t.Errorf("result %s routed %s, want the research result routed done", end.Result.Schema, end.Result.RoutingKey)
	}
	if f.calls(t) != 1 {
		t.Errorf("%d codex processes, want 1", f.calls(t))
	}
	if len(end.Invocations) != 1 {
		t.Fatalf("invocations %+v, want 1", end.Invocations)
	}
	inv := end.Invocations[0]
	if inv.SessionID == nil || *inv.SessionID != threadOf(1) {
		t.Errorf("invocation session %v, want the CLI's thread %s", inv.SessionID, threadOf(1))
	}
	if inv.Usage.OutputTokens != 122 || inv.Usage.CacheReadTokens != 24448 || inv.Usage.CostUSD != nil {
		t.Errorf("usage %+v, want the turn's tokens and a null cost", inv.Usage)
	}
	if end.Transcript == nil || !strings.HasPrefix(string(end.Transcript.Path), filepath.Join(a.home, "sessions")+"/") {
		t.Errorf("collected transcript %+v, want the thread's rollout under %s/sessions", end.Transcript, a.home)
	}
}
