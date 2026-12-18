package step12_test

import (
	"net/http"
	"slices"
	"strings"
	"testing"
)

// nowKeys are Now's columns, in order: the same cells in every row.
var nowKeys = []string{"seq", "tier", "task", "type", "phase", "pipeline", "model", "account", "cost"}

// longTitle is a title far wider than any title column.
var longTitle = "Rework the vault delivery so a note that names " + strings.Repeat("a very long subject ", 5) + "ends here"

// nowColumnsFixture holds Now rows that used to drift apart: a long title, a
// two-stage and a three-stage pipeline, a routed running run with a cost, a
// gate, a retry, a task between stages and a run with no cost reported.
func nowColumnsFixture(t *testing.T) *fixture {
	t.Helper()
	f := pipelineFixture(t)
	// Room for both routed runs, so the retry's first wait is its backoff.
	f.cfg.Limits.AgentSlots = 5
	f.cfg.Routing.Accounts[0].MaxConcurrent = 5
	f.runningRoute(t, 20, costs("0.25", "0.15")...)
	write(t, f.db, "UPDATE tasks SET title=? WHERE id=?", longTitle, id(20))
	f.seedTask(t, 21, "dev.repo-lite", "running",
		stage{id: "implement", kind: "execute", attempt: 1, state: "failed", failure: "limit"},
		stage{id: "implement", kind: "execute", attempt: 2, state: "waiting"})
	f.seedTask(t, 22, "research", "running", stage{id: "execute", kind: "execute", attempt: 1, state: "succeeded"})
	f.openGate(t, 22, "decision", 220, nil)
	write(t, f.db, "UPDATE gates SET question='Which host serves the notes?' WHERE task_id=?", id(22))
	f.seedTask(t, 24, "dev.repo-lite", "running", stage{id: "implement", kind: "execute", attempt: 1, state: "succeeded"})
	f.runningRoute(t, 25, costs(nil)...)
	return f
}

// nowRow is the cells of task n's Now row, by column key.
func nowRow(t *testing.T, now string, n int) map[string]string {
	t.Helper()
	s := tableOf(t, now, "now-table")
	row := rowWith(t, byID(t, now, "now-table"), taskLink(n))
	cells := named(row, "td")
	if len(cells) != len(s.keys) {
		t.Fatalf("task %d's Now row has %d cells under %d columns:\n%s", n, len(cells), len(s.keys), row)
	}
	out := map[string]string{}
	for i, key := range s.keys {
		out[key] = cells[i]
	}
	return out
}

// TestUINowIsATableWithTheSameColumnsInEveryRow pins AC-1 and AC-2: Now is
// one sortable table, one row per task, every row holding exactly the cells
// its header names, in order, none spanning another, so each column (the
// pipeline's first circle included) starts at the same x in every row.
func TestUINowIsATableWithTheSameColumnsInEveryRow(t *testing.T) {
	f := nowColumnsFixture(t)
	body := page(t, f.screen(at(epoch)), "/ui/", http.StatusOK)
	now := byID(t, body, "now")
	want(t, len(named(now, "table")), 1)
	want(t, len(named(now, "article")), 0)
	shows(t, visible(named(now, "h2")[0]), "Now (5)")

	s := tableOf(t, body, "now-table")
	if !slices.Equal(s.keys, nowKeys) {
		t.Fatalf("Now's columns are %q, want %q", s.keys, nowKeys)
	}
	want(t, s.types[s.column(t, "cost")], "num")
	want(t, len(s.rows), 5)
	for r, cells := range s.rows {
		want(t, len(cells), len(nowKeys))
		for i, cell := range cells {
			for _, span := range []string{"colspan", "rowspan"} {
				if _, ok := cell.attrs[span]; ok {
					t.Errorf("row %d's %s cell spans columns: %s", r, nowKeys[i], s.cells[r][i])
				}
			}
			if nowKeys[i] != "pipeline" && len(withClass(s.cells[r][i], "node")) > 0 {
				t.Errorf("row %d's %s cell holds pipeline circles: %s", r, nowKeys[i], s.cells[r][i])
			}
		}
		pipeline := s.cells[r][s.column(t, "pipeline")]
		first := strings.Index(pipeline, `class="node`)
		if first < 0 {
			t.Errorf("row %d's pipeline cell holds no circle: %s", r, pipeline)
			continue
		}
		if lead := visible(pipeline[:first]); lead != "" {
			t.Errorf("row %d's first circle follows %q, not the start of its column", r, lead)
		}
	}
	for n, states := range map[int][]string{
		20: {"run", "pending"},
		21: {"retry", "pending", "pending"},
		22: {"gate", "pending"},
		24: {"done", "pending", "pending"},
	} {
		pipeline := nowRow(t, now, n)["pipeline"]
		if got := nodeStates(pipeline); !slices.Equal(got, states) {
			t.Errorf("task %d's pipeline cell holds circles %q, want %q", n, got, states)
		}
	}
	before(t, visible(nowRow(t, now, 21)["pipeline"]), "implement", "check", "deliver")
	want(t, startOf(t, rowWith(t, now, taskLink(22))).hasClass("gated"), true)
	want(t, startOf(t, rowWith(t, now, taskLink(20))).hasClass("gated"), false)
}

// TestUINowColumnsHoldOneThingEach pins AC-1 and AC-2's cells: the title
// links to the task and carries its full text in a title attribute; type,
// phase, model (model and effort), account and cost each sit in their own
// column, "—" where a row has none, and a cost sorts by its decimal.
func TestUINowColumnsHoldOneThingEach(t *testing.T) {
	f := nowColumnsFixture(t)
	body := page(t, f.screen(at(epoch)), "/ui/", http.StatusOK)
	now := byID(t, body, "now")

	running := nowRow(t, now, 20)
	want(t, encoded(t, anchorTexts(running["task"], taskLink(20))), encoded(t, []string{longTitle}))
	if !slices.Contains(titles(running["task"]), longTitle) {
		t.Errorf("the title cell carries no title attribute with the full title: %q", titles(running["task"]))
	}
	want(t, visible(running["type"]), "research")
	shows(t, visible(running["phase"]), "execute running")
	want(t, visible(running["model"]), "pinned-model · high")
	want(t, visible(running["account"]), "primary-account")
	want(t, visible(running["cost"]), "$0.40")
	sameDecimal(t, valueOf(t, body, "now-table", taskLink(20), "cost"), "0.4")

	retry := nowRow(t, now, 21)
	want(t, visible(retry["type"]), "dev.repo-lite")
	shows(t, visible(retry["phase"]), "retry", "attempt 2 after limit")
	shows(t, strings.Join(titles(retry["phase"]), "\n"), minute)

	gated := nowRow(t, now, 22)
	shows(t, visible(gated["phase"]), "waiting on you", "decision")
	shows(t, strings.Join(titles(gated["phase"]), "\n"), "Which host serves the notes?")

	between := nowRow(t, now, 24)
	shows(t, visible(between["phase"]), "between stages")
	for _, row := range []map[string]string{gated, between} {
		want(t, visible(row["model"]), "—")
		want(t, visible(row["account"]), "—")
	}

	unknown := nowRow(t, now, 25)
	want(t, visible(unknown["model"]), "pinned-model · high")
	want(t, visible(unknown["cost"]), "—")
	want(t, valueOf(t, body, "now-table", taskLink(25), "cost"), "")
	dashesSortEmpty(t, body, "now-table")
	for _, key := range []string{"type", "phase", "model", "account", "cost"} {
		for n, row := range map[int]map[string]string{20: running, 21: retry, 22: gated, 24: between, 25: unknown} {
			if strings.Contains(row[key], "tasks/") {
				t.Errorf("task %d's %s cell holds the task link: %s", n, key, row[key])
			}
		}
	}
}

// TestUINowFragmentRendersTheSameTable pins AC-2: /ui/live renders Now as
// the same table, byte for byte, as the page at one clock.
func TestUINowFragmentRendersTheSameTable(t *testing.T) {
	h := nowColumnsFixture(t).screen(at(epoch))
	screen := byID(t, page(t, h, "/ui/", http.StatusOK), "now")
	live := byID(t, page(t, h, "/ui/live", http.StatusOK), "now")
	want(t, live, screen)
	shows(t, live, `id="now-table"`)
}

// TestUINowTitlesTruncateWithEllipsis pins AC-1's long title: the stylesheet
// ends text that overflows its column with an ellipsis, the full title
// staying in the link's text and title.
func TestUINowTitlesTruncateWithEllipsis(t *testing.T) {
	h := nowColumnsFixture(t).screen(at(epoch))
	css := get(t, h, "/ui/static/faro.css", token).Body.String()
	compact := strings.Join(strings.Fields(css), "")
	if !strings.Contains(compact, "text-overflow:ellipsis") {
		t.Error("the stylesheet never ends overflowing text with an ellipsis")
	}
}
