package step6_test

// dev.repo v13 through the writer (task 17744): the scheduler places a task at the entry its pinned declaration names
// for its tier, design for an M task and write_tests for an S task, and the design's note reaches the next agent job
// as inputs.context in its start job.

import (
	"database/sql"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
)

// note is the design note of the M task's design run.
const note = "# Design\n\nThe declaration owns tier routing; core reads the pinned graph.\n"

// designDone is a faro/result.design.v1 done result holding note.
func designDone(note string) func(contract.UUID) object {
	return func(contract.UUID) object {
		return object{"schema": "faro/result.design.v1", "routing_key": "done", "body": object{"status": "done",
			"summary": "Designed the change.", "design_md": note, "question": nil, "found": list()}, "tree_sha": nil}
	}
}

// newTierFlow is a devFlow on the shipped dev.repo, which must be v13, whose task is of tier; it schedules the task
// and requires its one run at entry.
func newTierFlow(t *testing.T, tier string, entry string) *devFlow {
	t.Helper()
	d := newDevFlowSpec(t, shipped.AllWorkTypes(t), "dev.repo", func(spec object) { spec["tier"] = tier })
	if v := scalar[int](t, d.f.peer, `SELECT w.version FROM tasks t JOIN work_types w ON w.sha256=t.work_type_sha256
		WHERE t.id=?`, d.task); v != 13 {
		t.Fatalf("the task pins dev.repo v%d, want the shipped v13", v)
	}
	must(t, d.e.Schedule(t.Context()))
	if got := scalar[string](t, d.f.peer, "SELECT group_concat(stage) FROM stage_runs WHERE task_id=?", d.task); got != entry {
		t.Fatalf("a tier %s task's runs are at %q after scheduling, want one at %s", tier, got, entry)
	}
	return d
}

// startJobField is the JSON at path in p's start job, NULL when absent.
func (d *devFlow) startJobField(p pendingRun, path string) sql.NullString {
	d.t.Helper()
	return scalar[sql.NullString](d.t, d.f.peer, "SELECT json_extract(payload_json, ?) FROM outbox WHERE id=?", path, p.cmd)
}

// AC-1: an M task is scheduled at design, a read-only architect run, and the note it ends done with is in the
// write_tests start job that follows, as inputs.context.
func TestTheWriterRunsAnMDevRepoTasksDesignFirstAndHandsItsNoteOn(t *testing.T) {
	d := newTierFlow(t, "M", "design")
	design := d.claim("design")
	if got := d.startJobField(design, "$.job.spec.agent.role"); got.String != "architect" {
		t.Fatalf("design start job role %q, want architect", got.String)
	}
	if got := d.startJobField(design, "$.job.workspace_kind"); got.String != "ro-main" {
		t.Fatalf("design start job workspace %q, want ro-main", got.String)
	}
	must(t, d.e.Submit(t.Context(), d.ended(design, designDone(note)(design.run))))
	if got := d.runState(design.run); got != "succeeded/-" {
		t.Fatalf("design run %s, want succeeded", got)
	}
	tests := d.claim("write_tests")
	if got := d.startJobField(tests, "$.job.spec.agent.inputs.context[0].stage_run_id"); got.String != string(design.run) {
		t.Fatalf("write_tests context run %q, want the design run %s", got.String, design.run)
	}
	if got := d.startJobField(tests, "$.job.spec.agent.inputs.context[0].body.design_md"); got.String != note {
		t.Fatalf("write_tests context note %q, want %q", got.String, note)
	}
}

// AC-2: an S task is scheduled at write_tests, as before v13, and its start job carries no context.
func TestTheWriterRunsAnSDevRepoTaskFromWriteTests(t *testing.T) {
	d := newTierFlow(t, "S", "write_tests")
	tests := d.claim("write_tests")
	if got := d.startJobField(tests, "$.job.spec.agent.inputs.context"); got.Valid {
		t.Fatalf("write_tests start job context %s, want none", got.String)
	}
}
