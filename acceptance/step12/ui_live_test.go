package step12_test

import (
	"html"
	"math/big"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// liveFixture holds a task in each block: queued 10, a waiting retry 11, a
// running run 14, gates on 20 and 30, and closed 40 and 60.
func liveFixture(t *testing.T) *fixture {
	t.Helper()
	f := gatesFixture(t)
	f.task(t, f.db, 10, "queued", "", "p2", nil, f.decl.Ref)
	f.waiting(t, f.db, 11, "retry", "p2")
	f.task(t, f.db, 14, "running", "execute", "p2", nil, f.decl.Ref)
	f.seedRun(t, runSeed{n: 140, task: 14, attempt: 1, stage: "execute", state: "running", routed: true, started: epoch,
		invs: costs("0.25")})
	return f
}

// TestUIFragmentIsThePagesLiveRegion pins AC-11: each page's live region is
// one <main id="live"> whose data-src resolves to its fragment, and the
// fragment answers exactly that element and no document around it; the
// stale and signed-out banners sit outside it, hidden, named by the script
// with the other ids and attributes it reads; the page reloads itself only
// without script.
func TestUIFragmentIsThePagesLiveRegion(t *testing.T) {
	h := liveFixture(t).screen(at(minute))
	for _, c := range []struct{ page, fragment string }{
		{"/ui/", "/ui/live"},
		{"/ui/tasks/" + id(30), "/ui/tasks/" + id(30) + "/live"},
	} {
		body := page(t, h, c.page, http.StatusOK)
		live := byID(t, body, "live")
		k := startOf(t, live)
		want(t, k.name, "main")
		want(t, k.attrs["data-refresh"], "on")
		base, err := url.Parse(c.page)
		must(t, err)
		ref, err := url.Parse(k.attrs["data-src"])
		must(t, err)
		want(t, base.ResolveReference(ref).Path, c.fragment)

		fragment := strings.TrimSpace(page(t, h, c.fragment, http.StatusOK))
		if fragment != live {
			t.Errorf("GET %s is not the live region of %s:\nfragment %s\npage     %s", c.fragment, c.page, fragment, live)
		}

		stale := byID(t, body, "stale")
		if _, hidden := startOf(t, stale).attrs["hidden"]; !hidden {
			t.Errorf("%s: the stale banner is not hidden: %s", c.page, stale)
		}
		if strings.Contains(live, `id="stale"`) {
			t.Errorf("%s: the stale banner is inside the live region", c.page)
		}
		refreshes := 0
		for _, n := range named(body, "noscript") {
			refreshes += strings.Count(strings.ToLower(n), `http-equiv="refresh"`)
		}
		if refreshes != 1 || strings.Count(strings.ToLower(body), `http-equiv="refresh"`) != 1 {
			t.Errorf("%s: want one refresh meta, inside <noscript>:\n%s", c.page, body)
		}
		for _, element := range []string{"script", "head", "html", "body", "meta", "noscript"} {
			if n := len(named(fragment, element)); n != 0 {
				t.Errorf("GET %s holds %d <%s> elements, want none", c.fragment, n, element)
			}
		}
		hides(t, strings.ToLower(fragment), "http-equiv")

		signedOut := byID(t, body, "signed-out")
		if _, hidden := startOf(t, signedOut).attrs["hidden"]; !hidden {
			t.Errorf("%s: the signed-out banner is not hidden: %s", c.page, signedOut)
		}
		if strings.Contains(live, `id="signed-out"`) {
			t.Errorf("%s: the signed-out banner is inside the live region", c.page)
		}
	}
	script := get(t, h, "/ui/static/faro.js", token).Body.String()
	for _, id := range []string{`"live"`, `"stale"`, `"signed-out"`, `"data-src"`, `"data-key"`, `"data-type"`, `"data-v"`} {
		if !strings.Contains(script, id) {
			t.Errorf("the script never names %s, which the pages carry for it", id)
		}
	}
}

// hostile is agent text that would run, were it not escaped.
const hostile = `<script>alert(1)</script><img src=x onerror="alert(2)">`

// TestUIOnlyScriptIsFaroJS pins AC-12: a page loads exactly one script,
// static/faro.js, with nothing inline; no answer holds a form, a button, a
// handler or style attribute; agent text holding markup shows as text; the
// script itself is served as JavaScript and never reaches another window,
// origin or method.
func TestUIOnlyScriptIsFaroJS(t *testing.T) {
	f := liveFixture(t)
	write(t, f.db, "UPDATE tasks SET title=? WHERE id IN (?,?,?,?)", hostile, id(14), id(30), id(10), id(60))
	write(t, f.db, "UPDATE gates SET question=? WHERE task_id=?", hostile, id(30))
	h := f.screen(at(minute))
	for _, path := range []string{"/ui/", "/ui/tasks/" + id(30)} {
		body := page(t, h, path, http.StatusOK)
		scripts := named(body, "script")
		if len(scripts) != 1 {
			t.Fatalf("GET %s: %d scripts, want 1", path, len(scripts))
		}
		base, _ := url.Parse(path)
		src, err := url.Parse(startOf(t, scripts[0]).attrs["src"])
		must(t, err)
		want(t, base.ResolveReference(src).Path, "/ui/static/faro.js")
		if !strings.Contains(visible(body), "<script>alert(1)</script>") {
			t.Errorf("GET %s: the hostile title is not shown as text", path)
		}
	}
	for _, path := range []string{"/ui/live", "/ui/tasks/" + id(30) + "/live"} {
		body := page(t, h, path, http.StatusOK)
		want(t, len(named(body, "script")), 0)
		if !strings.Contains(visible(body), "<script>alert(1)</script>") {
			t.Errorf("GET %s: the hostile title is not shown as text", path)
		}
	}
	page(t, h, "/ui/tasks/"+id(999), http.StatusNotFound)
	htmlAnswer(t, getAs(t, h, "/ui/", ""), "/ui/ unauthenticated", http.StatusUnauthorized)

	w := get(t, h, "/ui/static/faro.js", token)
	want(t, w.Code, http.StatusOK)
	if got := w.Header().Get("Content-Type"); !strings.HasPrefix(got, "text/javascript") {
		t.Errorf("script content type %q, want text/javascript", got)
	}
	secured(t, "/ui/static/faro.js", w)
	script := w.Body.String()
	if strings.TrimSpace(script) == "" {
		t.Fatal("the script is empty")
	}
	for _, banned := range []string{"window.parent", "window.top", "opener", "postMessage", "eval(", "Function(",
		"XMLHttpRequest", "http://", "https://", "POST", "document.cookie", "document.write", "localStorage"} {
		if strings.Contains(script, banned) {
			t.Errorf("the script uses %q", banned)
		}
	}
}

// TestUICSPAllowsSelfScriptAndConnectOnly pins AC-12's headers on every
// kind of UI answer: pages, fragments, assets, refusals and not-found.
func TestUICSPAllowsSelfScriptAndConnectOnly(t *testing.T) {
	h := liveFixture(t).screen(at(minute))
	for _, c := range []struct {
		path, credential string
		status           int
	}{
		{"/ui/", token, http.StatusOK},
		{"/ui/live", token, http.StatusOK},
		{"/ui/tasks/" + id(30), token, http.StatusOK},
		{"/ui/tasks/" + id(30) + "/live", token, http.StatusOK},
		{"/ui/tasks/" + id(999), token, http.StatusNotFound},
		{"/ui/tasks/" + id(999) + "/live", token, http.StatusNotFound},
		{"/ui/nothing-here", token, http.StatusNotFound},
		{"/ui/", "", http.StatusUnauthorized},
		{"/ui/live", "not-a-client", http.StatusUnauthorized},
		{"/ui/static/faro.css", token, http.StatusOK},
		{"/ui/static/faro.js", token, http.StatusOK},
	} {
		w := get(t, h, c.path, c.credential)
		want(t, w.Code, c.status)
		secured(t, c.path, w)
	}
}

// sortable is one sortable table: its header keys, types and start tags in
// column order ("" for a column that does not sort), its body rows' cells as
// start tags and as markup.
type sortable struct {
	keys, types []string
	heads       []htmlTag
	rows        [][]htmlTag
	cells       [][]string
}

// tableOf reads the table with id from body: every header cell and every
// body row's cells, as start tags.
func tableOf(t *testing.T, body, id string) sortable {
	t.Helper()
	table := byID(t, body, id)
	var s sortable
	heads := named(table, "thead")
	if len(heads) != 1 {
		t.Fatalf("table %s has %d <thead>, want 1", id, len(heads))
	}
	for _, th := range named(heads[0], "th") {
		k := startOf(t, th)
		s.keys = append(s.keys, k.attrs["data-key"])
		s.types = append(s.types, k.attrs["data-type"])
		s.heads = append(s.heads, k)
	}
	for _, tb := range named(table, "tbody") {
		for _, tr := range named(tb, "tr") {
			var cells []htmlTag
			tds := named(tr, "td")
			for _, td := range tds {
				cells = append(cells, startOf(t, td))
			}
			s.rows = append(s.rows, cells)
			s.cells = append(s.cells, tds)
		}
	}
	return s
}

// sortsOn expects a sortable cell to give its column something to compare: a
// plain decimal, which the script's parseFloat reads whole, or an empty
// data-v under a num header, a non-empty data-v or visible text under a text
// header.
func (s sortable) sortsOn(t *testing.T, table string, row, col int) {
	t.Helper()
	cell := s.rows[row][col]
	v, ok := cell.attrs["data-v"]
	if s.types[col] == "num" {
		if !ok || (v != "" && !plainDecimal(v)) {
			t.Errorf("%s column %s: sort value %q (present %v), want a plain decimal or empty", table, s.keys[col], v, ok)
		}
		return
	}
	if v == "" && visible(s.cells[row][col]) == "" {
		t.Errorf("%s column %s: row %d has nothing to sort on: %s", table, s.keys[col], row, s.cells[row][col])
	}
}

// plainDecimal reports whether v is an optional minus, digits and an
// optional fraction: a number JavaScript's parseFloat reads in full, where
// a ratio such as "2/3" would read as 2.
func plainDecimal(v string) bool {
	v = strings.TrimPrefix(v, "-")
	whole, frac, dotted := strings.Cut(v, ".")
	digits := func(s string) bool {
		for _, r := range s {
			if r < '0' || r > '9' {
				return false
			}
		}
		return s != ""
	}
	return digits(whole) && (!dotted || digits(frac))
}

// dashesSortEmpty expects every cell of the table that shows "—" to sort as
// empty, an empty data-v, which the script puts last in both directions,
// never as the dash itself.
func dashesSortEmpty(t *testing.T, body, table string) {
	t.Helper()
	s := tableOf(t, body, table)
	for r, cells := range s.rows {
		for i, cell := range cells {
			if visible(s.cells[r][i]) != "—" {
				continue
			}
			if v, ok := cell.attrs["data-v"]; !ok || v != "" {
				t.Errorf("%s row %d column %s shows %q but sorts by %q (present %v), want an empty data-v",
					table, r, s.keys[i], visible(s.cells[r][i]), v, ok)
			}
		}
	}
}

// column is the index of key's header.
func (s sortable) column(t *testing.T, key string) int {
	t.Helper()
	i := slices.Index(s.keys, key)
	if i < 0 {
		t.Fatalf("no column %q in %q", key, s.keys)
	}
	return i
}

// valueOf is the data-v of key's cell in the row whose first cells hold
// link, read from the raw table markup.
func valueOf(t *testing.T, body, table, link, key string) string {
	t.Helper()
	s := tableOf(t, body, table)
	row := rowWith(t, byID(t, body, table), link)
	cells := named(row, "td")
	col := s.column(t, key)
	if col >= len(cells) {
		t.Fatalf("row of %s has %d cells, no column %s", link, len(cells), key)
	}
	v, ok := startOf(t, cells[col]).attrs["data-v"]
	if !ok {
		t.Fatalf("the %s cell of %s carries no data-v: %s", key, link, cells[col])
	}
	return v
}

func sameDecimal(t *testing.T, got, expected string) {
	t.Helper()
	g, ok1 := new(big.Rat).SetString(got)
	w, ok2 := new(big.Rat).SetString(expected)
	if !ok1 || !ok2 || g.Cmp(w) != 0 {
		t.Errorf("sort value %q, want the decimal %s", got, expected)
	}
}

// TestUISortableTablesDeclareKeysAndValues pins AC-13: Now, Queue, Backlog and
// Finished are tables with an id whose headers name a key and a type and take
// keyboard focus, and every sortable cell has something to sort on: a
// decimal or empty data-v under a numeric header, a value or visible text
// under a text one. Now's pipeline sorts by the fraction of its stages done;
// Backlog's age sorts numerically by seconds.
func TestUISortableTablesDeclareKeysAndValues(t *testing.T) {
	f := pipelineFixture(t)
	f.seedTask(t, 10, "research", "queued")
	f.seedTask(t, 11, "research", "queued")
	f.runningRoute(t, 20, costs("0.5")...)
	f.seedTask(t, 21, "research", "running", stage{id: "execute", kind: "execute", attempt: 1, state: "succeeded"})
	f.openGate(t, 21, "decision", 210, nil)
	f.seedTask(t, 30, "research", "done",
		stage{id: "execute", kind: "execute", attempt: 1, state: "succeeded", invs: costs("0.25", "0.05")},
		stage{id: "deliver", kind: "deliver", attempt: 1, state: "succeeded"})
	f.closeAt(t, 30, "done", "delivered", nil, plus(10*time.Minute))
	f.seedTask(t, 31, "research", "cancelled", stage{id: "execute", kind: "execute", attempt: 1, state: "stopped", invs: costs(nil)})
	f.closeAt(t, 31, "cancelled", "cancelled", nil, plus(5*time.Minute))
	f.seedTask(t, 40, "research", "backlog")
	body := page(t, f.screen(at(plus(time.Hour))), "/ui/", http.StatusOK)

	for _, c := range []struct {
		block, table string
		keys         []string
		rows         int
	}{
		{"now", "now-table", nowKeys, 2},
		{"queue", "queue-table", queueKeys, 2},
		{"backlog", "backlog-table", backlogKeys, 1},
		{"recent", "recent-table", recentKeys, 2},
	} {
		shows(t, byID(t, body, c.block), `id="`+c.table+`"`)
		s := tableOf(t, body, c.table)
		var declared []string
		for i, key := range s.keys {
			if key == "" {
				continue
			}
			declared = append(declared, key)
			if s.types[i] != "num" && s.types[i] != "text" {
				t.Errorf("%s column %s has data-type %q", c.table, key, s.types[i])
			}
			if s.heads[i].attrs["tabindex"] != "0" {
				t.Errorf("%s column %s takes no keyboard focus: tabindex %q", c.table, key, s.heads[i].attrs["tabindex"])
			}
		}
		if !slices.Equal(declared, c.keys) {
			t.Errorf("%s sorts by %q, want %q", c.table, declared, c.keys)
		}
		want(t, len(s.rows), c.rows)
		for r, cells := range s.rows {
			want(t, len(cells), len(s.keys))
			for i := range cells {
				if s.keys[i] != "" {
					s.sortsOn(t, c.table, r, i)
				}
			}
		}
	}
	nowTbl := tableOf(t, body, "now-table")
	want(t, nowTbl.types[nowTbl.column(t, "pipeline")], "num")
	sameDecimal(t, valueOf(t, body, "now-table", taskLink(21), "pipeline"), "0.5")
	sameDecimal(t, valueOf(t, body, "now-table", taskLink(20), "pipeline"), "0")
	backlogTbl := tableOf(t, body, "backlog-table")
	want(t, backlogTbl.types[backlogTbl.column(t, "age")], "num")
	sameDecimal(t, valueOf(t, body, "backlog-table", taskLink(40), "age"), "3600")
	sameDecimal(t, valueOf(t, body, "queue-table", taskLink(11), "pos"), "2")
	sameDecimal(t, valueOf(t, body, "now-table", taskLink(20), "cost"), "0.5")
	sameDecimal(t, valueOf(t, body, "recent-table", taskLink(30), "cost"), "0.3")
	want(t, valueOf(t, body, "recent-table", taskLink(31), "cost"), "")
	sameDecimal(t, valueOf(t, body, "recent-table", taskLink(30), "duration"), "600")
	finished := html.UnescapeString(valueOf(t, body, "recent-table", taskLink(30), "finished"))
	want(t, instant(finished).Equal(instant(plus(10*time.Minute))), true)
}

// fractionOf parses a plain decimal sort value as JavaScript's parseFloat
// would.
func fractionOf(t *testing.T, v string) float64 {
	t.Helper()
	if !plainDecimal(v) {
		t.Fatalf("sort value %q is not a plain decimal", v)
	}
	f, err := strconv.ParseFloat(v, 64)
	must(t, err)
	return f
}

// TestUIRecentSortsPipelineByFractionAndDashesLast pins AC-4 (K-210, K-211):
// Now's pipeline cell sorts by done over total as one plain decimal, so
// 2/3 sorts between 1/2 and 1, not as 2; and a cell showing "—" in Now,
// Queue, Backlog or Finished sorts as empty, last whichever way the column
// sorts.
func TestUIRecentSortsPipelineByFractionAndDashesLast(t *testing.T) {
	f := pipelineFixture(t)
	f.seedTask(t, 10, "research", "queued")
	f.runningRoute(t, 20, costs(nil)...)
	f.seedTask(t, 21, "research", "running", stage{id: "execute", kind: "execute", attempt: 1, state: "succeeded"})
	f.seedTask(t, 22, "dev.repo-lite", "running", stage{id: "implement", kind: "execute", attempt: 1, state: "succeeded"})
	f.seedTask(t, 23, "dev.repo-lite", "running",
		stage{id: "implement", kind: "execute", attempt: 1, state: "succeeded"},
		stage{id: "check", kind: "check", attempt: 1, state: "succeeded"})
	f.seedTask(t, 30, "research", "done",
		stage{id: "execute", kind: "execute", attempt: 1, state: "succeeded"},
		stage{id: "deliver", kind: "deliver", attempt: 1, state: "succeeded"})
	f.closeAt(t, 30, "done", "delivered", "notes/a.md@"+string(commitSHA()), plus(10*time.Minute))
	f.seedTask(t, 31, "dev.repo-lite", "cancelled",
		stage{id: "implement", kind: "execute", attempt: 1, state: "succeeded"},
		stage{id: "check", kind: "check", attempt: 1, state: "succeeded"},
		stage{id: "deliver", kind: "deliver", attempt: 1, state: "failed", failure: "transient"})
	f.closeAt(t, 31, "cancelled", "cancelled", nil, plus(9*time.Minute))
	f.seedTask(t, 40, "research", "backlog")
	write(t, f.db, "UPDATE tasks SET primary_repo=NULL WHERE id IN (?,?)", id(31), id(40))
	body := page(t, f.screen(at(plus(time.Hour))), "/ui/", http.StatusOK)

	fractions := map[int]float64{20: 0, 21: 0.5, 22: 1.0 / 3, 23: 2.0 / 3}
	order := []int{23, 21, 22, 20}
	value := func(n int) float64 { return fractionOf(t, valueOf(t, body, "now-table", taskLink(n), "pipeline")) }
	for n, expected := range fractions {
		if got := value(n); got < expected-1e-6 || got > expected+1e-6 {
			t.Errorf("task %d's pipeline sorts as %v, want %v", n, got, expected)
		}
	}
	slices.SortFunc(order, func(a, b int) int { return cmpFloat(value(a), value(b)) })
	want(t, encoded(t, order), encoded(t, []int{20, 22, 21, 23}))

	want(t, valueOf(t, body, "recent-table", taskLink(31), "repo"), "")
	want(t, valueOf(t, body, "recent-table", taskLink(31), "labels"), "")
	want(t, valueOf(t, body, "backlog-table", taskLink(40), "repo"), "")
	want(t, valueOf(t, body, "backlog-table", taskLink(40), "labels"), "")
	dashesSortEmpty(t, body, "recent-table")
	dashesSortEmpty(t, body, "backlog-table")
	dashesSortEmpty(t, body, "queue-table")
	dashesSortEmpty(t, body, "now-table")
	want(t, valueOf(t, body, "now-table", taskLink(20), "cost"), "")
	want(t, valueOf(t, body, "queue-table", taskLink(10), "why"), "")
}

func cmpFloat(a, b float64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}
