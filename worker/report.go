package worker

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker/prepare"
)

func (w *Worker) timestamp() contract.Timestamp {
	return contract.Timestamp(w.deps.Now().UTC().Format(time.RFC3339Nano))
}

// event is a report of this command attempt.
func (h *handling) event(kind contract.EventKind, payload any) (contract.EventRecord, error) {
	var out contract.EventRecord
	raw, err := encode(payload)
	if err != nil {
		return out, err
	}
	// Numbers stay verbatim on their way to the engine.
	if err := parse(raw, &out.Payload); err != nil {
		return out, fmt.Errorf("worker: %s payload: %w", kind, err)
	}
	run, command, attempt := h.run, h.cmd.ID, int(h.attempt)
	causation := contract.EventRecordCausationKindCommand
	out.Schema, out.Kind, out.Ts = "faro.event.v1", kind, h.w.timestamp()
	out.Actor = contract.Actor{Kind: contract.ActorKindSystem, ID: "worker"}
	out.TaskID, out.StageRunID = h.cmd.TaskID, &run
	out.CausationID, out.CausationKind, out.CausationAttempt = &command, &causation, &attempt
	return out, nil
}

// startedReport says what Prepare made, read back from the run directory, and the
// run's resolved reservation. process is nil when no unit is known to be live.
func (h *handling) startedReport(
	job contract.Job,
	now view,
	process *contract.EventPayloadStageRunStartedProcess,
	recovered bool,
) (contract.EventRecord, error) {
	temp, err := prepare.TempDir(job)
	if err != nil {
		return contract.EventRecord{}, err
	}
	tempPath, workspace, build := contract.AbsPath(temp), job.Paths.Workspace, h.w.deps.Build
	payload := contract.EventPayloadStageRunStarted{
		Unit:          unitName(job),
		RunDir:        contract.RelPath("runs/" + filepath.Base(string(job.Paths.RunDir))),
		Recovered:     recovered,
		Process:       process,
		WorkspacePath: &workspace,
		TempDir:       &tempPath,
		FaroBuild:     &build,
	}
	if len(now.run.Ref) > 0 {
		payload.BrokerRef = &now.run.Ref
	}
	if agent := job.Spec.Agent; agent != nil {
		prompt, err := os.ReadFile(filepath.Join(string(job.Paths.RunDir), promptFile))
		if err != nil {
			return contract.EventRecord{}, fmt.Errorf("worker: prompt: %w", err)
		}
		hash, commit := digest(prompt), agent.AgentSkillsCommit
		payload.PromptSHA256, payload.AgentSkillsCommit = &hash, &commit
		payload.SessionID = confirmedSession(job)
	}
	return h.event(contract.EventKindStageRunStarted, payload)
}

// confirmedSession is the session handle of an agent-stage run that its runner has
// confirmed, as the payload recorded it. The job's handle is only a launch hint:
// without a record that can be read the run has none.
func confirmedSession(job contract.Job) *string {
	var exit exitRecord
	if found, err := readJSON(filepath.Join(string(job.Paths.RunDir), exitFile), &exit); found && err == nil {
		for _, invocation := range slices.Backward(exit.Invocations) {
			if handle := invocation.SessionID; handle != nil && *handle != "" {
				return handle
			}
		}
	}
	return nil
}

// recordStart records the recovered start of a drained run, once its request is
// resolved. It reports whether the committed run shows a start, and refreshes
// now.
func (h *handling) recordStart(ctx context.Context, job contract.Job, now *view) (bool, error) {
	if !now.resolved() {
		return false, nil
	}
	if err := h.reportStarted(ctx, job, *now, nil, true); err != nil {
		return false, err
	}
	fresh, err := h.view(ctx)
	if err != nil {
		return false, err
	}
	*now = fresh
	return fresh.record.StartedAt != nil, nil
}

// reportQuiesced says that the run's unit is quiet for good.
func (h *handling) reportQuiesced(ctx context.Context) error {
	report, err := h.event(contract.EventKindStageRunUnitQuiesced, contract.EventPayloadStageRunUnitQuiesced{})
	if err != nil {
		return err
	}
	return h.w.deps.State.Submit(ctx, report)
}

// reportStarted submits the start of a run by itself, as one whose unit is seen
// live, or is being drained, records it.
func (h *handling) reportStarted(
	ctx context.Context,
	job contract.Job,
	now view,
	process *contract.EventPayloadStageRunStartedProcess,
	recovered bool,
) error {
	report, err := h.startedReport(job, now, process, recovered)
	if err != nil {
		return err
	}
	return h.w.deps.State.Submit(ctx, report)
}

// writeManifest writes the run's read model beside its files. A run without a run
// directory has none.
func (w *Worker) writeManifest(ctx context.Context, job contract.Job) error {
	if own, err := prepare.HasRunDir(job); err != nil || !own {
		return err
	}
	record, err := w.deps.State.StageRun(ctx, job.StageRunID)
	if err != nil {
		return err
	}
	manifest := contract.RunManifest{
		Schema: "faro.run-manifest.v1", FaroRevision: w.deps.Build.Commit,
		WrittenAt: w.timestamp(), StageRun: record,
	}
	if agent := job.Spec.Agent; agent != nil {
		cliHome := contract.AbsPath(filepath.Join(string(job.Paths.RunDir), "cli"))
		manifest.CLIHome = &cliHome
	}
	return writeJSON(filepath.Join(string(job.Paths.RunDir), manifestFile), manifest)
}
