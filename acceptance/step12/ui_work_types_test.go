package step12_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/ui"
)

const workTypesPage = "/ui/work-types"

// workTypeKeys are the work-type table's columns: one layout for every row.
var workTypeKeys = []string{"name", "pipeline", "version", "status", "open", "total"}

// typeRow is one work type's row of the page: its cells by column key.
type typeRow map[string]string

// workTypeRows reads the page's work-type table: its column keys must be
// workTypeKeys, every body row has one cell per column, and every cell has
// something to sort on. It returns the rows in page order.
func workTypeRows(t *testing.T, body string) []typeRow {
	t.Helper()
	s := tableOf(t, body, "work-types-table")
	if encoded(t, s.keys) != encoded(t, workTypeKeys) {
		t.Fatalf("work-types-table columns %q, want %q", s.keys, workTypeKeys)
	}
	for i, key := range s.keys {
		wantType := "text"
		if key == "version" || key == "open" || key == "total" {
			wantType = "num"
		}
		want(t, s.types[i], wantType)
		if s.heads[i].attrs["tabindex"] != "0" {
			t.Errorf("work-types column %s takes no keyboard focus", key)
		}
	}
	var out []typeRow
	for r, cells := range s.rows {
		if len(cells) != len(s.keys) {
			t.Fatalf("row %d has %d cells, want one per column %q", r, len(cells), s.keys)
		}
		row := typeRow{}
		for i := range cells {
			s.sortsOn(t, "work-types-table", r, i)
			row[s.keys[i]] = s.cells[r][i]
		}
		out = append(out, row)
	}
	return out
}

// rowNamed is the row whose name cell sorts by name.
func rowNamed(t *testing.T, rows []typeRow, name string) typeRow {
	t.Helper()
	for _, r := range rows {
		if startOf(t, r["name"]).attrs["data-v"] == name {
			return r
		}
	}
	t.Fatalf("no row of %s", name)
	return nil
}

// texts are the visible texts of els.
func texts(els []string) []string {
	out := []string{}
	for _, el := range els {
		out = append(out, visible(el))
	}
	return out
}

// stageDetails are the per-stage details of a row: the elements with the
// stage-detail class inside its one <details>, outside its <summary>.
func stageDetails(t *testing.T, row typeRow) []string {
	t.Helper()
	var all []string
	for _, cell := range row {
		all = append(all, named(cell, "details")...)
	}
	if len(all) != 1 {
		t.Fatalf("the row holds %d <details>, want 1: %v", len(all), row)
	}
	summaries := named(all[0], "summary")
	if len(summaries) != 1 || visible(summaries[0]) == "" {
		t.Fatalf("the row's details hold %d summaries, want 1 that shows text: %s", len(summaries), all[0])
	}
	if len(withClass(summaries[0], "stage-detail")) != 0 {
		t.Errorf("a stage's details are inside the summary, shown before expanding: %s", summaries[0])
	}
	return withClass(all[0], "stage-detail")
}

// TestUIWorkTypesOneAlignedRowPerType pins AC-2: /ui/work-types shows one
// row per loaded work type, sorted by name, every row in one column layout:
// the name, the stages as the screen's neutral pending circles in graph
// order named under them with each bounded edge as a loop mark with its
// bound, then version, status and the pinned task counts open and total.
// Two declarations with the same stages and edges show the same pipeline.
func TestUIWorkTypesOneAlignedRowPerType(t *testing.T) {
	f := workTypesFixture(t, 1, nil)
	f.seedTask(t, 10, "research", "queued")
	f.seedTask(t, 11, "research", "cancelled")
	f.closeTask(t, 11, "cancelled", "cancelled", nil)
	f.seedTask(t, 12, "dev.repo", "running")
	body := page(t, f.screen(at(minute)), workTypesPage, http.StatusOK)
	rows := workTypeRows(t, body)

	var names []string
	for _, r := range rows {
		names = append(names, startOf(t, r["name"]).attrs["data-v"])
	}
	want(t, encoded(t, names), encoded(t, []string{"agent.run", "copy-01", "dev.repo", "dev.repo-lite", "research"}))

	for _, c := range []struct {
		name        string
		stages      []string
		loops       []string
		open, total int
	}{
		{"dev.repo", []string{"write_tests", "implement", "check", "review", "deliver", "integrate"},
			[]string{"↺ implement→write_tests ×1", "↺ check→implement ×2", "↺ review→implement ×2",
				"↺ integrate→implement ×1", "↺ integrate→implement ×1"}, 1, 1},
		{"dev.repo-lite", []string{"implement", "check", "deliver"}, []string{"↺ check→implement ×2"}, 0, 0},
		{"research", []string{"execute", "deliver"}, []string{}, 1, 2},
		{"agent.run", []string{"execute"}, []string{}, 0, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			row := rowNamed(t, rows, c.name)
			if words := strings.Fields(visible(row["name"])); len(words) == 0 || words[0] != c.name {
				t.Errorf("the name cell reads %q, want it to lead with %s", visible(row["name"]), c.name)
			}
			pipeline := row["pipeline"]
			pending := make([]string, len(c.stages))
			for i := range pending {
				pending[i] = "pending"
			}
			want(t, encoded(t, nodeStates(pipeline)), encoded(t, pending))
			want(t, encoded(t, texts(withClass(pipeline, "lbl"))), encoded(t, c.stages))
			want(t, encoded(t, texts(withClass(pipeline, "loop"))), encoded(t, c.loops))

			version := f.types[contract.Key(c.name)].Ref.Version
			sameDecimal(t, startOf(t, row["version"]).attrs["data-v"], strconv.Itoa(version))
			shows(t, visible(row["version"]), strconv.Itoa(version))
			want(t, visible(row["status"]), "active")
			sameDecimal(t, startOf(t, row["open"]).attrs["data-v"], strconv.Itoa(c.open))
			want(t, visible(row["open"]), strconv.Itoa(c.open))
			sameDecimal(t, startOf(t, row["total"]).attrs["data-v"], strconv.Itoa(c.total))
			want(t, visible(row["total"]), strconv.Itoa(c.total))
		})
	}
	// copy-01 is the shipped dev.repo-lite under another name: the same
	// pipeline, so near-identical work types read alike row over row.
	want(t, visible(rowNamed(t, rows, "copy-01")["pipeline"]), visible(rowNamed(t, rows, "dev.repo-lite")["pipeline"]))
}

// TestUIWorkTypesShowsAPreviewAsSuch pins AC-2's status column: a preview
// declaration's row says preview.
func TestUIWorkTypesShowsAPreviewAsSuch(t *testing.T) {
	f := workTypesFixture(t, 0, func(files map[string][]byte) {
		var lite object
		must(t, json.Unmarshal(files["dev.repo-lite.json"], &lite))
		lite["status"], lite["gaps"] = "preview", []any{"later"}
		files["dev.repo-lite.json"] = []byte(encoded(t, lite))
	})
	rows := workTypeRows(t, page(t, f.screen(at(minute)), workTypesPage, http.StatusOK))
	want(t, visible(rowNamed(t, rows, "dev.repo-lite")["status"]), "preview")
	want(t, visible(rowNamed(t, rows, "research")["status"]), "active")
}

// TestUIWorkTypesExpandPerStageDetails pins AC-2's details: each row holds
// one <details>, expandable without script, whose summary shows text and
// whose body has one stage-detail per stage in graph order, leading with the
// stage id and showing its kind, role, permissions, routed model and the
// gate kinds it can open; a stage without a role or model shows "—".
func TestUIWorkTypesExpandPerStageDetails(t *testing.T) {
	f := workTypesFixture(t, 0, nil)
	rows := workTypeRows(t, page(t, f.screen(at(minute)), workTypesPage, http.StatusOK))
	for _, c := range []struct {
		name   string
		stages [][]string
		bare   []bool
	}{
		{"dev.repo", [][]string{
			{"write_tests", "execute", "test-author", "rw", "tests-model", "decision"},
			{"implement", "execute", "dev", "rw", "implement-model", "decision"},
			{"check", "check", "failure"},
			{"review", "execute", "reviewer", "ro", "review-model", "decision", "failure"},
			{"deliver", "deliver", "failure"},
			{"integrate", "integrate", "failure"},
		}, []bool{false, false, true, false, true, true}},
		{"dev.repo-lite", [][]string{
			{"implement", "execute", "dev", "rw", "decision"},
			{"check", "check", "failure"},
			{"deliver", "deliver", "failure"},
		}, []bool{true, true, true}},
		{"research", [][]string{
			{"execute", "execute", "research", "ro", "primary-model", "decision"},
			{"deliver", "deliver", "failure"},
		}, []bool{false, true}},
	} {
		t.Run(c.name, func(t *testing.T) {
			details := stageDetails(t, rowNamed(t, rows, c.name))
			if len(details) != len(c.stages) {
				t.Fatalf("%d stage details, want %d: %q", len(details), len(c.stages), texts(details))
			}
			for i, expected := range c.stages {
				text := visible(details[i])
				if words := strings.Fields(text); len(words) == 0 || words[0] != expected[0] {
					t.Errorf("stage detail %d reads %q, want it to lead with %s", i, text, expected[0])
				}
				shows(t, text, expected...)
				if c.bare[i] {
					shows(t, text, "—")
				}
			}
			if c.name == "dev.repo-lite" {
				// Two equally specific rows match: no model is shown.
				hides(t, visible(details[0]), "implement-model", "lite-model", "primary-model")
			}
			if c.name == "dev.repo" {
				hides(t, visible(details[0]), "table-tests-model")
				hides(t, visible(details[1]), "small-model")
				hides(t, visible(details[2]), "decision")
			}
		})
	}
}

// TestUIWorkTypesIsLinkedFromTheScreenAndTheTaskPage pins AC-2's links: the
// main screen links to /ui/work-types, and a task page's work type is a
// link to it showing the work type's name.
func TestUIWorkTypesIsLinkedFromTheScreenAndTheTaskPage(t *testing.T) {
	f := workTypesFixture(t, 0, nil)
	task := f.seedTask(t, 10, "dev.repo-lite", "queued")
	h := f.screen(at(minute))
	resolvesTo := func(from, link string) string {
		base, err := url.Parse(from)
		must(t, err)
		ref, err := url.Parse(link)
		must(t, err)
		return base.ResolveReference(ref).Path
	}

	linked := false
	for _, link := range links(page(t, h, "/ui/", http.StatusOK)) {
		linked = linked || resolvesTo("/ui/", link) == workTypesPage
	}
	if !linked {
		t.Error("the screen has no link to /ui/work-types")
	}

	path := "/ui/tasks/" + string(task)
	header := byID(t, page(t, h, path, http.StatusOK), "task")
	var toTypes []string
	for _, a := range named(header, "a") {
		if resolvesTo(path, startOf(t, a).attrs["href"]) == workTypesPage {
			toTypes = append(toTypes, visible(a))
		}
	}
	if len(toTypes) != 1 || !strings.Contains(toTypes[0], "dev.repo-lite") {
		t.Errorf("the task header's links to /ui/work-types read %q, want one naming dev.repo-lite", toTypes)
	}
}

// TestUIWorkTypesReadsOnceAndFitsAPhone pins AC-2's limits: the page makes
// exactly the one work-type read, whatever the number of types; it declares
// a device-width viewport and its table scrolls inside a .scroll box, so a
// 375 px screen scrolls the table, not the page.
func TestUIWorkTypesReadsOnceAndFitsAPhone(t *testing.T) {
	for _, copies := range []int{0, 12} {
		f := workTypesFixture(t, copies, nil)
		log := &readLog{next: f.reads(at(minute))}
		body := page(t, ui.New(log), workTypesPage, http.StatusOK)
		want(t, encoded(t, log.take()), encoded(t, []string{"/v1/work-types"}))
		want(t, len(workTypeRows(t, body)), 4+copies)

		viewport := false
		for _, k := range tokens(body) {
			if !k.closing && k.name == "meta" && k.attrs["name"] == "viewport" &&
				strings.Contains(k.attrs["content"], "width=device-width") {
				viewport = true
			}
		}
		if !viewport {
			t.Error("the work-types page declares no device-width viewport")
		}
		inScroll := false
		for _, box := range withClass(body, "scroll") {
			inScroll = inScroll || strings.Contains(box, `id="work-types-table"`)
		}
		if !inScroll {
			t.Error("the work-types table is in no .scroll box")
		}
	}
}

// TestUIWorkTypesReadErrors pins AC-2 under a failing read: a refused or
// undecodable work-type read shows its error, never an empty table; a caller
// without the read permission gets the read's own refusal and no work type.
// INV-3
func TestUIWorkTypesReadErrors(t *testing.T) {
	f := workTypesFixture(t, 0, nil)
	for _, c := range []struct {
		name   string
		answer func(http.ResponseWriter, *http.Request, *httptest.ResponseRecorder)
		shown  []string
	}{
		{"refused", refused, []string{"internal", "500"}},
		{"undecodable", undecodable, []string{unknownFormat}},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := ui.New(injected{next: f.reads(at(minute)), target: readOf("/v1/work-types", false), answer: c.answer})
			body := page(t, h, workTypesPage, http.StatusOK)
			if len(withClass(body, "error")) == 0 {
				t.Errorf("the page shows no error:\n%s", body)
			}
			shows(t, body, c.shown...)
			hides(t, body, "<table", "<tr", "dev.repo")
		})
	}

	submitter := f.cfg.Clients[0]
	submitter.Name, submitter.TokenSHA256 = "submitter", digest("submit-only")
	submitter.May = []contract.ConfigClientsElemMayElem{contract.ConfigClientsElemMayElemSubmit}
	f.cfg.Clients = append(f.cfg.Clients, submitter)
	h := f.screen(at(minute))
	for _, c := range []struct {
		authorization string
		status        int
	}{
		{"", http.StatusUnauthorized},
		{"Bearer not-a-client", http.StatusUnauthorized},
		{"Bearer submit-only", http.StatusForbidden},
	} {
		hides(t, htmlAnswer(t, getAs(t, h, workTypesPage, c.authorization), workTypesPage, c.status), "dev.repo", "research")
	}
	// A write method is the UI's own 405, as on every other page.
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, workTypesPage, nil)
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	htmlAnswer(t, w, "POST "+workTypesPage, http.StatusMethodNotAllowed)
}
