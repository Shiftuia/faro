package uishots_test

import (
	"context"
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
	"time"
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
	minTitleChars = 100
	minRefPathLen = 60
	recentTasks   = 20
)

// screenClock is the read clock of the rendered screen: three hours after the seed's first minute, so the seeded
// runs fall in the last 24 h (an account shows its spend), the seeded blocks that hold are still ahead and the one
// that ended is behind.
var screenClock = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

// accountStates are the status classes of the accounts panel (task 74008) the seed shows one account of each: the
// first three as rows, the last two behind the off disclosure.
var accountStates = []string{"working", "available", "limit", "off", "signed-out"}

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
// tasks with long titles and long inbox delivery refs, and accounts in every state the accounts panel shows (task
// 74008). The UI the script photographs renders every one of them.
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

	reads := api.NewReadHandler(db, cfg)
	wantEveryAccountState(t, api.NewReadHandlerWith(db, cfg, api.ReadDeps{Now: func() time.Time { return screenClock },
		Host: screenHost}), cfg)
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

// wantEveryAccountState renders the screen at screenClock: every configured account is one row; one row of each
// accountStates class, working, available and limited above the off disclosure, off and signed out behind it; an
// account of each CLI with a usage window or none (task 77171: subscription, codex, agy, opencode); Gemini usage on the active agy row;
// a window whose reset passed, shown as reset at 0 %; a row with a spend; and an available account
// whose quota holds a rejected window that reset before the read clock, a block that ended (AC-2's case).
func wantEveryAccountState(t *testing.T, reads http.Handler, cfg contract.Config) {
	t.Helper()
	screen := get(t, ui.New(reads), "/ui/")
	const rowStart = `<p class="account account-`
	offAt := strings.Index(screen, `<details id="accounts-off"`)
	classOf, offRow := map[string]string{}, map[string]bool{}
	rows := strings.Split(screen, rowStart)[1:]
	at := strings.Index(screen, rowStart)
	for _, row := range rows {
		class, _, _ := strings.Cut(row, `"`)
		_, name, _ := strings.Cut(row, `class="acc-name"`)
		_, name, _ = strings.Cut(name, ">")
		name, _, _ = strings.Cut(name, "<")
		name = strings.TrimSpace(name)
		if _, seen := classOf[name]; seen {
			t.Errorf("account %s has two rows", name)
		}
		classOf[name], offRow[name] = class, offAt >= 0 && at > offAt
		at += len(rowStart) + len(row)
	}
	clis := map[contract.CLI]bool{}
	for _, a := range cfg.Routing.Accounts {
		if _, ok := classOf[string(a.ID)]; !ok {
			t.Errorf("the screen has no row of account %s (rows %v)", a.ID, classOf)
		}
		clis[a.CLI] = true
	}
	for _, cli := range []contract.CLI{contract.CLISubscription, contract.CLICodex, contract.CLIAgy, contract.CLIOpencode} {
		if !clis[cli] {
			t.Errorf("no seeded account runs on %s", cli)
		}
	}
	for _, state := range accountStates {
		behind := state == "off" || state == "signed-out"
		found := false
		for name, class := range classOf {
			found = found || class == state && offRow[name] == behind
		}
		if !found {
			t.Errorf("no seeded account reads %s %s the off disclosure (rows %v, behind it %v)", state,
				map[bool]string{true: "behind", false: "above"}[behind], classOf, offRow)
		}
	}
	if !strings.Contains(screen, `class="acc-spend"`) {
		t.Error("the screen shows no spend for the shots")
	}
	wantAgyRows(t, reads, cfg, screen, classOf, offRow)
	if !slices.ContainsFunc(append(elements(screen, `<span class="win "`), elements(screen, `<span class="win"`)...), func(w string) bool {
		words := strings.Fields(text(w))
		return strings.Contains(w, `value="0"`) && slices.Contains(words, "0%") && slices.Contains(words, "reset")
	}) {
		t.Error("the screen shows no window whose reset passed (0% and reset) for the shots")
	}
	if ended := endedBlocks(t, reads); !slices.ContainsFunc(ended, func(n string) bool { return classOf[n] == "available" }) {
		t.Errorf("no available account holds a block that ended (accounts with one: %q, rows %v)", ended, classOf)
	}
	wantGenericBlockAccounts(t, reads, cfg, screen, classOf)
}

// The screenshot uses anonymous accounts. Check the off row inside the closed disclosure too.
func wantAgyRows(t *testing.T, reads http.Handler, cfg contract.Config, screen string, classes map[string]string, behind map[string]bool) {
	t.Helper()
	agy := map[string]bool{}
	for _, a := range cfg.Routing.Accounts {
		if a.CLI == contract.CLIAgy && a.Enabled {
			agy[string(a.ID)] = true
		}
	}
	var live, off bool
	for _, a := range quotaRead(t, reads).Accounts {
		if !agy[a.AccountID] {
			continue
		}
		for _, p := range a.Pools {
			if p.Pool != "gemini" {
				t.Errorf("agy account %s has unexpected pool %q", a.AccountID, p.Pool)
			}
		}
		row := accountRowOf(screen, a.AccountID)
		switch classes[a.AccountID] {
		case "available":
			live = !behind[a.AccountID] && len(a.Pools) == 1 && len(a.Pools[0].Windows) == 2 &&
				slices.Equal(labelsIn(row), []string{"5h", "week"}) && strings.Count(row, "<meter") == 2
		case "off":
			off = behind[a.AccountID] && len(labelsIn(row)) == 0
		}
	}
	if !live || !off {
		t.Errorf("want active Gemini usage and an agy account switched off, got live=%t off=%t", live, off)
	}
}

// genericWindow is the window a limit failure stores when its CLI named none: a generic block, not a window.
const genericWindow = "limit"

// wantGenericBlockAccounts checks the accounts task 78203's shots show, each read from /v1/quota and drawn on the
// screen: a Claude subscription that reported a weekly window only, shown as that one window; a Codex account with a
// generic block still ahead and two windows, reading "limited until" with those two windows and the block's bar and
// never the word limit; an account whose generic block passed, showing neither it nor "until"; an OpenCode account that shows no window.
func wantGenericBlockAccounts(t *testing.T, reads http.Handler, cfg contract.Config, screen string, classOf map[string]string) {
	t.Helper()
	q := quotaRead(t, reads)
	cliOf := map[string]contract.CLI{}
	for _, a := range cfg.Routing.Accounts {
		cliOf[string(a.ID)] = a.CLI
	}
	var weekOnly, liveBlock, passedBlock, opencodeNone bool
	for _, a := range q.Accounts {
		row, shown := accountRowOf(screen, a.AccountID), classOf[a.AccountID] != "off" && classOf[a.AccountID] != "signed-out"
		var names []string
		live, passed := false, false
		for _, p := range a.Pools {
			for _, w := range p.Windows {
				if w.Window != genericWindow {
					names = append(names, w.Window)
					continue
				}
				ahead := w.Status != nil && *w.Status == "rejected" && w.ResetsAt != nil && *w.ResetsAt > q.ComputedAt
				live, passed = live || ahead, passed || !ahead
			}
		}
		words := strings.Fields(text(row))
		wins := strings.Count(row, `class="win`) - strings.Count(row, `class="win-`)
		switch {
		case !shown || row == "":
		case cliOf[a.AccountID] == contract.CLISubscription && slices.Equal(names, []string{"seven_day"}) && !live && !passed:
			weekOnly = weekOnly || slices.Equal(labelsIn(row), []string{"week"})
		case cliOf[a.AccountID] == contract.CLICodex && live && len(names) == 2:
			liveBlock = liveBlock || strings.Contains(text(row), "limited until") && wins == 3 && !slices.Contains(words, genericWindow)
		case passed && !live:
			passedBlock = passedBlock || !slices.Contains(words, genericWindow) && !slices.Contains(words, "until")
		case cliOf[a.AccountID] == contract.CLIOpencode && len(names) == 0:
			opencodeNone = opencodeNone || wins == 0 && !strings.Contains(text(row), "%")
		}
	}
	for what, ok := range map[string]bool{
		"a Claude subscription that reported only its weekly window, shown as that one week window":      weekOnly,
		"a Codex account limited until a generic block with two windows, its block's bar and no 'limit'": liveBlock,
		"an account whose generic block passed, showing neither 'limit' nor 'until'":                     passedBlock,
		"an OpenCode account that reported nothing and shows no window":                                  opencodeNone,
	} {
		if !ok {
			t.Errorf("no seeded account the shots show is %s", what)
		}
	}
}

// accountRowOf is the screen's account row (to its </p>) naming account in its name cell, or "".
func accountRowOf(screen, account string) string {
	for _, row := range elements(screen, `<p class="account`) {
		_, name, _ := strings.Cut(row, `class="acc-name"`)
		_, name, _ = strings.Cut(name, ">")
		name, _, _ = strings.Cut(name, "<")
		if strings.TrimSpace(name) == account {
			return row
		}
	}
	return ""
}

// labelsIn are the window labels (class win-label) markup shows, in order.
func labelsIn(markup string) []string {
	var out []string
	for _, part := range strings.Split(markup, `class="win-label"`)[1:] {
		_, label, _ := strings.Cut(part, ">")
		label, _, _ = strings.Cut(label, "<")
		out = append(out, strings.TrimSpace(label))
	}
	return out
}

// quotaWindow and quotaAccount are what /v1/quota says of one window and one account.
type quotaWindow struct {
	Window   string  `json:"window"`
	Status   *string `json:"status"`
	ResetsAt *string `json:"resets_at"`
}

type quotaAccount struct {
	AccountID string `json:"account_id"`
	Pools     []struct {
		Pool    string        `json:"pool"`
		Windows []quotaWindow `json:"windows"`
	} `json:"pools"`
}

// quotaDoc is /v1/quota: its computed_at and its accounts.
type quotaDoc struct {
	ComputedAt string         `json:"computed_at"`
	Accounts   []quotaAccount `json:"accounts"`
}

func quotaRead(t *testing.T, reads http.Handler) quotaDoc {
	t.Helper()
	var q quotaDoc
	must(t, json.Unmarshal([]byte(get(t, reads, "/v1/quota")), &q))
	return q
}

// elements are the slices of page from each start (an opening tag's prefix) to the end of the line element (</p>)
// it sits in, cut short at the next start.
func elements(page, start string) []string {
	var out []string
	for _, part := range strings.Split(page, start)[1:] {
		part, _, _ = strings.Cut(part, "</p>")
		out = append(out, part)
	}
	return out
}

// text is markup's text with every tag dropped.
func text(markup string) string {
	var b strings.Builder
	for {
		open := strings.IndexByte(markup, '<')
		if open < 0 {
			b.WriteString(markup)
			return b.String()
		}
		b.WriteString(markup[:open] + " ")
		end := strings.IndexByte(markup[open:], '>')
		if end < 0 {
			return b.String()
		}
		markup = markup[open+end+1:]
	}
}

// endedBlocks are the accounts whose /v1/quota holds a rejected window that reset at or before computed_at.
func endedBlocks(t *testing.T, reads http.Handler) []string {
	t.Helper()
	var q struct {
		ComputedAt string `json:"computed_at"`
		Accounts   []struct {
			AccountID string `json:"account_id"`
			Pools     []struct {
				Windows []struct {
					Status   *string `json:"status"`
					ResetsAt *string `json:"resets_at"`
				} `json:"windows"`
			} `json:"pools"`
		} `json:"accounts"`
	}
	must(t, json.Unmarshal([]byte(get(t, reads, "/v1/quota")), &q))
	var out []string
	for _, a := range q.Accounts {
		for _, p := range a.Pools {
			for _, w := range p.Windows {
				// Canonical timestamps are fixed-width UTC, so they compare as text.
				if w.Status != nil && *w.Status == "rejected" && w.ResetsAt != nil && *w.ResetsAt <= q.ComputedAt &&
					!slices.Contains(out, a.AccountID) {
					out = append(out, a.AccountID)
				}
			}
		}
	}
	return out
}

// screenHost is the daemon's own health facts, so the screen's header and its accounts block render.
func screenHost(context.Context) (api.HostFacts, error) {
	health, version := contract.HealthBrokerHealthOk, "2.1.322"
	live := contract.SHA256(strings.Repeat("a", 64))
	since := contract.Timestamp(screenClock.Format("2006-01-02T15:04:05.000000000Z"))
	return api.HostFacts{
		Revision: contract.GitSHA(strings.Repeat("a", 40)),
		Broker:   contract.HealthBroker{Reachable: true, Compatible: true, Health: &health, Since: since},
		Runners:  []contract.HealthRunnersElem{{CLI: "subscription", Version: &version, FixtureTested: true}},
		Disk:     contract.HealthDisk{RunRootFreeMiB: 1234},
		Config: contract.HealthConfig{
			LiveSHA256: live,
			LastRead: contract.HealthConfigLastRead{
				SHA256: &live, At: since, Outcome: contract.HealthConfigLastReadOutcomeStarted, RestartFields: []string{},
			},
		},
	}, nil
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
