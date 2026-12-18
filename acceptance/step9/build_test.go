package step9_test

import (
	"encoding/json"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// writerBuild is the fake build the writer lab's worker runs as: a pseudo-version
// of a dirty tree and the commit it was built from.
var writerBuild = contract.FaroBuild{Version: "v1.4.1-0.20261218090000-aaaaaaaaaaaa+dirty", Commit: writerRevision}

// TestAStartedRunRecordsTheFaroBuildThatRanIt pins AC-2: the worker's build
// (version and commit) rides on the run's stage_run.started, the writer keeps it
// on the run, the stage-run read gives it as faro_build, and the run manifest's
// faro_revision is its commit.
func TestAStartedRunRecordsTheFaroBuildThatRanIt(t *testing.T) {
	requireLinuxRunner(t)
	withProductionRunner(t, func(t *testing.T) {
		f := fakeClaude(t, replay{stdout: withSession(research(t, fixture(t, "resume-ok")), "a1", "__FARO_SESSION__"), bindSession: true})
		b := newWriterLab(t, f, false)
		cmd, job := b.claim(1, 1)
		units := &unitFake{}
		must(t, b.worker(&observedWriter{Engine: b.engine}, units, bind().process).Handle(f.testContext(t), cmd, 1))
		must(t, units.err)

		record := b.run(job)
		eq(t, "run state", record.State, contract.StageRunStateSucceeded)
		if record.FaroBuild == nil || *record.FaroBuild != writerBuild {
			t.Fatalf("stage run faro_build = %+v, want %+v", record.FaroBuild, writerBuild)
		}

		var raw string
		must(t, b.db.QueryRowContext(t.Context(),
			"SELECT payload_json FROM events WHERE kind = 'stage_run.started' AND stage_run_id = ?", job.StageRunID).Scan(&raw))
		var started contract.EventPayloadStageRunStarted
		must(t, json.Unmarshal([]byte(raw), &started))
		if started.FaroBuild == nil || *started.FaroBuild != writerBuild {
			t.Fatalf("stage_run.started faro_build = %+v, want %+v", started.FaroBuild, writerBuild)
		}

		var saved contract.RunManifest
		must(t, json.Unmarshal(read(t, runFile(job, "manifest.json")), &saved))
		eq(t, "manifest faro_revision", saved.FaroRevision, writerBuild.Commit)
	})
}
