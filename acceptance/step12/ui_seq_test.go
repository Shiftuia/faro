package step12_test

import (
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The column keys of the screen's other task tables, in order; Now's are nowKeys.
var (
	queueKeys   = []string{"seq", "tier", "pos", "task", "class", "repo", "waiting", "why"}
	backlogKeys = []string{"seq", "task", "repo", "type", "tier", "class", "labels", "age"}
	recentKeys  = []string{"seq", "task", "repo", "type", "outcome", "finished", "duration", "cost", "labels"}
)

const (
	// seqMinPx is the least the '#' column keeps: a five-digit seq such as
	// #24645 at 7 px a character, plus the cell's 0.4rem padding each side.
	seqMinPx = 6*7 + 2*0.4*16
	// iframeTablePx is a section's table at the 1600 px viewport ui-shots
	// photographs as the HQ iframe: the body's and a section's padding and
	// border taken off as for tableWidthPx.
	iframeTablePx = 1600 - 2*16 - 2*0.6*16 - 2
)

// fixedBeforePx is, per task table, what its columns beside the title took
// before task 24645 at any viewport, so the title had the table's width less
// this: Now's type, phase, pipeline, model, account and cost (47.5rem),
// Queue's pos, class, repo, waiting and why (42rem), Recent's pipeline,
// outcome, ref, duration, cost and finished (45.5rem). Backlog's columns had
// no width and took their content; Queue's class, repo and waiting widths
// (25rem), which show the same values, stand in for them.
var fixedBeforePx = map[string]float64{
	"now-table":     47.5 * 16,
	"queue-table":   42 * 16,
	"backlog-table": 25 * 16,
	"recent-table":  45.5 * 16,
}

// taskTablesOf are the ids of every table of body whose rows link a task
// page: a task list, whatever block holds it.
func taskTablesOf(t *testing.T, body string) []string {
	t.Helper()
	var out []string
	for _, table := range named(body, "table") {
		for _, td := range named(table, "td") {
			if strings.Contains(td, `href="tasks/`) {
				out = append(out, startOf(t, table).attrs["id"])
				break
			}
		}
	}
	return out
}

// hrefOf is the one link of a cell, failing when it holds none or several.
func hrefOf(t *testing.T, table string, row int, key, cell string) string {
	t.Helper()
	links := named(cell, "a")
	if len(links) != 1 {
		t.Fatalf("%s row %d's %s cell holds %d links, want 1: %s", table, row, key, len(links), cell)
	}
	return startOf(t, links[0]).attrs["href"]
}

// TestUITaskTablesLeadWithTheSeq pins task 24645's AC-1: every table on the
// screen and the Pipelines page that lists tasks (Now, Queue, Backlog and
// Recent on the screen) starts with a sortable '#' column, keyed seq and
// sorting as a number, whose cell reads #<seq> and links the task's page as
// its title does, sorting by the bare seq; the column is wide enough for a
// five-digit seq at a 1280 px viewport inside HQ.
func TestUITaskTablesLeadWithTheSeq(t *testing.T) {
	f := fitFixture(t)
	h := f.screen(at(plus(time.Hour)))
	rules := cssRules(get(t, h, "/ui/static/faro.css", token).Body.String())
	sections := map[string]string{"now-table": "now", "queue-table": "queue", "backlog-table": "backlog", "recent-table": "recent"}
	for _, path := range []string{"/ui/", "/ui/work-types"} {
		body := page(t, h, path, http.StatusOK)
		tables := taskTablesOf(t, body)
		if path == "/ui/" {
			for id := range sections {
				if !slices.Contains(tables, id) {
					t.Errorf("the screen lists no task in %s: %q", id, tables)
				}
			}
		}
		for _, table := range tables {
			s := tableOf(t, body, table)
			if len(s.keys) == 0 || s.keys[0] != "seq" {
				t.Errorf("%s on %s has columns %q, want seq first", table, path, s.keys)
				continue
			}
			head := named(named(byID(t, body, table), "thead")[0], "th")[0]
			want(t, visible(head), "#")
			want(t, s.types[0], "num")
			want(t, s.heads[0].attrs["tabindex"], "0")
			title := s.column(t, "task")
			for r, cells := range s.cells {
				href := hrefOf(t, table, r, "seq", cells[0])
				want(t, href, hrefOf(t, table, r, "task", cells[title]))
				task, ok := strings.CutPrefix(href, "tasks/")
				if !ok {
					t.Fatalf("%s row %d's seq links %q, not a task page", table, r, href)
				}
				seq := strconv.Itoa(scalar[int](t, f.db, "SELECT seq FROM tasks WHERE id=?", task))
				want(t, visible(cells[0]), "#"+seq)
				want(t, s.rows[r][0].attrs["data-v"], seq)
			}
			around := []string{"live", sections[table], table}
			if px := layoutAt(t, rules, byID(t, body, table), around, tableWidthPx)[0]; px < seqMinPx {
				t.Errorf("%s's '#' column is %.1f px at a 1280 px viewport in HQ, want at least %.1f for a five-digit seq", table, px, seqMinPx)
			}
		}
	}
}

// TestUITaskTitleColumnIsAboutFortyPercentNarrower pins task 24645's AC-2 at
// the 1600 px viewport of the HQ iframe: every task table's title column is
// 25% to 55% narrower than it was before (fixedBeforePx), the columns
// together never wider than the table there or at a 1280 px viewport inside
// HQ. Its one-line ellipsis and the full title in the cell's title
// attribute are TestUITablesFitTheScreen's.
func TestUITaskTitleColumnIsAboutFortyPercentNarrower(t *testing.T) {
	h := fitFixture(t).screen(at(plus(time.Hour)))
	rules := cssRules(get(t, h, "/ui/static/faro.css", token).Body.String())
	body := page(t, h, "/ui/", http.StatusOK)
	for _, c := range taskTables {
		table := byID(t, body, c.table)
		around := []string{"live", c.section, c.table}
		title := tableOf(t, body, c.table).column(t, "task")
		for _, px := range []float64{tableWidthPx, iframeTablePx} {
			if sum := fixedSum(layoutAt(t, rules, table, around, px)); sum > px {
				t.Errorf("%s's column widths add up to %.1f px, wider than its %.1f px table", c.table, sum, px)
			}
		}
		before := iframeTablePx - fixedBeforePx[c.table]
		got := distribute(layoutAt(t, rules, table, around, iframeTablePx), iframeTablePx)[title]
		if ratio := got / before; ratio < 0.45 || ratio > 0.75 {
			t.Errorf("%s's title column is %.0f px at a 1600 px viewport, %.0f%% of the %.0f px it had, want about 60%% (45%% to 75%%)",
				c.table, got, 100*ratio, before)
		}
	}
}

// layoutAt is the width the stylesheet gives each column of table, by its
// header cell or its col, in a table px wide; 0 for a column with none.
func layoutAt(t *testing.T, rules []cssRule, table string, around []string, px float64) []float64 {
	t.Helper()
	heads := named(named(table, "thead")[0], "th")
	cols := named(table, "col")
	out := make([]float64, len(heads))
	for i, th := range heads {
		out[i] = columnWidthAt(rules, element{tag: startOf(t, th), nth: i + 1, siblings: len(heads), enclosing: around}, px)
		if i < len(cols) {
			out[i] = max(out[i], columnWidthAt(rules, element{tag: startOf(t, cols[i]), nth: i + 1, siblings: len(cols), enclosing: around}, px))
		}
	}
	return out
}

func fixedSum(widths []float64) float64 {
	sum := 0.0
	for _, w := range widths {
		sum += w
	}
	return sum
}

// distribute lays widths out as a fixed table px wide does: the columns
// without a width share what the others leave equally; when every column
// has one, they grow in proportion to fill the table.
func distribute(widths []float64, px float64) []float64 {
	out := slices.Clone(widths)
	sum, auto := fixedSum(widths), 0
	for _, w := range widths {
		if w <= 0 {
			auto++
		}
	}
	for i, w := range out {
		switch {
		case auto > 0 && w <= 0:
			out[i] = max(0, (px-sum)/float64(auto))
		case auto == 0 && sum > 0 && sum < px:
			out[i] = w * px / sum
		}
	}
	return out
}
