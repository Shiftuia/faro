package step10_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
)

type sweepState struct {
	worker.State
	runs map[contract.UUID]contract.StageRunState
	err  error
}

func (s sweepState) EndedRuns(context.Context) ([]contract.UUID, error) { return nil, nil }

// OpenGateOn answers that a gate is open on every run, so no run here ever has its workspace removed.
func (sweepState) OpenGateOn(context.Context, contract.UUID) (bool, error) { return true, nil }

func (s sweepState) StageRun(_ context.Context, id contract.UUID) (contract.StageRunRecord, error) {
	if s.err != nil {
		return contract.StageRunRecord{}, s.err
	}
	if state, ok := s.runs[id]; ok {
		return contract.StageRunRecord{ID: id, State: state}, nil
	}
	return contract.StageRunRecord{}, sql.ErrNoRows
}

// Startup removes by name each faro-<32 hex> container, stopped ones included, whose run the database does not
// hold live, and leaves a live run's, a faro- name holding no run id and every other container. Nothing is
// inspected: the name is the run. A run it cannot read fails startup before any removal (INV-3).
func TestStartupSweepRemovesOnlyStaleRunContainers(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f := preparedRun(t)
		failed := contract.UUID("0193a1b2-c3d4-7e5f-8a9b-000000000003")
		stopping := contract.UUID("0193a1b2-c3d4-7e5f-8a9b-000000000005")
		unknown := contract.UUID("0193a1b2-c3d4-7e5f-8a9b-000000000006")
		inventory := []listing{
			containerListing(runID), containerListing(failed), containerListing(stopping), containerListing(unknown),
			{ID: strings.Repeat("d", 64), Names: []string{"faro-scratch"}},
			{ID: strings.Repeat("e", 64), Names: []string{"unrelated"}},
		}
		fakeInventory(t, f.fake, inventory)
		state := sweepState{runs: map[contract.UUID]contract.StageRunState{
			runID: contract.StageRunStateRunning, stopping: contract.StageRunStateStopping,
			failed: contract.StageRunStateFailed,
		}}
		must(t, containerWorker(f.settings, worker.Dependencies{State: state}).Startup(withTimeout(t)))
		checkSweep(t, f.fake.calls(t), runName(failed), runName(unknown))
		if sawPodmanVerb(f.fake.calls(t), "inspect") {
			t.Error("the sweep inspected a container: its name alone names the run")
		}

		f.fake.put(t, "calls", "")
		fakeInventory(t, f.fake, inventory)
		state.err = errors.New("fixture state read failed")
		if err := containerWorker(f.settings, worker.Dependencies{State: state}).Startup(withTimeout(t)); err == nil {
			t.Error("startup succeeded without reading the runs its containers name")
		}
		if sawPodmanVerb(f.fake.calls(t), "rm") {
			t.Error("startup removed a container whose run it could not read")
		}
	})
}

type listing struct {
	ID     string
	Names  []string
	Labels map[string]string
}

type containerInspection struct {
	ID     string `json:"Id"`
	Name   string
	Config struct{ Labels map[string]string }
	State  struct {
		Pid     int
		Running bool
	}
}

// containerListing is run's container as Podman lists it: its name and ID, no label.
func containerListing(run contract.UUID) listing {
	name := runName(run)
	return listing{ID: fakeContainerID(name), Names: []string{name}}
}

func inspectListing(entry listing) containerInspection {
	out := containerInspection{ID: entry.ID}
	if len(entry.Names) > 0 {
		out.Name = entry.Names[0]
	}
	out.Config.Labels = entry.Labels
	return out
}

func fakeInventory(t *testing.T, f fakePodman, inventory []listing) {
	t.Helper()
	writeJSON(t, f.root+"/inventory", inventory)
}

// checkSweep requires that the only removals are forced ones of exactly the wanted names.
func checkSweep(t *testing.T, calls [][]string, wanted ...string) {
	t.Helper()
	var removed []string
	for _, call := range calls {
		args := normalizeArgs(call)
		if args[0] != "rm" {
			continue
		}
		at := slices.IndexFunc(wanted, func(name string) bool { return forcedRemove(args, name) })
		if at < 0 {
			t.Errorf("removed a container outside the stale set, by ID or without force: %q", args)
			continue
		}
		removed = append(removed, wanted[at])
	}
	slices.Sort(removed)
	slices.Sort(wanted)
	if !slices.Equal(removed, wanted) {
		t.Errorf("removed %v; want %v", removed, wanted)
	}
}

// requireRemovalByName requires exactly one forced removal, of target's name.
func requireRemovalByName(t *testing.T, calls [][]string, target listing) {
	t.Helper()
	removed := 0
	for _, call := range calls {
		if args := normalizeArgs(call); args[0] == "rm" {
			if !forcedRemove(args, target.Names[0]) {
				t.Errorf("expected the forced removal of %s by name, got %q", target.Names[0], args)
				continue
			}
			removed++
		}
	}
	if removed != 1 {
		t.Errorf("removed %s %d times, want once", target.Names[0], removed)
	}
}

// Round 2 AC-4, X-48. Recovery keeps a stale container while its unit can
// still run, follows that active unit without stopping it, and removes the
// container before a quiescence report permits the capacity to be released.
func TestRestartSweepsContainerAfterUnitQuiescence(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f := preparedRun(t)
		orphan := containerListing(runID)
		fakeInventory(t, f.fake, []listing{orphan})
		cmd := example[contract.CommandRecord](t, "command.start-job")
		cmd.Payload = contract.CommandRecordPayload{"job": f.job}
		started := contract.Timestamp(fixtureClock().Format("2006-01-02T15:04:05Z"))
		units := &recoveringUnit{t: t, fake: f.fake}
		state := &recoveringState{
			t: t, fake: f.fake, stale: orphan, unit: units,
			run:    broker.Run{ID: runID, Job: &f.job, Capacity: &broker.Observation{Status: contract.BrokerStatusHeld}},
			record: contract.StageRunRecord{ID: runID, State: contract.StageRunStateRunning, StartedAt: &started},
		}
		w := containerWorker(f.settings, worker.Dependencies{State: state, Systemd: units, Now: fixtureClock})
		ctx := withTimeout(t)
		must(t, w.Startup(ctx))
		if sawPodmanVerb(f.fake.calls(t), "rm") {
			t.Error("startup removed a container belonging to an active run")
		}
		must(t, w.Handle(ctx, cmd, 2))
		if units.stops != 0 || !state.run.Quiesced || state.record.State != contract.StageRunStateFailed {
			t.Errorf("restart must follow the active unit without stopping it (StopUnit %d), then report quiescence and end the lost run",
				units.stops)
		}
	})
}

type recoveringUnit struct {
	worker.Systemd
	t      *testing.T
	fake   fakePodman
	stops  int
	probes int
}

func (u *recoveringUnit) StopUnit(context.Context, string) error {
	u.stops++
	return nil
}

func (u *recoveringUnit) GetUnit(context.Context, string) (worker.Unit, error) {
	if u.probes < 2 && sawPodmanVerb(u.fake.calls(u.t), "rm") {
		u.t.Error("container was removed before a quiet unit was observed")
	}
	u.probes++
	if u.probes == 1 {
		return worker.Unit{State: worker.UnitActive}, nil
	}
	return worker.Unit{State: worker.UnitInactive}, nil
}

type recoveringState struct {
	worker.State
	t      *testing.T
	fake   fakePodman
	stale  listing
	unit   *recoveringUnit
	run    broker.Run
	record contract.StageRunRecord
}

func (*recoveringState) EndedRuns(context.Context) ([]contract.UUID, error) { return nil, nil }

// OpenGateOn answers that a gate is open on every run, so no run here ever has its workspace removed.
func (*recoveringState) OpenGateOn(context.Context, contract.UUID) (bool, error) { return true, nil }

func (s *recoveringState) BrokerRun(context.Context, contract.UUID) (broker.Run, error) {
	return s.run, nil
}

func (s *recoveringState) StageRun(_ context.Context, id contract.UUID) (contract.StageRunRecord, error) {
	if id == s.run.ID {
		return s.record, nil
	}
	return contract.StageRunRecord{}, sql.ErrNoRows
}

func (*recoveringState) ClearAlert(context.Context, contract.AlertKind, string) error { return nil }

func (s *recoveringState) Submit(_ context.Context, report contract.EventRecord) error {
	if report.Kind == contract.EventKindStageRunUnitQuiesced {
		if s.unit.probes < 2 {
			s.t.Error("reported unit quiescence before observing a quiet unit")
		}
		requireRemovalByName(s.t, s.fake.calls(s.t), s.stale)
		listed, err := fakeListings(s.fake.root, "inventory")
		must(s.t, err)
		if slices.ContainsFunc(listed, func(entry listing) bool { return entry.ID == s.stale.ID }) {
			s.t.Error("stale container still exists at the capacity-release boundary")
		}
		s.run.Quiesced = true
		return nil
	}
	if report.Kind == contract.EventKindStageRunEnded {
		var end contract.EventPayloadStageRunEnded
		raw, err := json.Marshal(report.Payload)
		must(s.t, err)
		must(s.t, json.Unmarshal(raw, &end))
		if end.Failure == nil || end.Failure.Class != contract.FailureClassLost || !s.run.Quiesced {
			s.t.Errorf("restart ended without quiescence and a lost failure: %+v", end)
		}
		s.record.State = contract.StageRunState(end.State)
		return nil
	}
	s.t.Errorf("unexpected restart report %s", report.Kind)
	return nil
}
