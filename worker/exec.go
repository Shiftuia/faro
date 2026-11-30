package worker

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
)

// Exec is the payload of a unit: it runs the CLI of the job in runDir, once and,
// to repair an output that breaks the stage's contract, once more, and leaves the
// evidence the worker collects. It uses only the Process port, the clock and the
// contract's rules, so it needs no daemon. A run directory whose payload was
// already entered is refused, so that a stage's CLI never starts over for one run,
// and so is one the worker closed, so that none starts once the run is stopped or
// concluded.
func (w *Worker) Exec(ctx context.Context, runDir string) error {
	if own, err := isDir(runDir); err != nil || !own {
		return errors.Join(errors.New("worker: "+runDir+" is not a directory reached without a link"), err)
	}
	raw, err := os.ReadFile(filepath.Join(runDir, jobFile))
	if err != nil {
		return fmt.Errorf("worker: job: %w", err)
	}
	job, err := decodeAs[contract.Job]("faro/job.v1", raw)
	if err != nil {
		return fmt.Errorf("worker: job: %w", err)
	}
	if string(job.Paths.RunDir) != runDir {
		return errors.New("worker: the job of " + runDir + " names another run directory")
	}
	adapter, err := adapterFor(job)
	if err != nil {
		return err
	}
	invocation, err := invocationOf(job, adapter)
	if err != nil {
		return err
	}
	if agent := job.Spec.Agent; agent != nil {
		// The route says how the run authenticates, never which runner carries it.
		invocation.RunnerID, invocation.CredentialMode = w.runner(), string(agent.Route.CLI)
	}
	session, kind, err := adapter.Session(job)
	if err != nil {
		return err
	}
	if err := w.enterPayload(runDir); err != nil {
		return err
	}
	return w.turns(ctx, adapter.Output(job), invocation, contract.Invocation{N: 1, Kind: kind, SessionID: session})
}

func (w *Worker) runner() string {
	if w.deps.Runner != "" {
		return w.deps.Runner
	}
	return defaultRunner
}

// turns runs the CLI processes of an entered payload, record naming the first, and
// writes what they left: their raw streams, the result if one fits the stage's
// contract, and the exit record.
func (w *Worker) turns(
	ctx context.Context,
	output contract.OutputContract,
	invocation Invocation,
	record contract.Invocation,
) error {
	job := invocation.Job
	runDir := string(job.Paths.RunDir)
	out := exitRecord{Invocations: []contract.Invocation{}}
	budget := time.Duration(job.Timeouts.WallS) * time.Second
	began := w.deps.Now()
	for {
		record.StartedAt = w.timestamp()
		got, err := w.deps.Process.Run(ctx, invocation)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			class := contract.FailureClassSpawnError
			if errors.Is(err, ErrRefused) {
				class = contract.FailureClassProtocolError
			}
			out.Failure, out.Interrupted = failure(class, "process", nil), false
			return errors.Join(err, writeJSON(filepath.Join(runDir, exitFile), out))
		}
		ended, code := w.timestamp(), contract.Int64(got.ExitCode)
		record.EndedAt, record.ExitCode = &ended, &code
		record.TerminalEvent, record.Usage, record.ModelReported = got.TerminalEvent, got.Usage, got.ModelReported
		if got.SessionID != nil {
			record.SessionID = got.SessionID
		}
		// The raw bytes are on disk before anything is made of them.
		if record.Stdout, err = saveStream(runDir, record.N, "stdout", got.Stdout); err != nil {
			return err
		}
		if record.Stderr, err = saveStream(runDir, record.N, "stderr", got.Stderr); err != nil {
			return err
		}
		out.add(record, got)
		if ctx.Err() != nil && got.Result == nil && got.Failure == nil {
			// The payload is being stopped and the process came to nothing: its usage
			// is kept, and the run ends as one whose payload vanished would.
			out.Interrupted = true
			if err := writeJSON(filepath.Join(runDir, exitFile), out); err != nil {
				return err
			}
			return ctx.Err()
		}
		result, cause := settle(output, got)
		if broken := w.rejections(job, got); len(broken) > 0 {
			left := budget - w.deps.Now().Sub(began)
			closed, err := exists(filepath.Join(runDir, closedFile))
			switch {
			case err != nil:
				return err
			case record.Kind == contract.InvocationKindRepair || record.SessionID == nil:
				result, cause = nil, invalidOutput(output, got.ExitCode, broken)
			case closed:
				// A run being stopped starts no CLI: this turn is its last, as it is.
			case left <= 0:
				result, cause = nil, failure(contract.FailureClassBudgetExhausted, "wall", nil)
				out.Watchdog = WatchdogWall
			default:
				out.Interrupted = true
				if err := writeJSON(filepath.Join(runDir, exitFile), out); err != nil {
					return err
				}
				if invocation, err = repairOf(invocation, *record.SessionID, broken, left); err != nil {
					return err
				}
				record = contract.Invocation{
					N: record.N + 1, Kind: contract.InvocationKindRepair, SessionID: record.SessionID,
				}
				continue
			}
		}
		if result != nil {
			if err := writeJSON(filepath.Join(runDir, resultFile), result); err != nil {
				return err
			}
		}
		out.Failure, out.Interrupted = cause, false
		return writeJSON(filepath.Join(runDir, exitFile), out)
	}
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

func invocationOf(job contract.Job, adapter StageAdapter) (Invocation, error) {
	out := Invocation{Job: job}
	temp, err := tempDir(job)
	if err != nil {
		return out, err
	}
	out.Env = map[string]string{tempEnv: temp}
	maps.Copy(out.Env, adapter.Env(job))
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

// closeEntry shuts the run directory of a prepared run to its payload, for good.
func (w *Worker) closeEntry(job contract.Job) error {
	path := filepath.Join(string(job.Paths.RunDir), closedFile)
	if closed, err := exists(path); err != nil || closed {
		return err
	}
	return writeJSON(path, closedRecord{ClosedAt: w.timestamp()})
}

func saveStream(runDir string, n int, name string, data []byte) (contract.FileRef, error) {
	file := "inv-" + strconv.Itoa(n) + "." + name
	if err := writeFile(filepath.Join(runDir, file), data); err != nil {
		return contract.FileRef{}, err
	}
	return contract.FileRef{
		Path:   contract.RelPath("runs/" + filepath.Base(runDir) + "/" + file),
		SHA256: digest(data), Bytes: len(data),
	}, nil
}

// settle takes the typed outcome of a CLI process: its failure, or its result if
// it satisfies the stage's schema. Neither means the process reported nothing.
func settle(
	output contract.OutputContract,
	got InvocationResult,
) (*contract.EventPayloadStageRunEndedResult, *contract.EventPayloadStageRunEndedFailure) {
	if got.Failure != nil {
		typed := *got.Failure
		if typed.ValidatorErrors == nil {
			typed.ValidatorErrors = []contract.EventPayloadStageRunEndedFailureValidatorErrorsElem{}
		}
		return nil, &typed
	}
	if got.Result == nil || !got.TerminalEvent {
		return nil, nil
	}
	if broken := schemaViolations(output, *got.Result); len(broken) > 0 {
		return nil, invalidOutput(output, got.ExitCode, broken)
	}
	return got.Result, nil
}

func invalidOutput(
	output contract.OutputContract,
	exit int,
	broken []contract.EventPayloadStageRunEndedFailureValidatorErrorsElem,
) *contract.EventPayloadStageRunEndedFailure {
	out := failure(contract.FailureClassInvalidOutput, string(output), &exit)
	out.ValidatorErrors = broken
	return out
}

// fits reports whether a result satisfies the output contract of its stage and
// routes by the status its body states.
func fits(output contract.OutputContract, result contract.EventPayloadStageRunEndedResult) bool {
	return len(schemaViolations(output, result)) == 0
}

// schemaViolations lists where a result breaks the schema of the stage's output
// contract, or routes by another status than its body states.
func schemaViolations(
	output contract.OutputContract,
	result contract.EventPayloadStageRunEndedResult,
) []contract.EventPayloadStageRunEndedFailureValidatorErrorsElem {
	broken := func(path, keyword string) []contract.EventPayloadStageRunEndedFailureValidatorErrorsElem {
		return []contract.EventPayloadStageRunEndedFailureValidatorErrorsElem{{Path: path, Keyword: keyword}}
	}
	if result.Schema != output {
		return broken("", "$schema")
	}
	body, err := encode(result.Body)
	if err != nil {
		return broken("", "format")
	}
	if _, err := decode.Decode(string(output), body); err != nil {
		var out []contract.EventPayloadStageRunEndedFailureValidatorErrorsElem
		for _, v := range decode.Violations(err) {
			out = append(out, broken(v.Path, v.Keyword)...)
		}
		if len(out) == 0 {
			// Refused before the schema looked: too large, or no strict JSON.
			return broken("", "format")
		}
		return out
	}
	if status, ok := result.Body["status"].(string); !ok || status != string(result.RoutingKey) {
		return broken("/status", "const")
	}
	return nil
}
