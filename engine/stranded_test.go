package engine

import (
	"database/sql"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/notify"
)

func engineOver(t *testing.T, db *sql.DB, now *time.Time) *Engine {
	t.Helper()
	return New(db, historyConfig, researchRoles(""), func() time.Time { return *now }, nil)
}

func strandedAt(t *testing.T, e *Engine, first time.Time, stranded bool, now time.Time) (since time.Time, ok bool) {
	t.Helper()
	err := e.commit(t.Context(), func(w *writer) (err error) {
		since, ok, err = w.strandedStart(t.Context(), first, stranded, now)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return since, ok
}

// The outage's start is the first sighting's: a later sighting that computes a
// later start (a task that began waiting mid-outage, a quota window observed
// again), a restart and a pass inside the delay all keep it, and only the end
// of the outage lets the next one start afresh.
func TestStrandedStartSurvivesWhatTheOutageSees(t *testing.T) {
	db := historyDB(t, storedDeclaration(t, func(_, _ map[string]any) {}))
	now := time.Date(2026, 12, 13, 1, 0, 0, 0, time.UTC)
	e := engineOver(t, db, &now)
	start := now.Add(-5 * time.Minute)

	if since, ok := strandedAt(t, e, start, true, now); !ok || !since.Equal(start) {
		t.Fatalf("first sighting: since %v ok %v, want %v", since, ok, start)
	}
	now = now.Add(20 * time.Minute)
	if since, _ := strandedAt(t, e, now, true, now); !since.Equal(start) {
		t.Errorf("a run waiting from minute 20 moved the start to %v", since)
	}
	now = now.Add(9 * time.Minute)
	restarted := engineOver(t, db, &now)
	if since, _ := strandedAt(t, restarted, now, true, now); !since.Equal(start) {
		t.Errorf("a restart at minute 29 moved the start to %v", since)
	}

	if _, ok := strandedAt(t, restarted, time.Time{}, false, now); ok {
		t.Errorf("no outage reported as stranded")
	}
	now = now.Add(time.Hour)
	if since, _ := strandedAt(t, restarted, now, true, now); !since.Equal(now) {
		t.Errorf("the next outage starts at %v, want %v", since, now)
	}
}

// A first sighting never starts in the future of the pass that makes it.
func TestStrandedStartIsNeverAfterNow(t *testing.T) {
	db := historyDB(t, storedDeclaration(t, func(_, _ map[string]any) {}))
	now := time.Date(2026, 12, 13, 1, 0, 0, 0, time.UTC)
	if since, _ := strandedAt(t, engineOver(t, db, &now), now.Add(time.Hour), true, now); !since.Equal(now) {
		t.Errorf("since %v, want %v", since, now)
	}
}

// A task that left running for a gate or the queue and came back is stuck in
// its stage from the claim, not from the stage run it had before the gate; a
// task claimed long ago and retried in the stage counts from the first run.
func TestStuckStageCountsFromTheLatestClaim(t *testing.T) {
	db := historyDB(t, storedDeclaration(t, func(_, _ map[string]any) {}))
	for _, q := range []string{
		`INSERT INTO ref_event_kinds(value, origin, added_seq) VALUES ('stage_run.created', 'fixture', 1), ('task.state_changed', 'fixture', 1)`,
		`INSERT INTO ref_stage_kinds(value, origin, added_seq) VALUES ('execute', 'fixture', 1)`,
		`INSERT INTO ref_failure_classes(value, origin, added_seq) VALUES ('transient', 'fixture', 1)`,
		`UPDATE tasks SET state = 'running', current_stage = 'implement'`,
		`INSERT INTO events(id, ts, kind, task_id, actor_kind, actor_id, payload_json)
 VALUES ('0193a1b2-c3d4-7e5f-8a9b-000000000011', '2026-12-01T00:00:00.000000000Z', 'stage_run.created', '` + historyTask + `', 'system', 'engine', '{}'),
 ('0193a1b2-c3d4-7e5f-8a9b-000000000012', '2026-12-05T00:00:00.000000000Z', 'stage_run.created', '` + historyTask + `', 'system', 'engine', '{}')`,
		`INSERT INTO stage_runs(id, task_id, stage, kind, attempt, created_seq, state, created_at, ended_at, failure_class)
 VALUES ('0193a1b2-c3d4-7e5f-8a9b-000000000021', '` + historyTask + `', 'implement', 'execute', 1,
 (SELECT seq FROM events WHERE id = '0193a1b2-c3d4-7e5f-8a9b-000000000011'), 'failed', '2026-12-01T00:00:00.000000000Z',
 '2026-12-02T00:00:00.000000000Z', 'transient'),
 ('0193a1b2-c3d4-7e5f-8a9b-000000000022', '` + historyTask + `', 'implement', 'execute', 2,
 (SELECT seq FROM events WHERE id = '0193a1b2-c3d4-7e5f-8a9b-000000000012'), 'running', '2026-12-05T00:00:00.000000000Z', NULL, NULL)`,
	} {
		if _, err := db.ExecContext(t.Context(), q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	slot := time.Date(2026, 12, 13, 7, 0, 0, 0, time.UTC)
	e := engineOver(t, db, &slot)
	stuck := func() []contract.Seq {
		d := notify.Digest{Stuck: map[string][]contract.Seq{}, StuckAfterH: 96}
		if err := e.commit(t.Context(), func(w *writer) error { return w.digestStuck(t.Context(), &d, slot) }); err != nil {
			t.Fatal(err)
		}
		return d.Stuck["implement"]
	}
	if got := stuck(); len(got) != 1 {
		t.Fatalf("with no claim after the first run, stuck %v, want the task", got)
	}
	if _, err := db.ExecContext(t.Context(), `INSERT INTO events(id, ts, kind, task_id, actor_kind, actor_id, payload_json)
 VALUES ('0193a1b2-c3d4-7e5f-8a9b-000000000013', '2026-12-12T00:00:00.000000000Z', 'task.state_changed', ?, 'system', 'engine',
 '{"from":"queued","to":"running"}')`, historyTask); err != nil {
		t.Fatal(err)
	}
	if got := stuck(); len(got) != 0 {
		t.Errorf("a task claimed again a day ago after a gate is stuck: %v", got)
	}
}
