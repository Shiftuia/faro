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
	"github.com/Shiftuia/faro/gitx"
	"github.com/Shiftuia/faro/worker/prepare"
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

// start prepares the run, waits for its capacity, starts its unit and follows it
// to its end. A later attempt starts nothing: the daemon that claimed the run
// died, so the run is followed to its own end if its unit is still active
// (X-48), or else drained.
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
		return h.followOrDrain(ctx, job)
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
		// A killed git says nothing of the contract it was reading.
		killed := errors.Is(err, gitx.ErrKilled)
		if killed {
			h.gitKilled = redactDetail(job, err.Error())
		}
		h.badContract = !killed && (errors.Is(err, prepare.ErrRepoContract) || errors.Is(err, prepare.ErrDevSettings))
		h.toolchainMissing = errors.Is(err, prepare.ErrToolchainMissing)
		h.rebaseConflict = errors.Is(err, errRebaseConflict)
		// No unit exists, so following the run ends it: as protocol_error for a
		// repo contract that cannot be applied or an unresolvable dev block, as
		// toolchain_missing for an rw-main run whose toolchain key config lacks, as
		// transient for a git that was killed or stalled, else as spawn_error.
		return h.follow(ctx, job)
	}
	submitted, err := h.spawn(ctx, job)
	if err != nil || !submitted {
		return err
	}
	return h.follow(ctx, job)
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
	temp, err := prepare.TempDir(job)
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
	h.fence.submitted = true
	if err := h.w.deps.Systemd.StartTransientUnit(ctx, spec); err != nil {
		h.warn(ctx, "worker_unit_start_ambiguous", err)
	}
	return true, nil
}

// follow watches a unit that may exist until it is over and its end is reported,
// recording the start once the unit is seen live. It yields a run being stopped to
// the stop.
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
	if now.record.State == contract.StageRunStateStopping {
		return true, nil
	}
	// A unit GetUnit alone already shows active needs no job listing: that is
	// only ever needed to tell a start still queued from one truly absent.
	switch unit, ok := h.probeUnit(ctx, job); {
	case !ok:
		return false, nil
	case unit.State == UnitActive:
		if now.record.StartedAt == nil && now.resolved() {
			return false, h.reportStarted(ctx, job, now, unit.Process, false)
		}
		return false, nil
	}
	status, ok := h.probe(ctx, job)
	switch {
	case !ok:
		return false, nil
	case !status.busy():
		return h.collect(ctx, job, now, status.unit)
	case len(status.jobs) == 0 && now.record.StartedAt == nil && now.resolved():
		return false, h.reportStarted(ctx, job, now, status.unit.Process, false)
	default:
		return false, nil
	}
}

// followOrDrain decides a restarted start of an existing run by its unit's own
// liveness, read with GetUnit alone: one found active is followed to its own
// end, never stopped or listed (X-48); otherwise today's drain takes over.
func (h *handling) followOrDrain(ctx context.Context, job contract.Job) error {
	for {
		unit, ok := h.probeUnit(ctx, job)
		if !ok {
			if err := pause(ctx, pollInterval); err != nil {
				return err
			}
			continue
		}
		if unit.State == UnitActive {
			return h.followLive(ctx, job)
		}
		return h.drain(ctx)
	}
}

// followLive watches a unit a restarted daemon found live until it is over,
// never stopping it, listing its jobs or closing its run directory itself: its
// own natural end is what the drain path would otherwise have to force.
func (h *handling) followLive(ctx context.Context, job contract.Job) error {
	delay := pollInterval
	for {
		done, err := h.followLiveOnce(ctx, job)
		switch {
		case done:
			return err
		case err != nil:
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

func (h *handling) followLiveOnce(ctx context.Context, job contract.Job) (bool, error) {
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
	if now.record.State == contract.StageRunStateStopping {
		// The run's stop owns its completion from here: this follow has nothing
		// left to do, and must never stop the unit itself.
		return true, nil
	}
	unit, ok := h.probeUnit(ctx, job)
	if !ok {
		return false, nil
	}
	if unit.State == UnitActive {
		if now.record.StartedAt == nil && now.resolved() {
			return false, h.reportStarted(ctx, job, now, unit.Process, true)
		}
		return false, nil
	}
	// The unit's own natural end, confirmed live until now, is proof enough on
	// its own: nothing here was ever stopped first, so a result this run's own
	// evidence shows is never ruled out the way a drain's unreadable one is.
	if h.found == nil {
		found := true
		h.found = &found
	}
	// The unit is no longer active: its own quiescence is recorded before the
	// result its evidence shows is collected, the same proof a drain's own
	// stop would otherwise have to produce.
	if !now.run.Quiesced {
		// A followed unit outlives the daemon generation that ran its payload,
		// which would otherwise have closed an isolated agent's container
		// itself: this close happens here too, before quiescence lets
		// capacity go, the same as a drain's own (X-48).
		if err := h.w.closeStaleContainer(ctx, job); err != nil {
			return false, err
		}
		if err := h.reportQuiesced(ctx); err != nil {
			return false, err
		}
		if now, err = h.view(ctx); err != nil || !now.run.Quiesced {
			return false, err
		}
	}
	return h.collect(ctx, job, now, unit)
}
