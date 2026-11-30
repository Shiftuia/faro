package worker

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/Shiftuia/faro/contract"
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
	temp, err := tempDir(job)
	if err != nil {
		return contract.EventRecord{}, err
	}
	tempPath, workspace := contract.AbsPath(temp), job.Paths.Workspace
	payload := contract.EventPayloadStageRunStarted{
		Unit:          unitName(job),
		RunDir:        contract.RelPath("runs/" + filepath.Base(string(job.Paths.RunDir))),
		Recovered:     recovered,
		Process:       process,
		WorkspacePath: &workspace,
		TempDir:       &tempPath,
	}
	if len(now.run.Ref) > 0 {
		payload.BrokerRef = &now.run.Ref
	}
	if agent := job.Spec.Agent; agent != nil {
		prompt, err := os.ReadFile(filepath.Join(string(job.Paths.RunDir), promptFile))
		if err != nil {
			return contract.EventRecord{}, fmt.Errorf("worker: prompt: %w", err)
		}
		hash, session, commit := digest(prompt), agent.Session.SessionID, agent.AgentSkillsCommit
		payload.PromptSHA256, payload.SessionID, payload.AgentSkillsCommit = &hash, &session, &commit
	}
	return h.event(contract.EventKindStageRunStarted, payload)
}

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
func (h *handling) writeManifest(ctx context.Context, job contract.Job) error {
	runDir := string(job.Paths.RunDir)
	if _, err := os.Stat(runDir); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	record, err := h.w.deps.State.StageRun(ctx, h.run)
	if err != nil {
		return err
	}
	manifest := contract.RunManifest{
		Schema: "faro.run-manifest.v1", FaroRevision: h.w.deps.Revision,
		WrittenAt: h.w.timestamp(), StageRun: record,
	}
	if agent := job.Spec.Agent; agent != nil {
		manifest.CLIHome = &agent.AccountHome
	}
	return writeJSON(filepath.Join(runDir, manifestFile), manifest)
}
