package uishots_test

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/Shiftuia/faro/api"
	"github.com/Shiftuia/faro/config"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/internal/uishots"
	"github.com/Shiftuia/faro/ui"
	_ "modernc.org/sqlite"
)

// Bounds that make a title or a delivery ref long enough to stress the tables' layout.
const (
	minTitleChars  = 100
	minRefPathLen  = 60
	recentTasks    = 20
	accountsWanted = 2
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// seeded is one Seed into a fresh, short state dir (faro serve's socket path must stay short), with git confined
// the way every git-creating test confines it, in case Seed builds a repository.
func seeded(t *testing.T) (uishots.Fixture, string) {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "core.hooksPath")
	t.Setenv("GIT_CONFIG_VALUE_0", os.DevNull)
	dir, err := os.MkdirTemp("", "faro-ui-")
	must(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	dir, err = filepath.EvalSymlinks(dir)
	must(t, err)
	fx, err := uishots.Seed(t.Context(), dir)
	if err != nil {
		t.Fatalf("Seed(%s): %v", dir, err)
	}
	return fx, dir
}

// load reads the fixture's config the way faro serve reads it and opens its database query-only.
func load(t *testing.T, fx uishots.Fixture) (contract.Config, *sql.DB) {
	t.Helper()
	if !filepath.IsAbs(fx.Config) {
		t.Fatalf("Fixture.Config %q is not an absolute path", fx.Config)
	}
	cfg, err := config.Load(fx.Config)
	if err != nil {
		t.Fatalf("faro serve could not load the fixture's config: %v", err)
	}
	path := filepath.Join(string(cfg.Server.DataDir), "faro.db")
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("no seeded database at server.data_dir/faro.db: %v", err)
	}
	uri := url.URL{Scheme: "file", Path: path}
	uri.RawQuery = url.Values{"_pragma": {"foreign_keys(1)", "busy_timeout(1000)", "query_only(1)"}}.Encode()
	db, err := sql.Open("sqlite", uri.String())
	must(t, err)
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	return cfg, db
}

func scalar[T any](t *testing.T, db *sql.DB, q string, args ...any) T {
	t.Helper()
	var v T
	if err := db.QueryRowContext(t.Context(), q, args...).Scan(&v); err != nil {
		t.Fatalf("%s %v: %v", q, args, err)
	}
	return v
}

// TestSeedWritesEveryRowTheShotsNeed pins AC-2's fixture: Seed leaves a state dir faro serve loads, holding a
// running dev.repo task with an active stage run, a blocked task with an open gate, a queued task, twenty closed
// tasks with long titles and long inbox delivery refs, and two accounts whose latest runs reported limit windows.
// The UI the script photographs renders every one of them.
func TestSeedWritesEveryRowTheShotsNeed(t *testing.T) {
	fx, _ := seeded(t)
	cfg, db := load(t, fx)

	ids := append([]contract.UUID{fx.Running, fx.Gated, fx.Queued}, fx.Recent...)
	if len(fx.Recent) != recentTasks {
		t.Fatalf("Fixture.Recent has %d tasks, want %d", len(fx.Recent), recentTasks)
	}
	seen := map[contract.UUID]bool{}
	for _, id := range ids {
		if id == "" || seen[id] {
			t.Fatalf("fixture task ids %q are empty or repeat %q", ids, id)
		}
		seen[id] = true
	}

	state := func(id contract.UUID) string {
		return scalar[string](t, db, "SELECT state FROM tasks WHERE id=?", id)
	}
	if got := state(fx.Running); got != "running" {
		t.Errorf("Running task is %s, want running", got)
	}
	if got := scalar[string](t, db, `SELECT w.name FROM tasks t JOIN work_types w ON w.sha256=t.work_type_sha256
 WHERE t.id=?`, fx.Running); got != "dev.repo" {
		t.Errorf("Running task pins work type %s, want dev.repo", got)
	}
	if n := scalar[int](t, db, `SELECT count(*) FROM stage_runs WHERE task_id=?
 AND state IN ('waiting','starting','running','stopping')`, fx.Running); n == 0 {
		t.Error("Running task has no active stage run")
	}
	if got := state(fx.Gated); got != "blocked" {
		t.Errorf("Gated task is %s, want blocked", got)
	}
	if n := scalar[int](t, db, "SELECT count(*) FROM gates WHERE task_id=? AND state='open'", fx.Gated); n != 1 {
		t.Errorf("Gated task has %d open gates, want 1", n)
	}
	if got := state(fx.Queued); got != "queued" {
		t.Errorf("Queued task is %s, want queued", got)
	}
	for _, id := range fx.Recent {
		wantLongClosedTask(t, db, id)
	}

	if len(cfg.Routing.Accounts) != accountsWanted {
		t.Fatalf("config routes %d accounts, want %d", len(cfg.Routing.Accounts), accountsWanted)
	}
	reads := api.NewReadHandler(db, cfg)
	wantAccountsWithWindows(t, reads, cfg)
	wantPagesRender(t, reads, fx)
	wantRunningShowsAPartial(t, reads, fx)
}

// wantRunningShowsAPartial reads the running task, whose page the script photographs (task 58970): one of its runs
// ended failed(limit) holding a partial_output, and the page names that partial's short commit on the run's row.
func wantRunningShowsAPartial(t *testing.T, reads http.Handler, fx uishots.Fixture) {
	t.Helper()
	var detail contract.TaskDetail
	must(t, json.Unmarshal([]byte(get(t, reads, "/v1/tasks/"+string(fx.Running))), &detail))
	var partial *contract.PartialOutput
	for _, r := range detail.StageRuns {
		if r.PartialOutput != nil && r.State == contract.StageRunStateFailed && r.FailureClass != nil &&
			*r.FailureClass == contract.FailureClassLimit {
			partial = r.PartialOutput
		}
	}
	if partial == nil {
		t.Fatal("the running task holds no failed(limit) run with a partial_output for the shots to show")
	}
	page := get(t, ui.New(reads), "/ui/tasks/"+string(fx.Running))
	if short := "partial " + string(partial.Commit)[:7]; !strings.Contains(page, short) {
		t.Errorf("the running task's page does not show %q", short)
	}
}

// wantLongClosedTask checks one Recent task: closed, a title of at least minTitleChars characters and a delivery
// ref "<path>@<commit>" whose path is under inbox/ and at least minRefPathLen bytes long.
func wantLongClosedTask(t *testing.T, db *sql.DB, id contract.UUID) {
	t.Helper()
	var state, title, ref string
	err := db.QueryRowContext(t.Context(), `SELECT state, title, coalesce(json_extract(outcome_json,'$.delivery_ref'),'')
 FROM tasks WHERE id=?`, id).Scan(&state, &title, &ref)
	if err != nil {
		t.Fatalf("Recent task %s: %v", id, err)
	}
	if state != "done" && state != "cancelled" {
		t.Errorf("Recent task %s is %s, want closed", id, state)
	}
	if utf8.RuneCountInString(title) < minTitleChars {
		t.Errorf("Recent task %s title %q is shorter than %d characters", id, title, minTitleChars)
	}
	at := strings.LastIndex(ref, "@")
	if at < 0 || !strings.HasPrefix(ref, "inbox/") || at < minRefPathLen {
		t.Errorf("Recent task %s delivery ref %q is not a long inbox/<path>@<commit>", id, ref)
	}
}

// owned serves h as faro serve does to its local owner: no bearer, a client allowed to read.
func owned(h http.Handler) http.Handler {
	owner := contract.ConfigClientsElem{
		Name: "owner", Actor: contract.Actor{Kind: contract.ActorKindHuman, ID: "owner"},
		May: []contract.ConfigClientsElemMayElem{contract.ConfigClientsElemMayElemRead},
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.ServeHTTP(w, r.WithContext(api.WithOwner(r.Context(), owner)))
	})
}

func get(t *testing.T, h http.Handler, path string) string {
	t.Helper()
	w := httptest.NewRecorder()
	owned(h).ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET %s: %d %s", path, w.Code, w.Body)
	}
	return w.Body.String()
}

// wantAccountsWithWindows reads /v1/queue: each configured account is listed with the limit windows of its latest
// run that reported any.
func wantAccountsWithWindows(t *testing.T, reads http.Handler, cfg contract.Config) {
	t.Helper()
	var q struct {
		Accounts []struct {
			AccountID string            `json:"account_id"`
			Windows   []json.RawMessage `json:"windows"`
		} `json:"accounts"`
	}
	must(t, json.Unmarshal([]byte(get(t, reads, "/v1/queue")), &q))
	var listed []string
	for _, a := range q.Accounts {
		listed = append(listed, a.AccountID)
		if len(a.Windows) == 0 {
			t.Errorf("account %s shows no limit windows", a.AccountID)
		}
	}
	for _, a := range cfg.Routing.Accounts {
		if !slices.Contains(listed, string(a.ID)) {
			t.Errorf("queue lists accounts %q, without %s", listed, a.ID)
		}
	}
}

// wantPagesRender renders the three pages the script photographs: the screen lists every fixture task, the
// running task's page and the work-types page answer, and the gated task's page offers its gate's answers.
func wantPagesRender(t *testing.T, reads http.Handler, fx uishots.Fixture) {
	t.Helper()
	h := ui.New(reads)
	screen := get(t, h, "/ui/")
	for _, id := range append([]contract.UUID{fx.Running, fx.Gated, fx.Queued}, fx.Recent...) {
		if !strings.Contains(screen, string(id)) {
			t.Errorf("/ui/ does not show task %s", id)
		}
	}
	get(t, h, "/ui/tasks/"+string(fx.Running))
	if page := get(t, h, "/ui/tasks/"+string(fx.Gated)); !strings.Contains(page, "faro gate answer") {
		t.Error("the gated task's page offers no gate answer")
	}
	if page := get(t, h, "/ui/work-types"); !strings.Contains(page, "dev.repo") {
		t.Error("/ui/work-types does not list dev.repo")
	}
}

// identity is what must not change between two seeds: every task, run, gate and event by id, with the columns the
// pages show, timestamps included. Event payloads are left out: config.applied names the state dir's own paths.
func identity(t *testing.T, db *sql.DB) []string {
	t.Helper()
	var out []string
	for _, q := range []string{
		`SELECT 'task '||id||' '||seq||' '||state||' '||coalesce(current_stage,'')||' '||title||' '||created_at||' '||
 coalesce(closed_at,'')||' '||coalesce(json_extract(outcome_json,'$.delivery_ref'),'') FROM tasks ORDER BY id`,
		`SELECT 'run '||id||' '||task_id||' '||stage||' '||attempt||' '||state||' '||created_at||' '||
 coalesce(account_id,'')||' '||coalesce(limit_windows_json,'') FROM stage_runs ORDER BY id`,
		`SELECT 'gate '||id||' '||task_id||' '||state||' '||opened_at FROM gates ORDER BY id`,
		`SELECT 'event '||id||' '||kind||' '||ts||' '||coalesce(task_id,'') FROM events ORDER BY id`,
	} {
		rows, err := db.QueryContext(t.Context(), q)
		must(t, err)
		for rows.Next() {
			var line string
			must(t, rows.Scan(&line))
			out = append(out, line)
		}
		must(t, rows.Err())
		must(t, rows.Close())
	}
	return out
}

// TestSeedIsDeterministic pins AC-2's deterministic ids: two seeds into two state dirs name the same tasks and
// write the same tasks, runs, gates and events, ids and timestamps included, so two runs of the script photograph
// the same pages.
func TestSeedIsDeterministic(t *testing.T) {
	first, firstDir := seeded(t)
	second, secondDir := seeded(t)
	if firstDir == secondDir || first.Config == second.Config {
		t.Fatalf("two seeds share a state dir: %s, %s", first.Config, second.Config)
	}
	a := []contract.UUID{first.Running, first.Gated, first.Queued}
	b := []contract.UUID{second.Running, second.Gated, second.Queued}
	if !slices.Equal(a, b) || !slices.Equal(first.Recent, second.Recent) {
		t.Fatalf("fixture ids differ between seeds: %q %q, %q %q", a, first.Recent, b, second.Recent)
	}
	_, firstDB := load(t, first)
	_, secondDB := load(t, second)
	x, y := identity(t, firstDB), identity(t, secondDB)
	if len(x) == 0 {
		t.Fatal("the seeded database holds no rows")
	}
	if !slices.Equal(x, y) {
		for i := range min(len(x), len(y)) {
			if x[i] != y[i] {
				t.Fatalf("seeds differ at row %d:\n%s\n%s", i, x[i], y[i])
			}
		}
		t.Fatalf("seeds differ in row count: %d, %d", len(x), len(y))
	}
}
