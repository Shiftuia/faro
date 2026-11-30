package worker

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strconv"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
)

// Exec is the payload of a unit: it runs the CLI of the job in runDir once and
// leaves the evidence the worker collects. It uses only the Process port and the
// clock, so it needs no daemon. A run directory whose payload was already entered
// is refused, so that a CLI never runs twice for one run, and so is one the
// worker closed, so that none starts once the run is stopped or concluded.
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
	session, kind, err := adapter.Session(job)
	if err != nil {
		return err
	}
	if err := w.enterPayload(runDir); err != nil {
		return err
	}
	record := contract.Invocation{N: 1, Kind: kind, SessionID: session, StartedAt: w.timestamp()}
	got, err := w.deps.Process.Run(ctx, invocation)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		cause := failure(contract.FailureClassSpawnError, "process", nil)
		return errors.Join(err, writeJSON(filepath.Join(runDir, exitFile),
			exitRecord{Invocations: []contract.Invocation{}, Failure: cause}))
	}
	ended, code := w.timestamp(), contract.Int64(got.ExitCode)
	record.EndedAt, record.ExitCode = &ended, &code
	record.TerminalEvent, record.Usage, record.ModelReported = got.TerminalEvent, got.Usage, got.ModelReported
	// The raw bytes are on disk before anything is made of them.
	if record.Stdout, err = saveStream(runDir, record.N, "stdout", got.Stdout); err != nil {
		return err
	}
	if record.Stderr, err = saveStream(runDir, record.N, "stderr", got.Stderr); err != nil {
		return err
	}
	result, cause := settle(adapter.Output(job), got)
	if result != nil {
		if err := writeJSON(filepath.Join(runDir, resultFile), result); err != nil {
			return err
		}
	}
	return writeJSON(filepath.Join(runDir, exitFile),
		exitRecord{Invocations: []contract.Invocation{record}, Failure: cause})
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
// it satisfies the stage's contract. Neither means the process reported nothing.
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
	invalid := func() *contract.EventPayloadStageRunEndedFailure {
		code := got.ExitCode
		return failure(contract.FailureClassInvalidOutput, string(output), &code)
	}
	if !fits(output, *got.Result) {
		return nil, invalid()
	}
	return got.Result, nil
}

// fits reports whether a result satisfies the output contract of its stage and
// routes by the status its body states.
func fits(output contract.OutputContract, result contract.EventPayloadStageRunEndedResult) bool {
	if result.Schema != output {
		return false
	}
	body, err := encode(result.Body)
	if err != nil {
		return false
	}
	if _, err := decode.Decode(string(output), body); err != nil {
		return false
	}
	status, ok := result.Body["status"].(string)
	return ok && status == string(result.RoutingKey)
}
