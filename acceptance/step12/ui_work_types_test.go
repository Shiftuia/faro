package step12_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/ui"
)

// Task 25598: the Pipelines page, desktop only, is one .pipeline block per
// listed work type in #work-types, active ones first, then previews, each
// group by name. A block holds a .pipeline-head line (name, vN, "N open",
// "N total", "preview" for a preview), one .pipeline-summary line, a closed
// <details> with the full summary, the gate kinds and the terminal outcomes,
// a .strip of .stage boxes in graph order and, when the type has bounded
// edges, one .loops line of .loop items "from → to ≤max" under the strip. A
// .stage box leads with its stage id in <b> or <strong>; an agent stage shows
// its role, its permissions and one .route per route the work-type read
// lists, in its order, each with its model and an .account naming the
// account, every route after the first marked .fallback, a route whose
// account is switched off, signed out or at its limit marked .unavailable
// with the reason in its title; an agent-less stage shows what runs (check:
// "repo check", integrate: "merge", deliver: its target) and "N cpu" from its
// capacity row. No "—" anywhere.

const workTypesPage = "/ui/work-types"

// pipelines are the page's pipeline blocks in page order.
func pipelines(t *testing.T, body string) []string {
	t.Helper()
	return withClass(byID(t, body, "work-types"), "pipeline")
}

// pipelineName is the name a block's head leads with.
func pipelineName(t *testing.T, block string) string {
	t.Helper()
	heads := withClass(block, "pipeline-head")
	if len(heads) != 1 {
		t.Fatalf("a pipeline holds %d .pipeline-head, want 1: %s", len(heads), block)
	}
	words := strings.Fields(visible(heads[0]))
	if len(words) == 0 {
		t.Fatalf("a pipeline head shows no text: %s", heads[0])
	}
	return words[0]
}

// pipelineNamed is the one block of body whose head leads with name.
func pipelineNamed(t *testing.T, body, name string) string {
	t.Helper()
	var found []string
	for _, b := range pipelines(t, body) {
		if pipelineName(t, b) == name {
			found = append(found, b)
		}
	}
	if len(found) != 1 {
		t.Fatalf("%d pipelines named %s, want 1", len(found), name)
	}
	return found[0]
}

// one is the one element of markup with class, failing on none or several.
func one(t *testing.T, markup, class string) string {
	t.Helper()
	els := withClass(markup, class)
	if len(els) != 1 {
		t.Fatalf("%d .%s elements, want 1, in\n%s", len(els), class, markup)
	}
	return els[0]
}

// outsideDetails is block with its one <details> cut out.
func outsideDetails(t *testing.T, block string) (rest, details string) {
	t.Helper()
	all := named(block, "details")
	if len(all) != 1 {
		t.Fatalf("a pipeline holds %d <details>, want 1: %s", len(all), block)
	}
	return strings.Replace(block, all[0], "", 1), all[0]
}

// stageBoxes are a block's stage boxes: the .stage elements of its one .strip.
func stageBoxes(t *testing.T, block string) []string {
	t.Helper()
	return withClass(one(t, block, "strip"), "stage")
}

// stageNames are the stage ids the boxes lead with, each in <b> or <strong>.
func stageNames(t *testing.T, boxes []string) []string {
	t.Helper()
	var out []string
	for _, box := range boxes {
		words := rowWords(box)
		if len(words) == 0 {
			t.Fatalf("a stage box shows no text: %s", box)
		}
		bold := append(named(box, "b"), named(box, "strong")...)
		if !slices.ContainsFunc(bold, func(b string) bool { return visible(b) == words[0] }) {
			t.Errorf("stage %s is not in bold (<b> or <strong>): %s", words[0], box)
		}
		out = append(out, words[0])
	}
	return out
}

// TestUIWorkTypesShowsOnePipelinePerLoadedTypeActiveFirst pins AC-1's
// blocks: one per listed work type, active ones by name, then previews by
// name; a revision only older tasks pin is not shown and its tasks count for
// no block; each head reads the name, vN, the open and the total pinned
// counts, and a preview's says preview.
func TestUIWorkTypesShowsOnePipelinePerLoadedTypeActiveFirst(t *testing.T) {
	f := workTypesFixture(t, 1, func(files map[string][]byte) {
		var lite object
		must(t, json.Unmarshal(files["dev.repo-lite.json"], &lite))
		lite["status"], lite["gaps"] = "preview", []any{"later"}
		files["dev.repo-lite.json"] = []byte(encoded(t, lite))
	})
	f.seedTask(t, 10, "research", "queued")
	f.seedTask(t, 11, "research", "cancelled")
	f.closeTask(t, 11, "cancelled", "cancelled", nil)
	f.seedTask(t, 12, "dev.repo", "running")
	older := f.revision(t, "research", 1)
	f.seedTask(t, 13, older, "queued")
	body := page(t, f.screen(at(minute)), workTypesPage, http.StatusOK)

	var names []string
	for _, b := range pipelines(t, body) {
		names = append(names, pipelineName(t, b))
	}
	var active, previews []string
	for _, name := range f.loadedNames() {
		if f.types[contract.Key(name)].Decl.Status == contract.WorkTypeStatusPreview {
			previews = append(previews, name)
		} else {
			active = append(active, name)
		}
	}
	want(t, encoded(t, names), encoded(t, append(active, previews...)))

	for _, c := range []struct {
		name        string
		open, total int
		preview     bool
	}{
		{"agent.run", 0, 0, false},
		{"dev.repo", 1, 1, false},
		{"research", 1, 2, false},
		{"dev.repo-lite", 0, 0, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			head := visible(one(t, pipelineNamed(t, body, c.name), "pipeline-head"))
			version := f.types[contract.Key(c.name)].Ref.Version
			shows(t, head, "v"+strconv.Itoa(version), strconv.Itoa(c.open)+" open", strconv.Itoa(c.total)+" total")
			if says := strings.Contains(head, "preview"); says != c.preview {
				t.Errorf("head %q says preview: %v, want %v", head, says, c.preview)
			}
		})
	}
}

// TestUIWorkTypesSummaryIsOneLineAndTheRestIsBehindClosedDetails pins AC-1's
// text: each block shows one .pipeline-summary outside its details, the
// start of the declaration's summary kept on one line ending in an
// ellipsis; its one <details> is closed, its <summary> shows text, and it
// holds the whole summary, every gate kind a stage's edges can open and
// every terminal outcome, none of which shows outside it but in the summary
// line's own words.
func TestUIWorkTypesSummaryIsOneLineAndTheRestIsBehindClosedDetails(t *testing.T) {
	f := workTypesFixture(t, 0, nil)
	h := f.screen(at(minute))
	rules := cssRules(get(t, h, "/ui/static/faro.css", token).Body.String())
	body := page(t, h, workTypesPage, http.StatusOK)
	for _, c := range []struct {
		name  string
		gates []string
	}{
		// Its one stage's edges end the task and open no gate.
		{"agent.run", nil},
		{"dev.repo", []string{"decision", "failure"}},
		{"dev.repo-lite", []string{"decision", "failure"}},
		{"research", []string{"decision", "failure"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			decl := f.types[contract.Key(c.name)].Decl
			summary := strings.Join(strings.Fields(decl.Summary), " ")
			var outcomes []string
			for _, o := range decl.TerminalOutcomes {
				outcomes = append(outcomes, string(o))
			}
			rest, details := outsideDetails(t, pipelineNamed(t, body, c.name))

			line := one(t, rest, "pipeline-summary")
			if text := visible(line); text == "" || !strings.HasPrefix(summary, text) {
				t.Errorf("the summary line reads %q, want the start of %q", text, summary)
			}
			if !truncates(rules, element{tag: startOf(t, line), enclosing: []string{"live", "work-types"}}) {
				t.Errorf("the summary line is not one line ending in an ellipsis (white-space nowrap, overflow hidden, text-overflow ellipsis): %s", line)
			}

			if _, open := startOf(t, details).attrs["open"]; open {
				t.Errorf("the details start open: %s", startOf(t, details).attrs)
			}
			summaries := named(details, "summary")
			if len(summaries) != 1 || visible(summaries[0]) == "" {
				t.Fatalf("the details hold %d <summary>, want 1 that shows text: %s", len(summaries), details)
			}
			inside := visible(strings.Replace(details, summaries[0], "", 1))
			shows(t, inside, summary)
			shows(t, inside, c.gates...)
			shows(t, inside, outcomes...)
			// The summary's own words aside, nothing outside the details names them.
			strip := visible(strings.Replace(rest, line, "", 1))
			hides(t, strip, c.gates...)
			hides(t, strip, outcomes...)
		})
	}
}

// boxCase is what one stage box must show: its role and permission, its
// routes as "model account" in order, or for an agent-less stage what runs
// and its capacity.
type boxCase struct {
	role, permission string
	routes           []string
	runs, cpu        string
}

// TestUIWorkTypesStripShowsEveryStageWithWhatRunsIt pins AC-1..AC-3's boxes:
// one .stage per stage in graph order, its id in bold; an agent stage shows
// its role, its permission and its routes as the work-type read lists them
// (not the declaration's model), each with its model and its .account, the
// first plain and every later one a .fallback; a stage routing does not
// resolve shows no route; an agent-less stage shows what runs and its cpu
// tokens and no route; no "—" anywhere on the page.
func TestUIWorkTypesStripShowsEveryStageWithWhatRunsIt(t *testing.T) {
	f := workTypesFixture(t, 0, nil)
	body := page(t, f.screen(at(minute)), workTypesPage, http.StatusOK)
	hides(t, visible(body), "—")
	primary := func(model string) []string { return []string{model + " primary-account"} }
	for _, c := range []struct {
		name   string
		stages []string
		boxes  []boxCase
	}{
		{"dev.repo", []string{"write_tests", "implement", "check", "review", "deliver", "integrate", "merged_check"}, []boxCase{
			{role: "test-author", permission: "rw", routes: primary("tests-model")},
			{role: "dev", permission: "rw", routes: primary("implement-model")},
			{runs: "repo check", cpu: "6 cpu"},
			{role: "reviewer", permission: "ro", routes: []string{"review-model agy-1", "fallback-model codex-a",
				"fallback-model codex-b", "last-model primary-account"}},
			{runs: "local-branch", cpu: "1 cpu"},
			// Integrate runs no check (task 48775): it holds the light row; the merged check is a check stage.
			{runs: "merge", cpu: "1 cpu"},
			{runs: "repo check", cpu: "6 cpu"},
		}},
		{"dev.repo-lite", []string{"implement", "check", "deliver"}, []boxCase{
			{role: "dev", permission: "rw"},
			{runs: "repo check", cpu: "6 cpu"},
			{runs: "local-branch", cpu: "1 cpu"},
		}},
		{"research", []string{"execute", "deliver"}, []boxCase{
			{role: "research", permission: "ro", routes: primary("primary-model")},
			{runs: "vault", cpu: "1 cpu"},
		}},
		{"agent.run", []string{"execute"}, []boxCase{
			{role: "agent-run", permission: "rw, web", routes: primary("primary-model")},
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			boxes := stageBoxes(t, pipelineNamed(t, body, c.name))
			want(t, encoded(t, stageNames(t, boxes)), encoded(t, c.stages))
			for i, box := range boxes {
				expected := c.boxes[i]
				routes := withClass(box, "route")
				if expected.runs != "" {
					shows(t, visible(box), expected.runs, expected.cpu)
					if len(routes) != 0 {
						t.Errorf("agent-less stage %s shows routes: %q", c.stages[i], visible(box))
					}
					continue
				}
				words := rowWords(box)
				// A stage with several permissions shows each one as its own word.
				for _, w := range append([]string{expected.role}, strings.FieldsFunc(expected.permission, notKeyRune)...) {
					if !slices.Contains(words, w) {
						t.Errorf("stage %s does not show %s: %q", c.stages[i], w, visible(box))
					}
				}
				hides(t, visible(box), "table-tests-model", "small-model", "lite-model")
				if len(routes) != len(expected.routes) {
					t.Fatalf("stage %s shows %d routes, want %d: %q", c.stages[i], len(routes), len(expected.routes), visible(box))
				}
				for j, route := range routes {
					model, account, _ := strings.Cut(expected.routes[j], " ")
					shows(t, visible(route), model)
					want(t, visible(one(t, route, "account")), account)
					if fallback := startOf(t, route).hasClass("fallback"); fallback != (j > 0) {
						t.Errorf("stage %s route %d marked fallback: %v, want %v", c.stages[i], j, fallback, j > 0)
					}
				}
			}
		})
	}
}

// TestUIWorkTypesGreysAnAccountTheRouterCannotUse pins AC-2's account
// state: a route whose account is switched off, signed out or at its limit
// is .unavailable, its title giving the reason as the screen's account row
// words it, and the stylesheet draws it apart from a usable route; a usable
// route is not. The work-type read itself still lists every route.
func TestUIWorkTypesGreysAnAccountTheRouterCannotUse(t *testing.T) {
	f := workTypesFixture(t, 0, nil)
	now := 3 * time.Hour
	observe(t, f, "codex-a", 200, plus(now-10*time.Minute), []object{
		{"window": "five_hour", "status": "rejected", "used_pct": 100, "resets_at": plus(now + 30*time.Minute)},
	})
	post(t, f.writes(f.engine(at(epoch))), "/v1/switches", switchBody("off-agy-1", "account_off", 1, "agy-1", "shared"), http.StatusOK)
	must(t, f.engine(at(epoch)).RaiseAlert(t.Context(), contract.AlertKindAccountSignedOut, "codex-b"))
	h := f.screen(at(plus(now)))

	items, _ := workTypeItems(t, read(t, f.reads(at(plus(now))), "/v1/work-types", schemaWorkTypes))
	var accounts []string
	for _, r := range list(t, find(t, items["dev.repo"]["stages"], "id", "review")["routes"]) {
		accounts = append(accounts, r.(object)["account_id"].(string))
	}
	want(t, encoded(t, accounts), encoded(t, []string{"agy-1", "codex-a", "codex-b", "primary-account"}))

	body := page(t, h, workTypesPage, http.StatusOK)
	rules := cssRules(get(t, h, "/ui/static/faro.css", token).Body.String())
	boxes := stageBoxes(t, pipelineNamed(t, body, "dev.repo"))
	routes := withClass(boxes[slices.Index(stageNames(t, boxes), "review")], "route")
	if len(routes) != 4 {
		t.Fatalf("review shows %d routes, want 4: %q", len(routes), texts(routes))
	}
	look := func(route string) string {
		e := element{tag: startOf(t, route), enclosing: []string{"live", "work-types"}}
		return encoded(t, [][]string{applied(rules, e, "color"), applied(rules, e, "opacity")})
	}
	usable := look(routes[3])
	for i, reason := range []string{"off", "limit reached", "signed out", ""} {
		tag := startOf(t, routes[i])
		account := visible(one(t, routes[i], "account"))
		if tag.hasClass("unavailable") != (reason != "") {
			t.Errorf("route on %s marked unavailable: %v, want %v", account, tag.hasClass("unavailable"), reason != "")
		}
		if reason == "" {
			continue
		}
		if !strings.Contains(tag.attrs["title"], reason) {
			t.Errorf("route on %s has title %q, want the reason %q", account, tag.attrs["title"], reason)
		}
		if look(routes[i]) == usable {
			t.Errorf("route on %s is drawn like a usable route (color, opacity %s)", account, usable)
		}
	}
	for _, name := range []string{"write_tests", "implement"} {
		for _, route := range withClass(boxes[slices.Index(stageNames(t, boxes), name)], "route") {
			if startOf(t, route).hasClass("unavailable") {
				t.Errorf("%s's route on primary-account is marked unavailable: %s", name, route)
			}
		}
	}
}

// texts are the visible texts of els.
func texts(els []string) []string {
	out := []string{}
	for _, el := range els {
		out = append(out, visible(el))
	}
	return out
}

// TestUIWorkTypesLoopsAreOneLineUnderTheStrip pins AC-4's loops: a type with
// bounded edges shows one .loops line after its strip, holding no block
// element, with one .loop per bounded edge to a stage in declaration order
// reading "from → to ≤max"; a type with none shows no .loops.
func TestUIWorkTypesLoopsAreOneLineUnderTheStrip(t *testing.T) {
	f := workTypesFixture(t, 1, nil)
	body := page(t, f.screen(at(minute)), workTypesPage, http.StatusOK)
	for _, c := range []struct {
		name  string
		loops []string
	}{
		{"dev.repo", []string{"implement → write_tests ≤1", "check → implement ≤2", "review → implement ≤2",
			"integrate → implement ≤1", "integrate → merged_check ≤3", "merged_check → implement ≤1"}},
		{"dev.repo-lite", []string{"check → implement ≤2"}},
		{"copy-01", []string{"check → implement ≤2"}},
		{"research", nil},
		{"agent.run", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			block := pipelineNamed(t, body, c.name)
			if c.loops == nil {
				if n := len(withClass(block, "loops")) + len(withClass(block, "loop")); n != 0 {
					t.Errorf("a type without bounded edges shows %d loop elements: %s", n, block)
				}
				return
			}
			line := one(t, block, "loops")
			if strings.Index(block, line) < strings.Index(block, one(t, block, "strip")) {
				t.Errorf("the loops line comes before the strip: %s", block)
			}
			for _, k := range tokens(line)[1:] {
				if !k.closing && slices.Contains(blockTags, k.name) {
					t.Errorf("the loops line holds a <%s>, so it is not one line: %s", k.name, line)
				}
			}
			want(t, encoded(t, texts(withClass(line, "loop"))), encoded(t, c.loops))
		})
	}
}

// TestUIWorkTypesIsADesktopStripWithoutNewScript pins AC-4's layout: each
// strip lays its boxes out in one row (a flex container that does not wrap,
// or a grid flowing by column), and the page loads no script but the
// existing static/faro.js, with nothing inline.
func TestUIWorkTypesIsADesktopStripWithoutNewScript(t *testing.T) {
	f := workTypesFixture(t, 0, nil)
	h := f.screen(at(minute))
	rules := cssRules(get(t, h, "/ui/static/faro.css", token).Body.String())
	body := page(t, h, workTypesPage, http.StatusOK)
	last := func(v []string) string {
		if len(v) == 0 {
			return ""
		}
		return v[len(v)-1]
	}
	strip := element{tag: startOf(t, one(t, pipelineNamed(t, body, "dev.repo"), "strip")), enclosing: []string{"live", "work-types"}}
	display, wrap, flow := last(applied(rules, strip, "display")), last(applied(rules, strip, "flex-wrap")), last(applied(rules, strip, "grid-auto-flow"))
	row := (display == "flex" || display == "inline-flex") && !strings.HasPrefix(wrap, "wrap") ||
		(display == "grid" || display == "inline-grid") && strings.HasPrefix(flow, "column")
	if !row {
		t.Errorf("the strip is not one row: display %q, flex-wrap %q, grid-auto-flow %q", display, wrap, flow)
	}
	for _, s := range named(body, "script") {
		if src := startOf(t, s).attrs["src"]; src != "static/faro.js" || visible(s) != "" {
			t.Errorf("the page loads a script other than static/faro.js: %s", s)
		}
	}
}

// TestUIWorkTypesReadsAreConstant pins the page's reads: the work-type read
// plus the queue and quota reads that own the accounts' state, the same
// three over every loaded type and over 12 more, whatever the number of stages and routes.
func TestUIWorkTypesReadsAreConstant(t *testing.T) {
	for _, copies := range []int{0, 12} {
		f := workTypesFixture(t, copies, nil)
		log := &readLog{next: f.reads(at(minute))}
		body := page(t, ui.New(log), workTypesPage, http.StatusOK)
		reads := log.take()
		slices.Sort(reads)
		want(t, encoded(t, reads), encoded(t, []string{"/v1/queue", "/v1/quota", "/v1/work-types"}))
		want(t, len(pipelines(t, body)), len(f.loadedNames()))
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

// TestUIWorkTypesReadErrors pins AC-2 under a failing read: a refused or
// undecodable work-type read shows its error, never an empty page; a caller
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
			hides(t, body, "<table", "<tr", "dev.repo", `class="pipeline`)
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
