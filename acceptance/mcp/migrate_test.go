package mcp_test

import (
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/Shiftuia/faro/db"
	"github.com/Shiftuia/faro/store"
)

// AC-2: a database written before the registry holds each task's servers under mcp_servers, in the task's spec and in
// its task.submitted event. The upgrade renames the member to mcp in both, keeps its elements and every other
// member, and leaves submit_sha256, the digest of the bytes the client sent, as it was.
func TestTheUpgradeRenamesStoredMCPServers(t *testing.T) {
	const (
		servers = `[{"name":"studio-media","url":"http://host.containers.internal:8790/mcp","bearer_token":"redacted"}]`
		stamp   = "2026-12-20T00:00:00.000000000Z"
	)
	hash := func(c string) string { return strings.Repeat(c, 64) }
	id := func(c string) string { return strings.Repeat(c, 36) }
	older := fstest.MapFS{}
	entries, err := fs.ReadDir(db.Migrations(), ".")
	must(t, err)
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".sql") && e.Name() < "0021" {
			raw, err := fs.ReadFile(db.Migrations(), e.Name())
			must(t, err)
			older[e.Name()] = &fstest.MapFile{Data: raw}
		}
	}
	dir := t.TempDir()
	handle, err := store.OpenWriter(t.Context(), filepath.Join(dir, "faro.db"))
	must(t, err)
	t.Cleanup(func() { _ = handle.Close() })
	must(t, store.Migrate(t.Context(), handle, older, ""))
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := handle.ExecContext(t.Context(), q, args...); err != nil {
			t.Fatalf("%.70s: %v", q, err)
		}
	}
	exec("INSERT INTO ref_event_kinds VALUES ('task.submitted', 'fixture', 1)")
	specs := map[string]string{
		id("b"): `{"title":"With servers","mcp_servers":` + servers + `,"tier":"S"}`,
		id("c"): `{"title":"Without","tier":"S"}`,
	}
	seq := 0
	for _, task := range []string{id("b"), id("c")} {
		seq++
		exec("INSERT INTO events (id, ts, kind, actor_kind, actor_id, payload_json) VALUES (?,?,'task.submitted','system','faro',?)",
			strings.Replace(task, task[:1], "e", 1), stamp, `{"spec":`+specs[task]+`,"submit_sha256":"`+hash("d")+`"}`)
		if seq == 1 {
			exec("INSERT INTO work_types VALUES (?, 'agent.run', 4, '{}', ?)", hash("a"), "e"+task[1:])
		}
		exec(`INSERT INTO tasks (id, seq, source_kind, source_id, idempotency_key, submit_sha256, spec_json, title, work_type_sha256,
			priority_class, tier, state, enqueued_at, enqueue_seq, created_at, updated_at)
			VALUES (?,?,'human','o',?,?,?,'title',?,'p2','S','queued',?,?,?,?)`,
			task, seq, task, hash("d"), specs[task], hash("a"), stamp, seq, stamp, stamp)
	}

	must(t, store.Migrate(t.Context(), handle, db.Migrations(), filepath.Join(dir, "backup")))
	text := func(q string, args ...any) string {
		t.Helper()
		var out string
		must(t, handle.QueryRowContext(t.Context(), q, args...).Scan(&out))
		return out
	}
	for _, at := range []struct{ name, doc, where string }{
		{"spec", "SELECT %s FROM (SELECT spec_json AS doc, '$.' AS p FROM tasks WHERE id=?)", id("b")},
		{"event", "SELECT %s FROM (SELECT payload_json AS doc, '$.spec.' AS p FROM events WHERE id=?)", "e" + id("b")[1:]},
	} {
		get := func(expr string) string { return text(strings.Replace(at.doc, "%s", expr, 1), at.where) }
		if got := get("COALESCE(json_extract(doc, p||'mcp'),'absent')"); got != servers {
			t.Errorf("%s mcp = %s, want %s", at.name, got, servers)
		}
		if got := get("COALESCE(json_extract(doc, p||'mcp_servers'),'absent')"); got != "absent" {
			t.Errorf("%s still holds mcp_servers %s", at.name, got)
		}
		if got := get("json_extract(doc, p||'title')"); got != "With servers" {
			t.Errorf("%s title = %q", at.name, got)
		}
	}
	if got := text("SELECT spec_json FROM tasks WHERE id=?", id("c")); got != specs[id("c")] {
		t.Errorf("the spec naming no server became %s", got)
	}
	if got := text("SELECT submit_sha256 FROM tasks WHERE id=?", id("b")); got != hash("d") {
		t.Errorf("submit_sha256 became %s", got)
	}
}
