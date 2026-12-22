package worker

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker/prepare"
)

// daemonRestart is the error code of a run lost to a restart of the daemon.
const daemonRestart = "daemon_restart"

// refusalWait bounds how long a wrapper's refusal of a lost reservation waits for
// the broker's own observation of the loss. Ending the run first would release
// the reservation, which could overwrite why it was lost.
const refusalWait = 30 * time.Second

// evidence is what a run directory says about a unit that is over.
type evidence struct {
	// entered reports that the payload ran far enough to record itself.
	entered bool
	exit    *exitRecord
	result  *contract.EventPayloadStageRunEndedResult
	exits   map[int]contract.FailureClass
	// corrupt reports a file that cannot be understood, and misfit a result that
	// does not satisfy the stage's contract: the rest of the evidence still counts.
	corrupt bool
	misfit  bool
	// fetchTimedOut reports a Prepare whose fetch outlived its time limit.
	fetchTimedOut bool
	// toolchainMissing reports an rw-main Prepare whose [dev] toolchain key config
	// has no row for.
	toolchainMissing bool
	// rebaseConflict reports a rebasing check whose change does not apply on main.
	rebaseConflict bool
	// gitKilled reports a Prepare whose git was killed or timed out.
	gitKilled bool
}

// readEvidence reads a run directory. Without wantResult it does not touch the
// result, so that one already ruled out cannot hold the run's end back.
func readEvidence(job contract.Job, wantResult bool) (evidence, error) {
	var out evidence
	if own, err := prepare.HasRunDir(job); err != nil || !own {
		return out, err
	}
	dir := string(job.Paths.RunDir)
	entered, err := exists(filepath.Join(dir, execFile))
	if err != nil {
		return out, err
	}
	out.entered = entered
	read := func(name string, v any) (bool, error) {
		found, err := readJSON(filepath.Join(dir, name), v)
		if errors.Is(err, errCorrupt) {
			out.corrupt = true
			return false, nil
		}
		return found, err
	}
	var launch launchRecord
	if _, err := read(launchFile, &launch); err != nil {
		return out, err
	}
	out.exits = launch.Exits
	var exit exitRecord
	if found, err := read(exitFile, &exit); err != nil {
		return out, err
	} else if found {
		out.exit = &exit
	}
	if !wantResult {
		return out, nil
	}
	var result contract.EventPayloadStageRunEndedResult
	if found, err := read(resultFile, &result); err != nil {
		return out, err
	} else if found {
		// A file that does not satisfy the stage's contract is no result.
		if _, err := adapterFor(job); err == nil && fits(job, result) {
			out.result = &result
		} else {
			out.misfit = true
		}
	}
	return out, nil
}

// collect reports the end of a run whose unit is over, together with its start
// when that was never recorded. It reports false while the report has to wait: the
// start of a prepared run names its reservation, so its request must be resolved,
// and so must that of a run that never started, or its end would leave a
// reservation granted after the run no longer asks for it.
func (h *handling) collect(ctx context.Context, job contract.Job, now view, unit Unit) (bool, error) {
	prepared, err := isPrepared(job)
	if err != nil {
		return false, err
	}
	startDue := prepared && now.record.StartedAt == nil
	if now.record.StartedAt == nil && !now.resolved() {
		return false, nil
	}
	if prepared {
		// Closed before the evidence is read: no later unit adds to it.
		if err := h.w.closeEntry(job); err != nil {
			return false, err
		}
	}
	// A normal collection submits the run's end only once its own container is
	// confirmed gone: a payload that died before closing it, or whose close
	// failed, leaves no other call to confirm quiescence, and this is the only
	// path a run that was never stopped collects through.
	if err := h.w.closeStaleContainer(ctx, job); err != nil {
		h.warn(ctx, "worker_container_close_failed", err)
		return false, nil
	}
	end, refused, err := h.read(ctx, job, now.record, unit)
	if err != nil {
		return false, err
	}
	if refused && h.awaitsLoss(now) {
		return false, nil
	}
	var owed *contract.EventRecord
	if startDue {
		// No process: the unit is over.
		started, err := h.startedReport(job, now, nil, h.restarted())
		if err != nil {
			return false, err
		}
		owed = &started
	}
	return h.reportEnd(ctx, job, end, owed)
}

// read concludes the end of a run from what its directory holds and its quiet
// unit showed.
func (h *handling) read(
	ctx context.Context,
	job contract.Job,
	record contract.StageRunRecord,
	unit Unit,
) (end contract.EventPayloadStageRunEnded, refused bool, err error) {
	restarted := h.restarted()
	// A restarted start counts only a result it saw before it stopped anything.
	ruledOut := restarted && (h.found == nil || !*h.found)
	proof, err := readEvidence(job, !ruledOut)
	if err != nil {
		return end, false, err
	}
	// A declaration Prepare could not apply is one more file that cannot be
	// understood.
	proof.corrupt = proof.corrupt || h.badContract
	proof.fetchTimedOut = h.fetchTimedOut
	proof.toolchainMissing = h.toolchainMissing
	proof.rebaseConflict = h.rebaseConflict
	proof.gitKilled = h.gitKilled
	h.w.refreshTranscript(job, proof.exit)
	h.keepTranscript(ctx, proof.exit)
	concluded := func() (contract.EventPayloadStageRunEnded, bool, error) {
		end, refused, err := conclude(proof, record, unit, restarted)
		redactFailure(job, end.Failure)
		return end, refused, err
	}
	end, refused, err = concluded()
	if err == nil && !reportable(end) {
		// The payload's records would make a report the writer cannot read.
		proof.exit, proof.result, proof.corrupt = nil, nil, true
		end, refused, err = concluded()
	}
	return end, refused, err
}

// refreshTranscript replaces the payload's pointer at the CLI's own record,
// taken when its process ended, by what the route's own Runner reads there at
// collection: the same lookup Exec used, so a registry with no runner for the
// route's cli leaves no pointer either.
func (w *Worker) refreshTranscript(job contract.Job, exit *exitRecord) {
	if job.Spec.Agent == nil || exit == nil || exit.Transcript == nil {
		return
	}
	runner, ok := w.deps.Runners[job.Spec.Agent.Route.CLI]
	if !ok {
		exit.Transcript = nil
		return
	}
	// exit.json is writable by the payload's side, so the pointer and the session
	// it names are believed only when a valid invocation confirms the session the
	// writer's job assigned; a runner whose CLI names its own sessions confirms
	// one the job could not assign, so its own read of the record decides.
	assigned := job.Spec.Agent.Session.SessionID
	own := runner.NamesOwnSessions()
	var session string
	for _, inv := range exit.Invocations {
		if inv.N < 1 {
			exit.Transcript = nil
			return
		}
		if inv.SessionID != nil {
			session = *inv.SessionID
		}
	}
	if session == "" || (session != assigned && !own) {
		exit.Transcript = nil
		return
	}
	exit.Transcript = runner.Transcript(job, *exit.Transcript, session)
}

// reportable reports whether an end satisfies the contract of its report.
func reportable(end contract.EventPayloadStageRunEnded) bool {
	_, err := decodePayload[contract.EventPayloadStageRunEnded](
		"faro/event.v1#/$defs/payload/stage_run_ended", end)
	return err == nil
}

// reportEnd submits the end of a run, with the start it owes unless that is nil,
// and reports whether the run is over.
func (h *handling) reportEnd(
	ctx context.Context,
	job contract.Job,
	end contract.EventPayloadStageRunEnded,
	owed *contract.EventRecord,
) (bool, error) {
	// The manifest at collection. It never holds the report back: the one that
	// counts is written once the run is over.
	if err := h.w.writeManifest(ctx, job); err != nil {
		h.warn(ctx, "worker_manifest_failed", err)
	}
	report, err := h.event(contract.EventKindStageRunEnded, end)
	if err != nil {
		return false, err
	}
	if owed != nil {
		err = h.w.deps.State.SubmitCompletion(ctx, *owed, report)
	} else {
		err = h.w.deps.State.Submit(ctx, report)
	}
	if err != nil {
		return false, err
	}
	now, err := h.view(ctx)
	if err != nil {
		return false, err
	}
	if over, err := now.over(); err != nil || !over {
		// A rejected report leaves the run to be looked at again.
		return false, err
	}
	// The writer's own committed state, reread here, decides this: it can downgrade what the
	// worker reported (an invalid result ending invalid_output, for one), and only the state that
	// actually landed may ever cost the run its out ref. A partial_output holds the run's ref until the task's out
	// refs go (GC): the stage's next attempt continues from it.
	if (now.record.State == contract.StageRunStateFailed || now.record.State == contract.StageRunStateStopped) &&
		now.record.PartialOutput == nil {
		h.w.deleteOutRefs(ctx, job)
	}
	// Nothing reads the workspace once the end is committed. A run that cannot be released is
	// left to ReleaseWorkspaces and GC, never failed for it.
	h.dropRaw(ctx, job, end)
	if job.Dev != nil {
		h.w.releaseWorkspace(ctx, contract.EndedWorkspace{
			RunID: job.StageRunID, Workspace: job.Paths.Workspace,
			TempDir: now.record.TempDir, TempRoot: job.Paths.TempRoot,
		})
	}
	return true, h.w.writeManifest(ctx, job)
}

// awaitsLoss reports that a refused run is still observed as holding capacity,
// and has not been for refusalWait.
func (h *handling) awaitsLoss(now view) bool {
	if now.run.Capacity == nil || now.run.Capacity.Status != contract.BrokerStatusHeld {
		return false
	}
	if h.refused.IsZero() {
		h.refused = h.w.deps.Now()
	}
	return h.w.deps.Now().Sub(h.refused) < refusalWait
}

// conclude decides how a run whose unit is over ended. A result that fits its
// stage stands even if the run was being stopped. Without one, a restarted
// run whose payload never entered is lost (X-48); one that did enter is
// concluded by what it left, the same as any other run's. Otherwise a
// capacity loss decides, then the payload's typed failure, then a cancel, and
// last what the unit's evidence shows. refused marks a wrapper that refused
// the reservation before the payload.
func conclude(
	proof evidence,
	record contract.StageRunRecord,
	unit Unit,
	restarted bool,
) (end contract.EventPayloadStageRunEnded, refused bool, err error) {
	end.Invocations = []contract.Invocation{}
	if proof.exit != nil {
		if proof.exit.Invocations != nil {
			end.Invocations = proof.exit.Invocations
		}
		end.Transcript = proof.exit.Transcript
		end.LimitWindows = proof.exit.LimitWindows
	}
	if end.RunningS, err = runningSeconds(end.Invocations); err != nil {
		proof.corrupt, end.Invocations, end.Transcript = true, []contract.Invocation{}, nil
	}
	var stopped, lost bool
	if cause := record.StopCause; cause != nil {
		switch *cause {
		case contract.StopCauseCancel, contract.StopCauseHalted, contract.StopCauseNotPlaced:
			stopped = true
		case contract.StopCauseCapacityLost:
			lost = true
		default:
			return end, false, errors.New("worker: unknown stop cause " + string(*cause))
		}
	}
	fail := func(class contract.FailureClass, detail, reason string) {
		end.State = contract.TerminalStageRunStateFailed
		end.Failure = failure(class, detail, reason, unit.ExitCode)
	}
	run := string(record.ID)
	switch {
	case proof.result != nil && !proof.corrupt:
		end.State, end.Result = contract.TerminalStageRunStateSucceeded, proof.result
	case restarted && !proof.entered:
		// X-48: daemon_restart marks only a run whose payload never entered. One
		// that did is concluded the same way any other run's evidence would be.
		fail(contract.FailureClassLost, run, "the daemon restarted before the payload entered")
		code := daemonRestart
		end.Failure.ErrorCode = &code
	case lost:
		fail(contract.FailureClassCapacityLost, run, "the run's capacity was lost")
	case proof.exit != nil && proof.exit.Failure != nil && !proof.corrupt:
		end.State, end.Failure = contract.TerminalStageRunStateFailed, proof.exit.Failure
	case stopped:
		end.State = contract.TerminalStageRunStateStopped
	case unit.TimedOut:
		fail(contract.FailureClassBudgetExhausted, "", "the unit timed out")
	case proof.fetchTimedOut:
		// One signature, as a spawn that fails the same way twice: the breaker stops
		// a remote that stays silent.
		fail(contract.FailureClassGitFetchTimeout, "", "the fetch of a repo outlived its time limit")
	case proof.gitKilled:
		// Signed by its own run: the same host load on two attempts must not trip the same-failure breaker.
		fail(contract.FailureClassTransient, run, "git was killed or timed out while the run was prepared")
	case proof.toolchainMissing:
		fail(contract.FailureClassToolchainMissing, "", "no config row provides the repo's toolchain")
	case proof.rebaseConflict:
		fail(contract.FailureClassRebaseConflict, "", "the change does not apply on main")
	case proof.corrupt:
		fail(contract.FailureClassProtocolError, "", "a run record or declaration cannot be read")
	case proof.misfit:
		fail(contract.FailureClassProtocolError, "", "the stored result does not satisfy the stage contract")
	case proof.entered && (proof.exit == nil || proof.exit.Interrupted):
		// The payload ran and vanished. Each loss is its own incident.
		fail(contract.FailureClassLost, run, "the payload vanished without finishing its exit record")
	case proof.entered:
		fail(contract.FailureClassProtocolError, "", "the payload ended without a result or a failure")
	default:
		class, detail := unentered(proof.exits, record, unit)
		refused = class == contract.FailureClassCapacityLost
		status := "none"
		if unit.ExitCode != nil {
			status = strconv.Itoa(*unit.ExitCode)
		}
		fail(class, detail, "the unit ended before its payload entered, exit status "+status)
	}
	return end, refused, nil
}

// unentered classifies a unit that ended before its payload was entered.
func unentered(
	exits map[int]contract.FailureClass,
	record contract.StageRunRecord,
	unit Unit,
) (contract.FailureClass, string) {
	code := "none"
	if unit.ExitCode != nil {
		code = strconv.Itoa(*unit.ExitCode)
		if class, ok := exits[*unit.ExitCode]; ok {
			if class == contract.FailureClassCapacityLost {
				return class, string(record.ID)
			}
			return class, code
		}
	}
	// A unit recorded as started and then gone left no status to read.
	if record.StartedAt != nil && unit.State == UnitAbsent {
		return contract.FailureClassLost, string(record.ID)
	}
	return contract.FailureClassSpawnError, code
}

// failure is a failure the worker found, reason saying why for a reader. Its signature covers only
// the class and detail: what repeats under one signature trips the same-failure breaker.
func failure(class contract.FailureClass, detail, reason string, exit *int) *contract.EventPayloadStageRunEndedFailure {
	out := &contract.EventPayloadStageRunEndedFailure{
		Detail:          &reason,
		Class:           class,
		Signature:       digest([]byte("worker:" + string(class) + ":" + detail)),
		ValidatorErrors: []contract.EventPayloadStageRunEndedFailureValidatorErrorsElem{},
	}
	if exit != nil {
		code := contract.Int64(*exit)
		out.ExitCode = &code
	}
	return out
}

// runningSeconds is the time the run's CLI processes ran.
func runningSeconds(invocations []contract.Invocation) (int, error) {
	var total time.Duration
	for _, inv := range invocations {
		if inv.EndedAt == nil {
			continue
		}
		from, err := time.Parse(time.RFC3339Nano, string(inv.StartedAt))
		if err != nil {
			return 0, fmt.Errorf("worker: invocation %d: %w", inv.N, err)
		}
		to, err := time.Parse(time.RFC3339Nano, string(*inv.EndedAt))
		if err != nil {
			return 0, fmt.Errorf("worker: invocation %d: %w", inv.N, err)
		}
		total += max(to.Sub(from), 0)
	}
	return int(total / time.Second), nil
}
