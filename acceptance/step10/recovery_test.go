package step10_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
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

func (s sweepState) StageRun(_ context.Context, id contract.UUID) (contract.StageRunRecord, error) {
	if s.err != nil {
		return contract.StageRunRecord{}, s.err
	}
	if state, ok := s.runs[id]; ok {
		return contract.StageRunRecord{ID: id, State: state}, nil
	}
	return contract.StageRunRecord{}, sql.ErrNoRows
}

// AC-4. Sweep daemon generations and preserve active owners and other workloads.
func TestStartupSweepsOrphanContainers(t *testing.T) {
	withAdapter(t, func(t *testing.T) {
		f := preparedRun(t)
		terminal := contract.UUID("0193a1b2-c3d4-7e5f-8a9b-000000000003")
		activeOld := contract.UUID("0193a1b2-c3d4-7e5f-8a9b-000000000005")
		unknown := contract.UUID("0193a1b2-c3d4-7e5f-8a9b-000000000006")
		olderDaemon := contract.UUID("0193a1b2-c3d4-7e5f-8a9b-000000000010")
		fakeInventory(t, f.fake, []listing{
			containerListing(runID, instanceID), containerListing(terminal, instanceID),
			containerListing(unknown, olderDaemon), containerListing(activeOld, olderDaemon),
			{ID: strings.Repeat("d", 64), Names: []string{"unrelated"}, Labels: map[string]string{}},
		})
		state := sweepState{runs: map[contract.UUID]contract.StageRunState{
			runID: contract.StageRunStateRunning, activeOld: contract.StageRunStateStopping,
			terminal: contract.StageRunStateFailed,
		}}
		w := containerWorker(f.settings, worker.Dependencies{State: state})
		must(t, w.Startup(withTimeout(t)))
		checkSweep(t, f.fake.calls(t), runName(terminal), runName(unknown))

		f.fake.put(t, "calls", "")
		state.runs[activeOld] = contract.StageRunStateStopped
		fakeInventory(t, f.fake, []listing{containerListing(runID, instanceID), containerListing(activeOld, olderDaemon)})
		must(t, w.Startup(withTimeout(t)))
		checkSweep(t, f.fake.calls(t), runName(activeOld))
	})
}

// AC-4. An unknown ownership result cannot authorize a destructive sweep.
// INV-3
func TestStartupRefusesUnverifiedContainerOwnership(t *testing.T) {
	withAdapter(t, func(t *testing.T) {
		f := preparedRun(t)
		fakeInventory(t, f.fake, []listing{containerListing(runID, instanceID)})
		state := sweepState{err: errors.New("fixture state read failed")}
		w := containerWorker(f.settings, worker.Dependencies{State: state})
		if err := w.Startup(withTimeout(t)); err == nil {
			t.Error("startup succeeded without verifying container ownership")
		}
		for _, args := range f.fake.calls(t) {
			if normalizeArgs(args)[0] == "rm" {
				t.Errorf("removed a container with an unknown owner: %q", args)
			}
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

func containerListing(run, instance contract.UUID) listing {
	name := runName(run)
	return listing{ID: fakeContainerID(name), Names: []string{name}, Labels: map[string]string{
		"faro.run": string(run), "faro.instance": string(instance), "faro.deployment": string(deploymentID),
	}}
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

func checkSweep(t *testing.T, calls [][]string, wanted ...string) {
	t.Helper()
	var removed []string
	for _, call := range calls {
		args := normalizeArgs(call)
		if args[0] != "rm" {
			continue
		}
		matched := false
		for _, name := range wanted {
			hex := strings.TrimPrefix(name, "faro-")
			if forcedRemove(args, name) || forcedRemove(args, hex+hex) {
				matched = true
				removed = append(removed, name)
			}
		}
		if !matched {
			t.Errorf("removed a container outside the orphan set or without force: %q", args)
		}
	}
	slices.Sort(removed)
	slices.Sort(wanted)
	if !slices.Equal(removed, wanted) {
		t.Errorf("removed %v; want %v", removed, wanted)
	}
}

// Round 2 AC-4. A listing is only a candidate for removal. Inspect it,
// require both valid labels, then remove the verified immutable ID.
func TestStartupSweepsOnlyInspectedOwnedContainers(t *testing.T) {
	withAdapter(t, func(t *testing.T) {
		f := preparedRun(t)
		orphan := containerListing(runID, instanceID)
		missingInstance := containerListing("0193a1b2-c3d4-7e5f-8a9b-000000000003", instanceID)
		delete(missingInstance.Labels, "faro.instance")
		invalidInstance := containerListing("0193a1b2-c3d4-7e5f-8a9b-000000000004", "not-an-instance-id")
		invalidRun := containerListing("0193a1b2-c3d4-7e5f-8a9b-000000000005", instanceID)
		invalidRun.Labels["faro.run"] = "not-a-run-id"
		changed := containerListing("0193a1b2-c3d4-7e5f-8a9b-000000000006", instanceID)
		fakeInventory(t, f.fake, []listing{orphan, missingInstance, invalidInstance, invalidRun, changed})
		changed.Labels = map[string]string{"faro.run": changed.Labels["faro.run"]}
		writeJSON(t, filepath.Join(f.fake.root, "inspect-inventory"), []listing{orphan, missingInstance, invalidInstance, invalidRun, changed})

		w := containerWorker(f.settings, worker.Dependencies{State: sweepState{}})
		must(t, w.Startup(withTimeout(t)))
		requireInspectedRemoval(t, f.fake.calls(t), orphan)
	})
}

func requireInspectedRemoval(t *testing.T, calls [][]string, target listing) {
	t.Helper()
	inspected, removed := false, 0
	for _, call := range calls {
		args := normalizeArgs(call)
		switch args[0] {
		case "inspect":
			if slices.Contains(args, target.ID) || slices.Contains(args, target.Names[0]) {
				inspected = true
			}
		case "rm":
			if !inspected || !forcedRemove(args, target.ID) {
				t.Errorf("expected removal of %s only after inspection, got %q", target.ID, args)
				continue
			}
			removed++
		}
	}
	if removed != 1 {
		t.Errorf("removed the inspected container by ID %d times, want once", removed)
	}
}

// Round 2 AC-4, X-48. Recovery keeps a stale container while its unit can
// still run, follows that active unit without stopping it, and removes the
// container before a quiescence report permits the capacity to be released.
func TestRestartSweepsContainerAfterUnitQuiescence(t *testing.T) {
	withAdapter(t, func(t *testing.T) {
		f := preparedRun(t)
		orphan := containerListing(runID, "0193a1b2-c3d4-7e5f-8a9b-000000000007")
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
		requireInspectedRemoval(s.t, s.fake.calls(s.t), s.stale)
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
