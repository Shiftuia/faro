package worker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
	"github.com/Shiftuia/faro/core/outcomerule"
	"github.com/Shiftuia/faro/resultschema"
	"github.com/Shiftuia/faro/worker/prepare"
)

// Exec is the payload of a unit: it runs the CLI of the job in runDir, once and,
// to repair an output that breaks the stage's contract, once more, and leaves the
// evidence the worker collects. It uses only the Process port, the clock and the
// contract's rules, so it needs no daemon. A run directory whose payload was
// already entered is refused, so that a stage's CLI never starts over for one run,
// and so is one the worker closed, so that none starts once the run is stopped or
// concluded.
func (w *Worker) Exec(ctx context.Context, runDir string) (err error) {
	if info, err := os.Stat(runDir); err != nil || !info.IsDir() {
		return errors.Join(errors.New("worker: "+runDir+" is not a directory"), err)
	}
	raw, err := os.ReadFile(filepath.Join(runDir, jobFile))
	if err != nil {
		return fmt.Errorf("worker: job: %w", err)
	}
	job, err := decodeAs[contract.Job]("faro/job.v1", raw)
	if err != nil {
		return w.refuseJob(runDir, err)
	}
	if string(job.Paths.RunDir) != runDir {
		return errors.New("worker: the job of " + runDir + " names another run directory")
	}
	adapter, err := adapterFor(job)
	if err != nil {
		return err
	}
	if job, err = withClientWire(job); err != nil {
		return w.refuseJob(runDir, err)
	}
	if err := w.enterPayload(runDir); err != nil {
		return err
	}
	defer removeScratch(ctx, job)
	if job.Kind == contract.StageKindDeliver {
		return w.execDeliver(ctx, job)
	}
	if job.Kind == contract.StageKindCheck {
		return w.execCheck(ctx, job)
	}
	if job.Kind == contract.StageKindIntegrate {
		return w.execIntegrate(ctx, job)
	}
	invocation, err := invocationOf(job)
	if err != nil {
		return err
	}
	if agent := job.Spec.Agent; agent != nil {
		cliRunner, ok := w.deps.Runners[agent.Route.CLI]
		if !ok {
			// INV-3: a cli the payload's registry has no runner for ends
			// protocol_error before any process starts.
			out := exitRecord{Invocations: []contract.Invocation{}, Failure: failure(contract.FailureClassProtocolError, "runner",
				"no runner is registered for cli "+string(agent.Route.CLI), nil)}
			return writeJSON(filepath.Join(runDir, exitFile), out)
		}
		invocation.Runner = cliRunner
	}
	kind, err := adapter.Kind(job)
	if err != nil {
		return err
	}
	runner, closeContainer := w.turnRunner(job)
	var pending *pendingHarvest
	if closeContainer != nil {
		// Registered before the close below, so it runs after it (LIFO): an rw-main
		// job's done or blocked result is harvested only once the container's end is
		// confirmed, never before (run-isolation: "checks that run before anything is
		// written to the shared clone").
		defer func() {
			if pending != nil && err == nil {
				err = w.finishHarvest(ctx, job, pending)
			}
		}()
		defer func() {
			cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), containerCloseTimeout)
			defer cancel()
			// A failed close means the container's end was never confirmed: that
			// must reach the caller, not just a log line, whatever the turns
			// themselves left.
			if closeErr := closeContainer(cctx); closeErr != nil {
				slog.WarnContext(ctx, "worker_container_close_failed", "stage_run_id", string(job.StageRunID), "error", closeErr.Error())
				err = errors.Join(err, closeErr)
			}
		}()
	}
	pending, err = w.turns(ctx, runner, invocation, contract.Invocation{N: 1, Kind: kind})
	return err
}

// removeScratch deletes the run's on-disk /scratch once its containers are gone (Exec's own
// defers close them first). A failure only leaks space the run's temp directory collection
// reclaims, so it is logged, never a run failure.
func removeScratch(ctx context.Context, job contract.Job) {
	if job.Dev == nil || job.Dev.Launch == nil || job.Dev.Launch.ScratchDir == nil {
		return
	}
	if err := os.RemoveAll(string(*job.Dev.Launch.ScratchDir)); err != nil {
		slog.WarnContext(ctx, "worker_scratch_remove_failed", "stage_run_id", string(job.StageRunID), "error", err.Error())
	}
}

// pendingHarvest is an rw-main job's done or blocked result, or the end of a run whose tree is kept
// as a partial (result nil, keepsPartialTree), held by turns until its container has closed: Exec
// harvests and writes it only then, never before.
type pendingHarvest struct {
	result *contract.EventPayloadStageRunEndedResult
	out    exitRecord
}

// containerCloseTimeout bounds how long ending a run's container may take once
// its turns are over, whatever the run's own context allowed.
const containerCloseTimeout = 30 * time.Second

// execDeliver hands a deliver job to the Deliverer its declaration names,
// with the job's one repo and the run's own workspace, and writes what it
// decided: result.json a delivery.v2 result with routing_key = status, or
// exit.json a typed failure. Neither file holds an invocation: no CLI
// process ever runs for this job.
func (w *Worker) execDeliver(ctx context.Context, job contract.Job) error {
	runDir := string(job.Paths.RunDir)
	out := exitRecord{Invocations: []contract.Invocation{}}
	spec := job.Spec.Deliver
	deliverer, ok := w.deps.Deliverers[spec.Target]
	if !ok {
		out.Failure = failure(contract.FailureClassProtocolError, "deliverer",
			"no deliverer is registered for target "+string(spec.Target), nil)
		return writeJSON(filepath.Join(runDir, exitFile), out)
	}
	repo, ok := deliverRepo(job)
	if !ok {
		out.Failure = failure(contract.FailureClassProtocolError, "repo", "the deliver job names no repo to deliver", nil)
		return writeJSON(filepath.Join(runDir, exitFile), out)
	}
	outcome, err := deliverer.Deliver(ctx, DeliverRequest{Spec: *spec, Repo: repo, Scratch: string(job.Paths.Workspace)})
	if err != nil {
		// Nothing was decided: the run's own ctx ended.
		out.Interrupted = true
		return writeJSON(filepath.Join(runDir, exitFile), out)
	}
	switch body, ok := deliveryResultBody(spec.Target, deliverer.Rejections(), outcome); {
	case !ok:
		// An undeclared reason, an outcome with none or two parts set, or a malformed
		// ref/commit: nothing a Deliverer may say, so nothing is stored (X-56).
		out.Failure = failure(contract.FailureClassProtocolError, "deliver", "the deliverer's outcome is malformed", nil)
	case body != nil:
		result := contract.EventPayloadStageRunEndedResult{
			Schema: contract.OutputContractFaroDeliveryV2, RoutingKey: contract.StageOutcome(body["status"].(string)), Body: body,
		}
		if err := writeJSON(filepath.Join(runDir, resultFile), result); err != nil {
			return err
		}
	default:
		out.Failure = failure(outcome.Failure, "deliver", "the delivery failed as "+string(outcome.Failure), nil)
	}
	return writeJSON(filepath.Join(runDir, exitFile), out)
}

// deliverRefMaxRunes bounds a delivered ref so ref@sha always fits outcome.delivery_ref (512: path
// + "@" + 40-char git_sha).
const deliverRefMaxRunes = 512 - 1 - 40

// deliveryResultBody turns outcome into a delivery.v2 result body for target, declared's the
// Deliverer's own rejection keys. ok is false for a malformed outcome (X-56): none or two of
// Delivered, Rejected and Failure set, an undeclared rejection, a ref outside 1..471 characters or
// a commit that is no 40-hex SHA. A nil body with ok true is a plain Failure: the retry ladder
// decides, and nothing is stored.
func deliveryResultBody(
	target contract.Key,
	declared []contract.Key,
	outcome DeliverOutcome,
) (contract.EventPayloadStageRunEndedResultBody, bool) {
	set := 0
	for _, is := range [3]bool{outcome.Delivered != nil, outcome.Rejected != nil, outcome.Failure != ""} {
		if is {
			set++
		}
	}
	if set != 1 {
		return nil, false
	}
	switch {
	case outcome.Delivered != nil:
		d := outcome.Delivered
		if d.Ref == "" || utf8.RuneCountInString(d.Ref) > deliverRefMaxRunes || !validGitSHA(string(d.Commit)) {
			return nil, false
		}
		return contract.EventPayloadStageRunEndedResultBody{
			"target": string(target), "status": string(contract.StageOutcomeDelivered),
			"ref": d.Ref, "commit": string(d.Commit), "recovered": d.Recovered,
			"rejection": nil, "detail": d.Detail,
		}, true
	case outcome.Rejected != nil:
		r := outcome.Rejected
		if !slices.Contains(declared, r.Reason) {
			return nil, false
		}
		return contract.EventPayloadStageRunEndedResultBody{
			"target": string(target), "status": string(contract.StageOutcomeRejected),
			"ref": nil, "commit": nil, "recovered": false,
			"rejection": string(r.Reason), "detail": r.Detail,
		}, true
	default:
		return nil, true
	}
}

// validGitSHA is common.v1's git_sha rule: exactly 40 lowercase hex digits.
func validGitSHA(s string) bool {
	if len(s) != 40 {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// deliverRepo is a deliver job's one repo, at its declaration's deliver_repo.
func deliverRepo(job contract.Job) (contract.JobReposElem, bool) {
	for _, repo := range job.Repos {
		if repo.RepoID == job.Spec.Deliver.RepoID {
			return repo, true
		}
	}
	return contract.JobReposElem{}, false
}

// turnRunnerPort is what turns needs to run one CLI process.
type turnRunnerPort interface {
	Run(ctx context.Context, invocation Invocation) (InvocationResult, error)
}

// turnRunner is the port that runs the job's CLI processes, and, for an agent
// job the AgentRuntime isolates, what ends its container once they are over.
// Exec never calls this for a deliver job.
func (w *Worker) turnRunner(job contract.Job) (turnRunnerPort, func(context.Context) error) {
	if job.Spec.Agent == nil || w.deps.AgentRuntime == nil {
		return w.deps.Process, nil
	}
	return w.deps.AgentRuntime, func(ctx context.Context) error { return w.deps.AgentRuntime.Close(ctx, job) }
}

// turns runs the CLI processes of an entered payload, record naming the first, and writes what
// they left: their raw streams, the result if one fits the stage's contract, and the exit record.
// For an rw-main job (job.Dev != nil) whose last turn settles a result that fits the stage, or
// ends in a failure that keeps its tree (keepsPartialTree), it writes nothing of that turn and
// returns it as a *pendingHarvest instead: Exec harvests and writes it once the container has
// closed. Every other outcome, rw-main or not, is written here
// as it always was, and this returns (nil, err).
func (w *Worker) turns(
	ctx context.Context,
	runner turnRunnerPort,
	invocation Invocation,
	record contract.Invocation,
) (*pendingHarvest, error) {
	job := invocation.Job
	runDir := string(job.Paths.RunDir)
	out := exitRecord{Invocations: []contract.Invocation{}}
	budget := time.Duration(job.Timeouts.WallS) * time.Second
	began := w.deps.Now()
	for {
		files, err := openStreams(runDir, record.N)
		if err != nil {
			return nil, err
		}
		invocation.Stdout, invocation.Stderr = files.stdout, files.stderr
		record.StartedAt = w.timestamp()
		got, err := runner.Run(ctx, invocation)
		if err != nil {
			// A stream that could not be kept leaves no evidence to conclude from,
			// whatever the runner made of it.
			if kept := files.close(); kept != nil {
				return nil, errors.Join(kept, err)
			}
			if ctx.Err() != nil {
				// The invocation ended because its own context did, never because
				// the runner's own command failed: that is never a typed exit.json
				// failure. A runner that isolates its turns in a container
				// confirms this by returning ctx.Err() itself; anything else is a
				// teardown it could not confirm, which must still reach the
				// caller rather than be dropped alongside the cancellation.
				out.Interrupted = true
				if writeErr := writeJSON(filepath.Join(runDir, exitFile), out); writeErr != nil {
					return nil, writeErr
				}
				if errors.Is(err, ctx.Err()) {
					return nil, nil
				}
				return nil, err
			}
			class := contract.FailureClassSpawnError
			switch {
			case errors.Is(err, ErrRefused):
				class = contract.FailureClassProtocolError
			case errors.Is(err, ErrMCPSignedOut):
				class = contract.FailureClassMcpSignedOut
			}
			out.Failure, out.Interrupted = failure(class, "process", err.Error(), nil), false
			return nil, errors.Join(err, writeJSON(filepath.Join(runDir, exitFile), out))
		}
		ended, code := w.timestamp(), contract.Int64(got.ExitCode)
		record.EndedAt, record.ExitCode = &ended, &code
		record.TerminalEvent, record.Usage, record.ModelReported = got.TerminalEvent, got.Usage, got.ModelReported
		record.SessionID, record.ReportedTotalCostUSD = got.SessionID, got.ReportedTotalCostUSD
		if got.SessionFallback != nil {
			// X-43: a resume that found no kept transcript started fresh; the
			// record says so as the initial session it actually is.
			record.Kind, record.SessionFallback = contract.InvocationKindInitial, got.SessionFallback
		}
		// The raw bytes are on disk before anything is made of them.
		if record.Stdout, record.Stderr, err = files.finish(got.Stdout, got.Stderr); err != nil {
			return nil, err
		}
		out.add(record, got)
		if ctx.Err() != nil && got.Result == nil && got.Failure == nil {
			// The payload is being stopped and the process came to nothing: its usage
			// is kept, and the run ends as one whose payload vanished would. The
			// cancellation itself is never the payload's own failure to report.
			out.Interrupted = true
			return nil, writeJSON(filepath.Join(runDir, exitFile), out)
		}
		result, cause := settle(job, got)
		if broken := w.rejections(job, got); len(broken) > 0 {
			left := budget - w.deps.Now().Sub(began)
			closed, err := exists(filepath.Join(runDir, closedFile))
			switch {
			case err != nil:
				return nil, err
			case record.Kind == contract.InvocationKindRepair || record.SessionID == nil:
				result, cause = nil, invalidOutput(job.Spec.Agent.Result.ID, got.ExitCode, broken)
			case got.Watchdog != "":
				// A fired watchdog already closed this run's container: no
				// later call may reuse or recreate it, so a repair here could only
				// fail; this turn is the run's last.
				result, cause = nil, invalidOutput(job.Spec.Agent.Result.ID, got.ExitCode, broken)
			case closed:
				// A run being stopped starts no CLI: this turn is its last, as it is.
			case left <= 0:
				result, cause = nil, failure(contract.FailureClassBudgetExhausted, "wall",
					"the wall budget ran out before a repair turn", nil)
				out.Watchdog = WatchdogWall
			default:
				out.Interrupted = true
				if err := writeJSON(filepath.Join(runDir, exitFile), out); err != nil {
					return nil, err
				}
				session, total := *record.SessionID, record.ReportedTotalCostUSD
				if record.SessionFallback != nil {
					// The turn being repaired started the fresh session this
					// record names, never the one its job asked to resume: the
					// repair's own baseline must count from that fresh session,
					// not the missing one's reported total (X-51).
					agent := *invocation.Job.Spec.Agent
					agent.Session = contract.AgentSpecSession{Mode: contract.AgentSpecSessionModeNew, SessionID: session}
					invocation.Job.Spec.Agent = &agent
				}
				if invocation, err = repairOf(invocation, session, total, broken, left); err != nil {
					return nil, err
				}
				record = contract.Invocation{N: record.N + 1, Kind: contract.InvocationKindRepair}
				continue
			}
		}
		out.Failure, out.Interrupted = cause, false
		if job.Dev != nil && (result != nil || keepsPartialTree(cause)) {
			// Held until the container closes (run-isolation): Exec harvests and
			// writes result.json and exit.json only then. A stopped run holds no
			// result and harvests its tree as a partial.
			return &pendingHarvest{result: result, out: out}, nil
		}
		if result != nil {
			if err := writeJSON(filepath.Join(runDir, resultFile), result); err != nil {
				return nil, err
			}
		}
		return nil, writeJSON(filepath.Join(runDir, exitFile), out)
	}
}

// poolName is the pool a window names, empty for the account's default one.
func poolName(w contract.LimitWindow) string {
	if w.Pool == nil {
		return ""
	}
	return *w.Pool
}

// add takes one finished CLI process into the record.
func (r *exitRecord) add(record contract.Invocation, got InvocationResult) {
	r.Invocations = append(r.Invocations, record)
	if got.Watchdog != "" {
		r.Watchdog = got.Watchdog
	}
	for _, warning := range got.Warnings {
		r.Warnings = append(slices.DeleteFunc(r.Warnings, func(old Warning) bool {
			return old.Window == warning.Window
		}), warning)
	}
	for _, reported := range got.LimitWindows {
		if i := slices.IndexFunc(r.LimitWindows, func(old contract.LimitWindow) bool {
			return old.Window == reported.Window && poolName(old) == poolName(reported)
		}); i >= 0 {
			r.LimitWindows[i] = reported
		} else {
			r.LimitWindows = append(r.LimitWindows, reported)
		}
	}
	// The pointer at collection is the last process's, from where the run's first
	// one found the file.
	next := got.Transcript
	if next != nil && r.Transcript != nil && r.Transcript.Path == next.Path {
		joined := *next
		joined.OffsetStart = min(r.Transcript.OffsetStart, next.OffsetStart)
		next = &joined
	}
	r.Transcript = next
}

func invocationOf(job contract.Job) (Invocation, error) {
	out := Invocation{Job: job}
	temp, err := prepare.TempDir(job)
	if err != nil {
		return out, err
	}
	out.Env = map[string]string{tempEnv: temp}
	if job.Spec.Agent == nil {
		return out, nil
	}
	out.Stdin, err = os.ReadFile(filepath.Join(string(job.Paths.RunDir), promptFile))
	if err != nil {
		return out, fmt.Errorf("worker: prompt: %w", err)
	}
	return out, nil
}

// errClosed refuses a payload whose run directory the worker closed.
var errClosed = errors.New("worker: the run no longer takes a payload")

// enterPayload records that the payload runs, once per run directory and never in
// a closed one. exec.json is written before the closure is looked for, and what
// concludes a run reads exec.json after closing, so one side always sees the
// other: a payload that is refused leaves no exec.json behind.
func (w *Worker) enterPayload(runDir string) error {
	process, err := w.deps.Process.Identity()
	if err != nil {
		return fmt.Errorf("worker: process identity: %w", err)
	}
	raw, err := encode(execRecord{
		Pid: process.Pid, PidStartTime: process.PidStartTime, BootID: process.BootID, StartedAt: w.timestamp(),
	})
	if err != nil {
		return err
	}
	entered := filepath.Join(runDir, execFile)
	if err := createFile(entered, raw); err != nil {
		return err
	}
	closed, err := exists(filepath.Join(runDir, closedFile))
	if err == nil && !closed {
		return nil
	}
	if err == nil {
		err = errClosed
	}
	return errors.Join(err, os.Remove(entered), syncDir(runDir))
}

// refuseJob ends a run whose job breaks job.v1 as a protocol_error naming where it breaks, so the reason reaches
// the stage run and not only the journal. The run directory is entered first: a closed one still refuses the payload.
func (w *Worker) refuseJob(runDir string, cause error) error {
	if err := w.enterPayload(runDir); err != nil {
		return errors.Join(fmt.Errorf("worker: job: %w", cause), err)
	}
	out := exitRecord{Invocations: []contract.Invocation{}, Failure: failure(contract.FailureClassProtocolError, "job", cause.Error(), nil)}
	for _, v := range decode.Violations(cause) {
		out.Failure.ValidatorErrors = append(out.Failure.ValidatorErrors,
			contract.EventPayloadStageRunEndedFailureValidatorErrorsElem{Path: v.Path, Keyword: v.Keyword})
	}
	slog.Error("worker_job_refused", "run_dir", runDir, "error", cause.Error())
	return writeJSON(filepath.Join(runDir, exitFile), out)
}

// closeEntry shuts the run directory of a prepared run to its payload, for good.
func (w *Worker) closeEntry(job contract.Job) error {
	path := filepath.Join(string(job.Paths.RunDir), closedFile)
	if closed, err := exists(path); err != nil || closed {
		return err
	}
	return writeJSON(path, closedRecord{ClosedAt: w.timestamp()})
}

// settle takes the typed outcome of a CLI process: its failure, or its result if
// it satisfies the stage's schema. Neither means the process reported nothing.
func settle(
	job contract.Job,
	got InvocationResult,
) (*contract.EventPayloadStageRunEndedResult, *contract.EventPayloadStageRunEndedFailure) {
	if got.Failure != nil {
		typed := *got.Failure
		typed.Detail = withStderr(typed.Detail, got.StderrLine)
		if typed.ValidatorErrors == nil {
			typed.ValidatorErrors = []contract.EventPayloadStageRunEndedFailureValidatorErrorsElem{}
		}
		return nil, &typed
	}
	if got.Result == nil || !got.TerminalEvent {
		return nil, nil
	}
	if broken := schemaViolations(job, *got.Result); len(broken) > 0 {
		return nil, invalidOutput(job.Spec.Agent.Result.ID, got.ExitCode, broken)
	}
	return got.Result, nil
}

func invalidOutput(
	output contract.OutputContract,
	exit int,
	broken []contract.EventPayloadStageRunEndedFailureValidatorErrorsElem,
) *contract.EventPayloadStageRunEndedFailure {
	out := failure(contract.FailureClassInvalidOutput, string(output), "the result does not satisfy the stage contract", &exit)
	out.ValidatorErrors = broken
	return out
}

// fits reports whether a result satisfies the schema of its job's stage and
// routes by the status its body states.
func fits(job contract.Job, result contract.EventPayloadStageRunEndedResult) bool {
	return len(schemaViolations(job, result)) == 0
}

// schemaViolations lists everywhere a result breaks its stage's contract: its schema's shape, the
// agent text rule and, for an agent job, the envelope's own semantic rules (option uniqueness,
// default_option membership) under the stage's decision policy, or routes by another status than
// its body states. An agent job checks once against job.Spec.Agent.Result, the schema its start
// job carried; a deliver job's delivery.v2 is faro's own and stays checked through the decoder
// registry, as before.
func schemaViolations(
	job contract.Job,
	result contract.EventPayloadStageRunEndedResult,
) []contract.EventPayloadStageRunEndedFailureValidatorErrorsElem {
	broken := func(path, keyword string) []contract.EventPayloadStageRunEndedFailureValidatorErrorsElem {
		return []contract.EventPayloadStageRunEndedFailureValidatorErrorsElem{{Path: path, Keyword: keyword}}
	}
	body, err := encode(result.Body)
	if err != nil {
		return broken("", "format")
	}
	switch {
	case job.Spec.Agent != nil && result.Schema == contract.OutputContractFaroResultProtectedEditV1:
		// Faro's own, stored by finishDropped in place of the agent's result: the rule of the outcome the agent
		// ended on must return it.
		if broken := ownViolations(result, body); len(broken) > 0 {
			return broken
		}
		rule, ok := job.Spec.Agent.Outcomes[stringOf(result.Body["outcome"])]
		if !ok || rule.ProtectedEdit == nil || *rule.ProtectedEdit != result.RoutingKey {
			return broken("/outcome", "const")
		}
	case job.Spec.Agent != nil:
		agent := job.Spec.Agent
		if result.Schema != agent.Result.ID {
			return broken("", "$schema")
		}
		sch, err := agentSchema(agent)
		if err != nil {
			return broken("", "format")
		}
		policy := agent.DecisionAutoDefault
		if broken := sch.Validate(body, policy != nil && *policy); len(broken) > 0 {
			return broken
		}
		if broken := outcomerule.Violations(agent.Outcomes, result.RoutingKey, result.Body); len(broken) > 0 {
			return broken
		}
		if agent.Result.DecisionKeys != nil {
			if broken := decisionQuestionViolations(result, agent.Result.DecisionKeys); len(broken) > 0 {
				return broken
			}
		}
	case job.Spec.Check != nil || job.Spec.Integrate != nil:
		// Faro's own, built by the worker, never an agent's: decoded strictly here, the same as a
		// deliver job's own result, so a malformed envelope never reaches recovery as a verdict.
		own := contract.OutputContractFaroResultCheckV1
		if job.Spec.Integrate != nil {
			own = contract.OutputContractFaroResultIntegrateV5
		}
		if result.Schema != own {
			return broken("", "$schema")
		}
		if broken := ownViolations(result, body); len(broken) > 0 {
			return broken
		}
	default:
		if result.Schema != contract.OutputContractFaroDeliveryV2 {
			return broken("", "$schema")
		}
		if broken := ownViolations(result, body); len(broken) > 0 {
			return broken
		}
	}
	if status, ok := result.Body["status"].(string); !ok || status != string(result.RoutingKey) {
		return broken("/status", "const")
	}
	return nil
}

// ownViolations lists where result breaks its own faro schema, decoded strictly through the registry (a failure
// before the schema looked, too large or no strict JSON, is one format error).
func ownViolations(result contract.EventPayloadStageRunEndedResult, body []byte) []contract.EventPayloadStageRunEndedFailureValidatorErrorsElem {
	_, err := decode.Decode(string(result.Schema), body)
	if err == nil {
		return nil
	}
	var out []contract.EventPayloadStageRunEndedFailureValidatorErrorsElem
	for _, v := range decode.Violations(err) {
		out = append(out, contract.EventPayloadStageRunEndedFailureValidatorErrorsElem{Path: v.Path, Keyword: v.Keyword})
	}
	if len(out) == 0 {
		return []contract.EventPayloadStageRunEndedFailureValidatorErrorsElem{{Keyword: "format"}}
	}
	return out
}

// stringOf is v as a string, empty when it is none.
func stringOf(v any) string {
	s, _ := v.(string)
	return s
}

// agentSchema is the schema an agent job's result is checked against: the registered envelope and, for a
// client-result task, the task's own schema in place of the envelope's empty output object.
func agentSchema(agent *contract.AgentSpec) (*resultschema.Schema, error) {
	file := schemaFileName(agent.Result.ID)
	if agent.Result.OutputSchema == nil {
		return resultschema.Parse(file, []byte(agent.Result.Schema))
	}
	return resultschema.ParseWithOutput(file, []byte(agent.Result.Schema), []byte(*agent.Result.OutputSchema))
}

// withClientWire hands a client-result job's CLI the schema its output is checked against: core's wire holds the
// envelope's empty output object, which would force the agent to answer with nothing.
func withClientWire(job contract.Job) (contract.Job, error) {
	agent := job.Spec.Agent
	if agent == nil || agent.Result.OutputSchema == nil {
		return job, nil
	}
	sch, err := agentSchema(agent)
	if err != nil {
		return job, err
	}
	own := *agent
	own.Result.Wire = string(sch.Wire())
	job.Spec.Agent = &own
	return job, nil
}

// decisionQuestionViolations requires the envelope question present exactly when result's own
// routing key is one of decisionKeys and absent (null or missing) on every other, the worker's
// own copy of core's validEnvelopeQuestion rule, checked from the job's pinned keys since the
// worker has no graph of its own to ask.
func decisionQuestionViolations(
	result contract.EventPayloadStageRunEndedResult, decisionKeys []contract.StageOutcome,
) []contract.EventPayloadStageRunEndedFailureValidatorErrorsElem {
	wantsQuestion := slices.Contains(decisionKeys, result.RoutingKey)
	if wantsQuestion == (result.Body["question"] != nil) {
		return nil
	}
	return []contract.EventPayloadStageRunEndedFailureValidatorErrorsElem{{Path: "/question", Keyword: "required"}}
}

// schemaFileName is the file name a result schema's id names (work_types_dir/schemas/<file>),
// which resultschema.Parse checks the id against.
func schemaFileName(id contract.OutputContract) string {
	return strings.TrimPrefix(string(id), "faro/") + ".json"
}
