package step12_test

import (
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// The screen must fit a 1280 px viewport inside HQ, whose sidebar leaves
// about 980 px of page. No browser runs here, so the layout is pinned through
// the markup and the stylesheet's own rules at that width.
const (
	contentWidthPx = 980
	// bodyWidthPx is the body's content box there: its 1rem padding each side.
	bodyWidthPx = contentWidthPx - 2*16
	// tableWidthPx is a section's table there: a section's 0.6rem padding and
	// 1px border each side.
	tableWidthPx = bodyWidthPx - 2*0.6*16 - 2
	// titleMinPx is the least the title column keeps beside the fixed ones.
	titleMinPx = 120
)

// seqOf is task n's stored seq, the number its branch and note are named by.
func seqOf(t *testing.T, f *fixture, n int) int {
	t.Helper()
	return scalar[int](t, f.db, "SELECT seq FROM tasks WHERE id=?", id(n))
}

// branchOf is the branch the local-branch deliverer names for task n:
// faro/<seq>-<last 8 of the task id>.
func branchOf(t *testing.T, f *fixture, n int) string {
	t.Helper()
	task := id(n)
	return "faro/" + strconv.Itoa(seqOf(t, f, n)) + "-" + task[len(task)-8:]
}

// branchRefOf is task n's delivery ref on its branch at commit.
func branchRefOf(t *testing.T, f *fixture, n int, commit string) string {
	t.Helper()
	return "refs/heads/" + branchOf(t, f, n) + "@" + commit
}

// noteRefOf is task n's delivery ref as the vault deliverer writes it:
// <dir>/<date-slug>-<seq>.md at commit.
func noteRefOf(t *testing.T, f *fixture, n int, dir, dateSlug, commit string) string {
	t.Helper()
	return dir + "/" + dateSlug + "-" + strconv.Itoa(seqOf(t, f, n)) + ".md@" + commit
}

// noteFileOf is the file name of a note's delivery ref.
func noteFileOf(ref string) string {
	path, _, _ := strings.Cut(ref, "@")
	return path[strings.LastIndexByte(path, '/')+1:]
}

// refWords are the words of a ref cell: its visible text split at spaces and
// at the separators a short form may use between name and commit.
func refWords(cell string) []string {
	return strings.FieldsFunc(visible(cell), func(r rune) bool { return r == ' ' || r == '·' || r == '@' })
}

// TestUIRecentRefIsShort pins AC-1's short refs in Recent: a branch reads
// faro/<seq> and its short commit, a vault note note #<seq> and its short
// commit, nothing else; the full ref, so the note's file name, is in a title.
func TestUIRecentRefIsShort(t *testing.T) {
	f := pipelineFixture(t)
	f.seedTask(t, 30, "research", "done",
		stage{id: "execute", kind: "execute", attempt: 1, state: "succeeded"},
		stage{id: "deliver", kind: "deliver", attempt: 1, state: "succeeded"})
	note := noteRefOf(t, f, 30, "inbox", "2026-12-06-analysis-subscription-and-account-limits-today-and-their-design-",
		"5f8e618e0123456789abcdef0123456789abcdef")
	f.closeAt(t, 30, "done", "delivered", note, plus(10*time.Minute))
	f.seedTask(t, 31, "dev.repo-lite", "done",
		stage{id: "implement", kind: "execute", attempt: 1, state: "succeeded"},
		stage{id: "check", kind: "check", attempt: 1, state: "succeeded"},
		stage{id: "deliver", kind: "deliver", attempt: 1, state: "succeeded"})
	branch := branchRefOf(t, f, 31, "c0ffee12"+strings.Repeat("d", 32))
	f.closeAt(t, 31, "done", "checked", branch, plus(20*time.Minute))
	body := page(t, f.screen(at(plus(time.Hour))), "/ui/", http.StatusOK)
	s := tableOf(t, body, "recent-table")

	for _, c := range []struct {
		n     int
		words []string
		title string
	}{
		{30, []string{"note", "#" + strconv.Itoa(seqOf(t, f, 30)), "5f8e618e"}, noteFileOf(note)},
		{31, []string{"faro/" + strconv.Itoa(seqOf(t, f, 31)), "c0ffee12"}, branch},
	} {
		cells := named(rowWith(t, byID(t, body, "recent-table"), taskLink(c.n)), "td")
		cell := cells[s.column(t, "ref")]
		if got := refWords(cell); !slices.Equal(got, c.words) {
			t.Errorf("task %d's ref reads %q, want %q", c.n, got, c.words)
		}
		if !slices.ContainsFunc(titles(cell), func(v string) bool { return strings.Contains(v, c.title) }) {
			t.Errorf("task %d's ref cell carries no title holding %s: %q", c.n, c.title, titles(cell))
		}
	}
}

// tableColumns are the columns of every table the UI renders, by page.
var tableColumns = []struct {
	path, table string
	keys        []string
}{
	{"/ui/", "now-table", nowKeys},
	{"/ui/", "queue-table", []string{"pos", "task", "class", "repo", "waiting", "why"}},
	{"/ui/", "recent-table", []string{"task", "pipeline", "outcome", "ref", "duration", "cost", "finished"}},
	{"/ui/tasks/" + id(71), "history-table", []string{"stage", "attempt", "verdict", "started", "duration", "cost"}},
	{"/ui/work-types", "work-types-table", []string{"name", "pipeline", "version", "status", "open", "total"}},
}

// fitFixture holds a row in every table, the task tables' with a title far
// wider than its column: a queued, a running and a delivered task, and task
// 71's history.
func fitFixture(t *testing.T) *fixture {
	t.Helper()
	f := pipelineFixture(t)
	f.seedTask(t, 10, "research", "queued")
	f.runningRoute(t, 20, costs("0.5")...)
	f.seedTask(t, 30, "research", "done",
		stage{id: "execute", kind: "execute", attempt: 1, state: "succeeded", invs: costs("0.25")},
		stage{id: "deliver", kind: "deliver", attempt: 1, state: "succeeded"})
	f.closeAt(t, 30, "done", "delivered",
		noteRefOf(t, f, 30, "inbox", "2026-12-06-analysis-subscription-and-account-limits", string(commitSHA())), plus(10*time.Minute))
	f.deliveredTask(t)
	for _, n := range []int{10, 20, 30, 71} {
		write(t, f.db, "UPDATE tasks SET title=? WHERE id=?", longTitle, id(n))
	}
	return f
}

// TestUIEveryTableKeepsItsColumns pins the column set of every table: each
// header names its columns in order and every body row holds one cell per
// column, so no column is dropped to make a table fit.
func TestUIEveryTableKeepsItsColumns(t *testing.T) {
	h := fitFixture(t).screen(at(plus(time.Hour)))
	for _, c := range tableColumns {
		s := tableOf(t, page(t, h, c.path, http.StatusOK), c.table)
		if !slices.Equal(s.keys, c.keys) {
			t.Errorf("%s's columns are %q, want %q", c.table, s.keys, c.keys)
		}
		if len(s.rows) == 0 {
			t.Errorf("%s has no rows", c.table)
		}
		for r, cells := range s.rows {
			if len(cells) != len(c.keys) {
				t.Errorf("%s row %d has %d cells under %d columns", c.table, r, len(cells), len(c.keys))
			}
		}
	}
}

// taskTables are the screen's tables with a title column, and the columns
// that may share the width left beside the fixed ones with the title.
var taskTables = []struct {
	section, table string
	flexible       []string
}{
	{"now", "now-table", []string{"task"}},
	{"queue", "queue-table", []string{"task", "why"}},
	{"recent", "recent-table", []string{"task"}},
}

// TestUITablesFitTheScreen pins AC-1's layout at a 1280 px viewport inside
// HQ: nothing is wider than the page, so the page never scrolls sideways;
// Now, Queue and Recent lay out with fixed column widths, every column but
// the title (and Queue's why) given one, together leaving the title its
// room; the title cell is one line ending in an ellipsis, the link reading
// the full title, the full title also in a title attribute.
func TestUITablesFitTheScreen(t *testing.T) {
	h := fitFixture(t).screen(at(plus(time.Hour)))
	rules := cssRules(get(t, h, "/ui/static/faro.css", token).Body.String())
	for _, r := range rules {
		for _, prop := range []string{"width", "min-width"} {
			if px, ok := absolutePx(r.decls[prop]); ok && px > bodyWidthPx {
				t.Errorf("%q sets %s %s, wider than the %d px page at a 1280 px viewport in HQ", r.selectors, prop, r.decls[prop], bodyWidthPx)
			}
		}
	}

	body := page(t, h, "/ui/", http.StatusOK)
	for _, c := range taskTables {
		around := []string{"live", c.section, c.table}
		table := byID(t, body, c.table)
		if v := applied(rules, element{tag: startOf(t, table), enclosing: around[:2]}, "table-layout"); !slices.Contains(v, "fixed") {
			t.Errorf("%s does not lay out with fixed column widths: table-layout %q", c.table, v)
		}
		fixedColumnsLeaveTitleRoom(t, rules, table, c.table, around, c.flexible)

		s := tableOf(t, body, c.table)
		col := s.column(t, "task")
		for r, cells := range s.cells {
			cell := element{tag: s.rows[r][col], nth: col + 1, siblings: len(cells), enclosing: around}
			links := named(cells[col], "a")
			if len(links) != 1 {
				t.Fatalf("%s row %d's title cell holds %d links, want 1: %s", c.table, r, len(links), cells[col])
			}
			want(t, visible(links[0]), longTitle)
			if !slices.Contains(titles(cells[col]), longTitle) {
				t.Errorf("%s row %d's title cell carries no title attribute with the full title: %q", c.table, r, titles(cells[col]))
			}
			link := element{tag: startOf(t, links[0]), nth: 1, siblings: 1, enclosing: around}
			if !truncates(rules, cell) && !truncates(rules, link) {
				t.Errorf("%s row %d's title is not one line ending in an ellipsis (white-space nowrap, overflow hidden, text-overflow ellipsis on its cell or link): %s",
					c.table, r, startOf(t, cells[col]).attrs)
			}
		}
	}
}

// fixedColumnsLeaveTitleRoom expects every column of table but the flexible
// ones to have a width, by its header cell or its col, and those widths to
// leave the title titleMinPx of the table's width at a 1280 px viewport.
func fixedColumnsLeaveTitleRoom(t *testing.T, rules []cssRule, table, tableID string, around, flexible []string) {
	t.Helper()
	heads := named(named(table, "thead")[0], "th")
	cols := named(table, "col")
	sum := 0.0
	for i, th := range heads {
		k := startOf(t, th)
		key := k.attrs["data-key"]
		px := columnWidth(rules, element{tag: k, nth: i + 1, siblings: len(heads), enclosing: around})
		if i < len(cols) {
			px = max(px, columnWidth(rules, element{tag: startOf(t, cols[i]), nth: i + 1, siblings: len(cols), enclosing: around}))
		}
		if slices.Contains(flexible, key) {
			continue
		}
		if px <= 0 {
			t.Errorf("%s column %s has no fixed width, so it can shrink below its content", tableID, key)
		}
		sum += px
	}
	if room := tableWidthPx - sum; room < titleMinPx {
		t.Errorf("%s's fixed columns take %.0f px of its %.0f px at a 1280 px viewport in HQ, leaving the title %.0f px, want at least %d",
			tableID, sum, float64(tableWidthPx), room, titleMinPx)
	}
}

// columnWidth is the width the last rule matching e gives it, or its
// min-width when larger; 0 when none gives one in a unit this test can size.
func columnWidth(rules []cssRule, e element) float64 {
	px := 0.0
	for _, prop := range []string{"width", "min-width"} {
		if v := applied(rules, e, prop); len(v) > 0 {
			if w, ok := lengthPx(v[len(v)-1]); ok {
				px = max(px, w)
			}
		}
	}
	return px
}

// truncates reports whether the rules keep e on one line and end its
// overflow with an ellipsis.
func truncates(rules []cssRule, e element) bool {
	overflow := append(applied(rules, e, "overflow"), applied(rules, e, "overflow-x")...)
	return slices.Contains(applied(rules, e, "white-space"), "nowrap") &&
		slices.ContainsFunc(overflow, func(v string) bool { return v == "hidden" || v == "clip" }) &&
		slices.ContainsFunc(applied(rules, e, "text-overflow"), func(v string) bool { return strings.Contains(v, "ellipsis") })
}

// TestUIHeaderAndCountsWrapAsOneLine pins the header and the counter strip:
// the revision, the slots and every account's chips and usage pill flow in
// one line that wraps cleanly (one flex container that wraps, or inline
// content with no block between), and so do the counts.
func TestUIHeaderAndCountsWrapAsOneLine(t *testing.T) {
	f := windowsFixture(t)
	h := f.screen(at(minute))
	rules := cssRules(get(t, h, "/ui/static/faro.css", token).Body.String())
	body := page(t, h, "/ui/", http.StatusOK)

	header := byID(t, body, "health")
	items := []int{strings.Index(header, "aaaaaaaa"), strings.Index(header, "slots")}
	for _, class := range []string{"chip", "usage"} {
		for _, k := range tokens(header) {
			if !k.closing && k.hasClass(class) {
				items = append(items, k.start)
			}
		}
	}
	if len(items) < 2+8 {
		t.Fatalf("the header holds %d of the revision, slots, 6 chips and 2 pills:\n%s", len(items), header)
	}
	oneWrappingLine(t, rules, "health", header, items)

	counts := byID(t, body, "counts")
	var spans []int
	for _, k := range tokens(counts) {
		if !k.closing && strings.HasPrefix(k.attrs["id"], "count-") {
			spans = append(spans, k.start)
		}
	}
	want(t, len(spans), 7) // running, waiting, queued, backlog, failed, spend, slots
	oneWrappingLine(t, rules, "counts", counts, spans)
}

// blockTags are the elements that start a line of their own.
var blockTags = []string{"p", "div", "ul", "ol", "li", "section", "header", "footer", "article", "table", "br", "h1", "h2", "h3", "h4", "h5", "h6"}

// oneWrappingLine expects the items at the given offsets of markup (the
// element with id) to share one line: their smallest enclosing element is a
// flex container that wraps, or no block element lies between it and any
// item.
func oneWrappingLine(t *testing.T, rules []cssRule, id, markup string, items []int) {
	t.Helper()
	all := tokens(markup)
	type span struct {
		k          htmlTag
		start, end int
	}
	var spans []span
	for _, k := range all {
		if !k.closing {
			spans = append(spans, span{k, k.start, k.start + len(outer(markup, all, k))})
		}
	}
	var line *span
	for i, s := range spans {
		holds := true
		for _, at := range items {
			holds = holds && at >= s.start && at < s.end
		}
		if holds && (line == nil || s.end-s.start < line.end-line.start) {
			line = &spans[i]
		}
	}
	if line == nil {
		t.Fatalf("no element of #%s holds all its items", id)
	}
	around := []string{"live", id}
	e := element{tag: line.k, enclosing: around}
	display := applied(rules, e, "display")
	wraps := append(applied(rules, e, "flex-wrap"), applied(rules, e, "flex-flow")...)
	if (slices.Contains(display, "flex") || slices.Contains(display, "inline-flex")) &&
		slices.ContainsFunc(wraps, func(v string) bool { return strings.Contains(v, "wrap") && !strings.Contains(v, "nowrap") }) {
		return
	}
	for _, s := range spans {
		if s.start <= line.start || !slices.Contains(blockTags, s.k.name) {
			continue
		}
		for _, at := range items {
			if at >= s.start && at < s.end {
				t.Errorf("#%s's line is broken by a <%s %q> around its items; its <%s> is no flex container that wraps (display %q, wrap %q)",
					id, s.k.name, s.k.attrs["class"], line.k.name, display, wraps)
				return
			}
		}
	}
}

// reportedWindows are the windows two accounts last reported: one with only
// a weekly window, one with five windows none of which is five_hour, each
// listed in name order, the order /v1/quota serves them.
var reportedWindows = map[string][]object{
	"acct-weekly": {{"window": "seven_day", "status": "allowed", "resets_at": gateTime}},
	"acct-many": {
		{"window": "codex_primary", "status": "allowed", "resets_at": gateTime},
		{"window": "codex_secondary", "status": "allowed_warning", "resets_at": nil},
		{"window": "daily", "status": nil, "resets_at": nil},
		{"window": "seven_day_sonnet", "status": "rejected", "resets_at": gateTime},
		{"window": "w2", "status": "allowed", "resets_at": gateTime},
	},
}

// windowsFixture configures the accounts of reportedWindows, each with a run
// that reported its windows, stored as its quota.
func windowsFixture(t *testing.T) *fixture {
	t.Helper()
	f := setup(t)
	base := f.cfg.Routing.Accounts[0]
	f.cfg.Routing.Accounts = nil
	for i, name := range []string{"acct-weekly", "acct-many"} {
		account := base
		account.ID = contract.Key(name)
		f.cfg.Routing.Accounts = append(f.cfg.Routing.Accounts, account)
		f.finished(t, 10+i, "execute", "succeeded", "", 5, epoch)
		write(t, f.db, "UPDATE stage_runs SET account_id=?, limit_windows_json=? WHERE id=?", name, encoded(t, reportedWindows[name]), id((10+i)*10))
		seedQuota(t, f, name, (10+i)*10, reportedWindows[name])
	}
	return f
}

// TestUIAccountChipsShowAnyWindows pins AC-2: an account's chips are exactly
// the windows it reported, in /v1/quota's order (by name; reportedWindows
// lists them so), whatever their names and however many:
// one with only seven_day and one with five other windows, no five_hour
// chip or empty slot for a window kind it never reported.
func TestUIAccountChipsShowAnyWindows(t *testing.T) {
	header := byID(t, page(t, windowsFixture(t).screen(at(minute)), "/ui/", http.StatusOK), "health")
	for name, windows := range reportedWindows {
		chips := accountChips(header, name)
		if len(chips) != len(windows) {
			t.Errorf("account %s has %d chips, want one per reported window (%d):\n%q", name, len(chips), len(windows), chips)
			continue
		}
		for i, w := range windows {
			status := "unknown"
			if w["status"] != nil {
				status = w["status"].(string)
			}
			words := strings.FieldsFunc(visible(chips[i]), notKeyRune)
			if !startOf(t, chips[i]).hasClass("chip-"+status) || !slices.Contains(words, w["window"].(string)) {
				t.Errorf("account %s chip %d is %q (classes %q), want window %s with chip-%s", name, i, visible(chips[i]),
					startOf(t, chips[i]).classes(), w["window"], status)
			}
			if resets := strings.Contains(visible(chips[i]), resetsIn); resets != (w["resets_at"] != nil) {
				t.Errorf("account %s chip %s shows %q: %v, want it only when it reports a reset", name, w["window"], resetsIn, resets)
			}
			if slices.Contains(words, "five_hour") {
				t.Errorf("account %s shows a five_hour window it never reported: %q", name, visible(chips[i]))
			}
		}
	}
	hides(t, visible(header), "five_hour", "not reported yet")
}
