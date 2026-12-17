package step12_test

// Task 61861: the events earlier releases stored are migrated into the published shape, not read around.
//
// AC-1. Every config.applied recorded before v0.58 holds a config snapshot today's config.v1 refuses: v0.58 turned
// `roles` from a map of role bridges into the owner's security policy, and v0.12.0's snapshot also lacks capacity and
// images. No stored row derives today's roles, capacity or images, so a versioned store migration (the next file of
// db/migrations, applied by store.Migrate) keeps each such payload whole in the contract's documented unknown form,
// {"unknown_form": <the payload as stored>}, inventing nothing. Every event the published contract already reads keeps
// its stored bytes, and no event loses or changes its id, seq, ts, kind, task, run, actor or causation. The contract and
// the CLI's decoder stay strict: a config.applied with an old snapshot that no migration kept is refused by `faro
// events` like any other non-conforming item (stderr names its seq), so no reader-side exception for history remains.
//
// AC-2. A store at the last migration before this task's (0015), seeded with what earlier releases recorded (the
// config.applied of v0.12.0 and of v0.57.0, the check admission v0.56.0 recorded at seq 43817, today's config.applied
// and a derived event), migrates; `faro events` then answers the whole log with nothing refused and each item decodes
// as faro/event.v1. The migration is idempotent: a store holding exactly what it wrote migrates to the same bytes.

import (
	"database/sql"
	"io/fs"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
	migrations "github.com/Shiftuia/faro/db"
	"github.com/Shiftuia/faro/store"
)

// lastMigrationBefore is the newest migration of the release this task's migration follows: the seeded store stops
// there.
const lastMigrationBefore = "0015_partial_output.sql"

// historyEvent is one events row as a release recorded it.
type historyEvent struct {
	id, ts, kind                string
	taskID, runID, causationID  any
	actorKind, actorID, payload string
}

// storedRow is every column of an events row, the payload as its stored text.
type storedRow struct {
	seq                                                    int64
	id, ts, kind                                           string
	taskID, runID, causationID, causationKind, idempotency sql.NullString
	causationAttempt                                       sql.NullInt64
	actorKind, actorID, payload                            string
}

// migrationsThrough is the shipped migrations up to and including last.
func migrationsThrough(t *testing.T, last string) fs.FS {
	t.Helper()
	entries, err := fs.ReadDir(migrations.Migrations(), ".")
	must(t, err)
	out := fstest.MapFS{}
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".sql") || e.Name() > last {
			continue
		}
		raw, err := fs.ReadFile(migrations.Migrations(), e.Name())
		must(t, err)
		out[e.Name()] = &fstest.MapFile{Data: raw, Mode: 0o444}
	}
	if _, ok := out[last]; !ok {
		t.Fatalf("no shipped migration %s", last)
	}
	return out
}

// earlierStore creates a store at lastMigrationBefore holding events, then migrates it with this build's migrations as
// the daemon does at start (its writer handle, a backup directory beside it). It returns the store's writer handle and path.
func earlierStore(t *testing.T, events []historyEvent) (*sql.DB, string) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "faro.db")
	w, err := store.OpenWriter(t.Context(), path)
	must(t, err)
	t.Cleanup(func() { _ = w.Close() })
	must(t, store.Migrate(t.Context(), w, migrationsThrough(t, lastMigrationBefore), ""))
	shipped.SeedVocabulary(t, w)
	for _, ev := range events {
		causationKind := any(nil)
		if ev.causationID != nil {
			causationKind = "event"
		}
		write(t, w, `INSERT INTO events(id,ts,kind,task_id,stage_run_id,actor_kind,actor_id,causation_id,causation_kind,payload_json)
			VALUES(?,?,?,?,?,?,?,?,?,?)`,
			ev.id, ev.ts, ev.kind, ev.taskID, ev.runID, ev.actorKind, ev.actorID, ev.causationID, causationKind, ev.payload)
	}
	must(t, store.Migrate(t.Context(), w, migrations.Migrations(), filepath.Join(dir, "backups")))
	return w, path
}

// storedRows reads every events row in seq order.
func storedRows(t *testing.T, db *sql.DB) []storedRow {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), `SELECT seq,id,ts,kind,task_id,stage_run_id,causation_id,causation_kind,
		idempotency_key,causation_attempt,actor_kind,actor_id,payload_json FROM events ORDER BY seq`)
	must(t, err)
	defer func() { _ = rows.Close() }()
	var out []storedRow
	for rows.Next() {
		var r storedRow
		must(t, rows.Scan(&r.seq, &r.id, &r.ts, &r.kind, &r.taskID, &r.runID, &r.causationID, &r.causationKind,
			&r.idempotency, &r.causationAttempt, &r.actorKind, &r.actorID, &r.payload))
		out = append(out, r)
	}
	must(t, rows.Err())
	return out
}

// historyReads is a read fixture over the store at path, authorizing token as the step's operator.
func historyReads(t *testing.T, path string) *fixture {
	t.Helper()
	cfg := example[contract.Config](t, "config.example")
	cfg.Clients[0].TokenSHA256 = digest(token)
	cfg.Clients[0].Actor = contract.Actor{Kind: "human", ID: "reviewer"}
	return &fixture{reader: queryOnly(t, path), cfg: cfg, path: path}
}

// releasesHistory is the log a store at lastMigrationBefore holds on the host: today's config.applied, the snapshots
// v0.12.0 and v0.57.0 recorded, the check admission v0.56.0 recorded and a derived event. old names the payloads today's
// contract refuses, by event id.
func releasesHistory(t *testing.T) (events []historyEvent, old map[string]string) {
	t.Helper()
	current := example[contract.EventRecord](t, "event.config-applied").Payload
	changed := example[contract.EventRecord](t, "event.task-state-changed")
	old = map[string]string{
		id(2): string(file(t, filepath.Join("testdata", "config-applied.v0.12.0.json"))),
		id(3): string(file(t, filepath.Join("testdata", "config-applied.v0.57.0.json"))),
	}
	events = []historyEvent{
		{id: id(1), ts: epoch, kind: "config.applied", actorKind: "system", actorID: "engine", payload: encoded(t, current)},
		{id: id(2), ts: epoch, kind: "config.applied", actorKind: "system", actorID: "faro", payload: old[id(2)]},
		{id: id(3), ts: epoch, kind: "config.applied", actorKind: "system", actorID: "faro", payload: old[id(3)]},
		{id: id(43817), ts: minute, kind: "stage_run.admitted", taskID: liveTask, runID: id(43818),
			actorKind: "system", actorID: "core/queue", payload: liveAdmission},
		{id: id(5), ts: minute, kind: "task.state_changed", taskID: string(*changed.TaskID), runID: string(*changed.StageRunID),
			causationID: id(43817), actorKind: "system", actorID: "worker", payload: encoded(t, changed.Payload)},
	}
	return events, old
}

// TestMigrationRewritesTheHistoryEarlierReleasesStoredSoEveryEventDecodes pins AC-1 and the first half of AC-2.
func TestMigrationRewritesTheHistoryEarlierReleasesStoredSoEveryEventDecodes(t *testing.T) {
	events, old := releasesHistory(t)
	w, path := earlierStore(t, events)
	rows := storedRows(t, w)
	want(t, len(rows), len(events))

	for i, r := range rows {
		ev := events[i]
		want(t, r.id, ev.id)
		want(t, r.ts, ev.ts)
		want(t, r.kind, ev.kind)
		want(t, r.actorKind+"/"+r.actorID, ev.actorKind+"/"+ev.actorID)
		want(t, r.taskID.String, stringOr(ev.taskID))
		want(t, r.runID.String, stringOr(ev.runID))
		want(t, r.causationID.String, stringOr(ev.causationID))
		recorded, refused := old[r.id]
		if !refused {
			if r.payload != ev.payload {
				t.Fatalf("event %s (%s) conforms to today's contract, yet the migration changed its payload:\n%s\nwant\n%s",
					r.id, r.kind, r.payload, ev.payload)
			}
			continue
		}
		// The unknown form keeps the stored payload whole and nothing beside it.
		kept, ok := numbers(t, []byte(r.payload)).(object)
		if !ok || len(kept) != 1 || kept["unknown_form"] == nil {
			t.Fatalf("event %s: payload %s, want exactly {\"unknown_form\": <the payload as stored>}", r.id, r.payload)
		}
		want(t, canon(t, []byte(encoded(t, kept["unknown_form"]))), canon(t, []byte(recorded)))
	}

	// `faro events` reads the whole migrated log: nothing refused, the API's own document, every item faro/event.v1.
	page := eventsCall(t, historyReads(t, path), 0)
	items := list(t, page["items"])
	want(t, len(items), len(rows))
	for i, it := range items {
		item := it.(object)
		want(t, item["id"], any(rows[i].id))
		want(t, integer(t, item["seq"]), int(rows[i].seq))
		if _, err := decode.Decode("faro/event.v1", []byte(encoded(t, item))); err != nil {
			t.Fatalf("migrated event %s (%s) does not decode as faro/event.v1: %v", rows[i].id, rows[i].kind, err)
		}
	}

	// The store carries this build's whole fingerprint: a second start migrates nothing and changes no event.
	must(t, store.Migrate(t.Context(), w, migrations.Migrations(), filepath.Join(t.TempDir(), "backups")))
	if again := storedRows(t, w); !slices.Equal(again, rows) {
		t.Fatal("a second Migrate on the migrated store changed its events")
	}
}

// TestHistoryMigrationAppliedToItsOwnOutputChangesNothing pins AC-2's idempotence: a store at lastMigrationBefore
// holding exactly the events the migration wrote (the unknown forms included) migrates to the same bytes, so the
// unknown form is never wrapped twice and a conforming payload is never touched.
func TestHistoryMigrationAppliedToItsOwnOutputChangesNothing(t *testing.T) {
	events, _ := releasesHistory(t)
	first, _ := earlierStore(t, events)
	written := storedRows(t, first)
	again := make([]historyEvent, len(events))
	for i, ev := range events {
		ev.payload = written[i].payload
		again[i] = ev
	}
	second, path := earlierStore(t, again)
	rows := storedRows(t, second)
	want(t, len(rows), len(written))
	for i, r := range rows {
		if r.payload != written[i].payload {
			t.Fatalf("event %s migrated twice changed again:\n%s\nwant\n%s", r.id, r.payload, written[i].payload)
		}
	}
	want(t, len(eventSeqs(t, eventsCall(t, historyReads(t, path), 0))), len(rows))
}

// TestEventsRefusesAConfigSnapshotTodaysContractRefuses pins AC-1's strict reader: the CLI decodes a config.applied
// with the snapshot v0.57.0 recorded, which no migration kept, like any non-conforming item. It is left out of the
// printed page and one stderr line names its seq; the conforming items around it print as sent.
func TestEventsRefusesAConfigSnapshotTodaysContractRefuses(t *testing.T) {
	for _, release := range []string{"v0.12.0", "v0.57.0"} {
		t.Run(release, func(t *testing.T) {
			stale := numbers(t, []byte(encoded(t, example[object](t, "event.config-applied")))).(object)
			stale["id"], stale["seq"] = id(5042), 42
			stale["payload"] = numbers(t, file(t, filepath.Join("testdata", "config-applied."+release+".json")))
			body := encoded(t, object{"schema": "faro.api.v1.events_page",
				"items": []object{streamItem(t, 41), stale, streamItem(t, 43)}, "last_seq": 43})
			status, out, errOut := run(t, eventsAnswer(body), token, "events", "--since", "40", "--limit", "500")
			want(t, status, 0)
			want(t, encoded(t, eventSeqs(t, numbers(t, []byte(out)).(object))), encoded(t, []int{41, 43}))
			lines := strings.Split(strings.TrimSpace(errOut), "\n")
			if len(lines) != 1 || !strings.Contains(lines[0], "event "+strconv.Itoa(42)) {
				t.Fatalf("stderr %q, want one line naming event 42", errOut)
			}
		})
	}
}

// stringOr is a nullable column's expected text: the string, or empty for nil.
func stringOr(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}
