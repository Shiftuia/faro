package worker

import (
	"context"
	"errors"
	"maps"
	"path/filepath"
	"strings"
	"time"

	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
)

// startJob decodes the job of a start command, failing closed.
func startJob(cmd contract.CommandRecord) (contract.Job, error) {
	payload, err := decodePayload[contract.CommandPayloadStartJob](
		"faro/command.v1#/$defs/payload/start_job", cmd.Payload)
	if err != nil {
		return contract.Job{}, err
	}
	if cmd.StageRunID == nil || payload.Job.StageRunID != *cmd.StageRunID {
		return contract.Job{}, errors.New("worker: command " + string(cmd.ID) + " carries the job of another run")
	}
	return payload.Job, nil
}

func decodePayload[T any](schema string, payload any) (T, error) {
	var zero T
	raw, err := encode(payload)
	if err != nil {
		return zero, err
	}
	return decodeAs[T](schema, raw)
}

func decodeAs[T any](schema string, raw []byte) (T, error) {
	var zero T
	decoded, err := decode.Decode(schema, raw)
	if err != nil {
		return zero, err
	}
	typed, ok := decoded.(*T)
	if !ok {
		return zero, errors.New("worker: " + schema + ": unexpected decoded type")
	}
	return *typed, nil
}

// start recovers what an earlier attempt of the command left, and otherwise
// prepares the run, waits for its capacity and starts its unit. It then follows
// the unit to its end.
func (h *handling) start(ctx context.Context) error {
	job, err := startJob(h.cmd)
	if err != nil {
		return err
	}
	now, err := h.view(ctx)
	if err != nil {
		return err
	}
	over, err := now.over()
	if err != nil {
		return err
	}
	if over {
		return h.w.writeManifest(ctx, job)
	}
	if h.attempt > 1 {
		// Only a run with no trace of a start may be started again.
		started, err := h.leftStarted(ctx, job, now)
		if err != nil {
			return err
		}
		if started {
			return h.follow(ctx, job)
		}
	}
	if !now.run.Accepts() {
		// The run's stop, or its next observation, takes it from here.
		return nil
	}
	if err := h.prepare(ctx, job); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, errStopped) {
			return nil
		}
		h.warn(ctx, "worker_prepare_failed", err)
		// No unit exists, so following the run ends it as spawn_error.
		return h.follow(ctx, job)
	}
	submitted, err := h.spawn(ctx, job)
	if err != nil || !submitted {
		return err
	}
	return h.follow(ctx, job)
}

// leftStarted reports whether an earlier attempt got as far as a unit: the start
// is recorded, the payload was entered, the service manager still knows the unit
// or a job of it, or the run directory was already closed to a payload. It waits
// until the service manager answers.
func (h *handling) leftStarted(ctx context.Context, job contract.Job, now view) (bool, error) {
	if now.record.StartedAt != nil {
		return true, nil
	}
	for {
		status, ok := h.probe(ctx, job)
		if ok {
			entered, err := exists(filepath.Join(string(job.Paths.RunDir), execFile))
			if err != nil {
				return false, err
			}
			closed, err := exists(filepath.Join(string(job.Paths.RunDir), closedFile))
			return entered || closed || status.busy() || status.unit.State != UnitAbsent, err
		}
		if err := pause(ctx, pollInterval); err != nil {
			return false, err
		}
	}
}

// spawn waits until the broker holds the run's capacity and submits the unit. It
// reports false when the run stopped accepting a start, or a stop came first.
func (h *handling) spawn(ctx context.Context, job contract.Job) (bool, error) {
	for {
		now, err := h.view(ctx)
		switch {
		case err != nil:
			h.warn(ctx, "worker_launch_unavailable", err)
		case !now.run.Accepts():
			// The engine can end a run under a waiting start, and no command is left
			// to write its manifest then.
			over, err := now.over()
			if err != nil || !over {
				return false, err
			}
			return false, h.w.writeManifest(ctx, job)
		case now.run.Capacity != nil && now.run.Capacity.Status == contract.BrokerStatusHeld:
			spec, err := h.launch(ctx, job, now.run)
			if err == nil {
				return h.submitUnit(ctx, spec)
			}
			h.warn(ctx, "worker_launch_unavailable", err)
		}
		if err := pause(ctx, pollInterval); err != nil {
			return false, err
		}
	}
}

// launch builds the unit of a held run.
func (h *handling) launch(ctx context.Context, job contract.Job, run broker.Run) (UnitSpec, error) {
	runDir := string(job.Paths.RunDir)
	payload := []string{h.w.deps.Executable, "worker", "exec", runDir}
	launch, err := h.w.deps.Launcher.Launch(ctx, run, payload)
	if err != nil {
		return UnitSpec{}, err
	}
	// A wrapper's refusal must be readable after a restart too.
	if err := writeJSON(filepath.Join(runDir, launchFile), launchRecord{Exits: launch.Exits}); err != nil {
		return UnitSpec{}, err
	}
	temp, err := tempDir(job)
	if err != nil {
		return UnitSpec{}, err
	}
	return unitSpec(job, launch, temp), nil
}

func unitName(job contract.Job) string {
	return "faro-R" + strings.ReplaceAll(string(job.StageRunID), "-", "") + ".service"
}

func unitSpec(job contract.Job, launch broker.Launch, temp string) UnitSpec {
	env := maps.Clone(launch.Env)
	if env == nil {
		env = map[string]string{}
	}
	env[tempEnv] = temp
	launch.Env = env
	seconds := func(n int) time.Duration { return time.Duration(n) * time.Second }
	return UnitSpec{
		Name: unitName(job), Launch: launch, StopGrace: seconds(job.Timeouts.StopGraceS),
		// Above the wall budget the payload enforces, with room for it to end.
		RuntimeMax: seconds(job.Timeouts.WallS) + seconds(job.Timeouts.ExitGraceS) + seconds(job.Timeouts.StopGraceS),
	}
}

// submitUnit checks and submits the unit under the run's spawn mutex, so that no
// unit is submitted once the run's stop has passed it. A failed submission is
// ambiguous and counts as submitted: following the unit finds out.
func (h *handling) submitUnit(ctx context.Context, spec UnitSpec) (bool, error) {
	unlock, err := h.fence.lock(ctx)
	if err != nil {
		return false, err
	}
	defer unlock()
	if err := ctx.Err(); err != nil || h.fence.stopped {
		return false, err
	}
	if err := h.w.deps.Systemd.StartTransientUnit(ctx, spec); err != nil {
		h.warn(ctx, "worker_unit_start_ambiguous", err)
	}
	return true, nil
}

// follow watches a unit that may exist until it is over and its end is reported,
// recording the start once the unit is seen live. A run being stopped is still
// followed: only the dispatch of its stop, which cancels ctx, takes it over.
func (h *handling) follow(ctx context.Context, job contract.Job) error {
	delay := pollInterval
	for {
		done, err := h.followOnce(ctx, job)
		switch {
		case done:
			return err
		case err != nil:
			// A report that cannot be recorded now is made again.
			h.warn(ctx, "worker_follow_failed", err)
			delay = min(2*delay, maxDelay)
		default:
			delay = pollInterval
		}
		if err := pause(ctx, delay); err != nil {
			return err
		}
	}
}

func (h *handling) followOnce(ctx context.Context, job contract.Job) (bool, error) {
	now, err := h.view(ctx)
	if err != nil {
		return false, err
	}
	over, err := now.over()
	if err != nil {
		return false, err
	}
	if over {
		return true, h.w.writeManifest(ctx, job)
	}
	status, ok := h.probe(ctx, job)
	switch {
	case !ok:
		return false, nil
	case !status.busy():
		return h.collect(ctx, job, now, status.unit)
	case len(status.jobs) == 0 && now.record.StartedAt == nil && now.resolved():
		return false, h.reportStarted(ctx, job, now, status.unit.Process, h.attempt > 1)
	default:
		return false, nil
	}
}
