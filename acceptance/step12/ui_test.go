package step12_test

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/api"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/ui"
)

// screen is the UI over the read API, composed the way faro serve mounts it.
func (f *fixture) screen(now func() time.Time, mod ...func(*api.ReadDeps)) http.Handler {
	return ui.New(f.reads(now, mod...))
}

// page fetches path with the operator's bearer and returns the HTML body.
func page(t *testing.T, h http.Handler, path string, status int) string {
	t.Helper()
	return htmlAnswer(t, get(t, h, path, token), path, status)
}

// htmlAnswer expects status and an inert HTML answer carrying the UI's
// headers.
func htmlAnswer(t *testing.T, w *httptest.ResponseRecorder, path string, status int) string {
	t.Helper()
	if w.Code != status {
		t.Fatalf("GET %s: got %d, want %d\n%s", path, w.Code, status, w.Body)
	}
	if got := w.Header().Get("Content-Type"); !strings.HasPrefix(got, "text/html") {
		t.Fatalf("GET %s: content type %q, want text/html", path, got)
	}
	secured(t, path, w)
	inert(t, path, w.Body.String())
	return w.Body.String()
}

// uiPolicy is the Content-Security-Policy of every UI answer, as a set of
// directives.
var uiPolicy = []string{
	"default-src 'none'", "style-src 'self'", "img-src 'self'", "script-src 'self'", "connect-src 'self'",
	"frame-ancestors 'self'", "form-action 'none'", "base-uri 'none'",
}

// secured checks the headers every UI answer carries: exactly the policy,
// no sniffing and no caching.
func secured(t *testing.T, path string, w *httptest.ResponseRecorder) {
	t.Helper()
	var got []string
	for _, d := range strings.Split(w.Header().Get("Content-Security-Policy"), ";") {
		if d = strings.Join(strings.Fields(d), " "); d != "" {
			got = append(got, d)
		}
	}
	slices.Sort(got)
	expected := slices.Clone(uiPolicy)
	slices.Sort(expected)
	if !slices.Equal(got, expected) {
		t.Errorf("GET %s: Content-Security-Policy directives %q, want %q", path, got, expected)
	}
	if got := w.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("GET %s: X-Content-Type-Options %q, want nosniff", path, got)
	}
	if got := w.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("GET %s: Cache-Control %q, want no-store", path, got)
	}
}

// inert checks what no UI markup holds: anything that posts or takes input,
// inline script or style, a handler attribute, a script other than
// faro.js, an API URL.
func inert(t *testing.T, path, body string) {
	t.Helper()
	for _, k := range tokens(body) {
		if k.closing {
			continue
		}
		switch k.name {
		case "form", "button", "input", "select", "textarea", "iframe", "object", "embed", "style":
			t.Errorf("GET %s: markup holds <%s>", path, k.name)
		case "script":
			if !strings.HasSuffix(k.attrs["src"], "static/faro.js") {
				t.Errorf("GET %s: a script loads %q, not static/faro.js", path, k.attrs["src"])
			}
			if rest := body[k.end:]; !strings.HasPrefix(rest, "</script>") {
				t.Errorf("GET %s: a script element holds inline code", path)
			}
		}
		for name := range k.attrs {
			if strings.HasPrefix(name, "on") || name == "style" {
				t.Errorf("GET %s: <%s> carries the attribute %s", path, k.name, name)
			}
		}
	}
	lower := strings.ToLower(body)
	for _, banned := range []string{"/v1/", "javascript:", `method="post"`} {
		if strings.Contains(lower, banned) {
			t.Errorf("GET %s: markup contains %q", path, banned)
		}
	}
}

// taskLink is the relative link of task n's page from the screen.
func taskLink(n int) string { return `href="tasks/` + id(n) + `"` }

// closedTask seeds task n ended in state with outcome, its one run ended in
// runState (failing with failure when given).
func (f *fixture) closedTask(t *testing.T, n int, stage, runState, failure, state, outcome string) {
	t.Helper()
	f.finished(t, n, stage, runState, failure, 5, epoch)
	write(t, f.db, `UPDATE tasks SET state=?, outcome_code=?, outcome_json=?, closed_at=?, updated_at=? WHERE id=?`,
		state, outcome, encoded(t, object{"code": outcome, "delivery_ref": nil, "gate_id": nil}), minute, minute, id(n))
}

// decisionGate seeds blocked task n whose succeeded run n*10 opened the
// shipped decision gate, id n+300, without a deadline.
func (f *fixture) decisionGate(t *testing.T, n int) contract.GateRecord {
	t.Helper()
	f.finished(t, n, "execute", "succeeded", "", 5, epoch)
	write(t, f.db, "UPDATE tasks SET state='blocked' WHERE id=?", id(n))
	g := example[contract.GateRecord](t, "gate.decision")
	g.ID, g.TaskID = contract.UUID(id(n+300)), contract.UUID(id(n))
	run := contract.UUID(id(n * 10))
	g.StageRunID, g.Context.StageRunID = &run, &run
	actors := []string{f.cfg.Clients[0].Actor.ID}
	payload := object{"gate_id": g.ID, "kind": g.Kind, "options": g.Options, "context": g.Context, "allowed_actors": actors,
		"deadline": nil, "default_option": g.DefaultOption, "question": g.Question}
	write(t, f.db, `INSERT INTO events(id,ts,kind,task_id,stage_run_id,actor_kind,actor_id,causation_kind,causation_id,payload_json)
 VALUES(?,?,'gate.opened',?,?,'system','engine','event',?,?)`, id(n+400), epoch, id(n), run, id(n+1000), encoded(t, payload))
	write(t, f.db, `INSERT INTO gates(id,task_id,stage_run_id,kind,state,question,options_json,default_option,deadline,allowed_actors_json,context_json,opened_event_id,opened_at)
 VALUES(?,?,?,'decision','open',?,?,?,NULL,?,?,?,?)`, g.ID, id(n), run, g.Question, encoded(t, g.Options), g.DefaultOption,
		encoded(t, actors), encoded(t, g.Context), id(n+400), epoch)
	return g
}

// gatesFixture holds a failure gate (task 20), a decision gate (task 30), a
// task cancelled after a failed run (40) and a delivered one (60).
func gatesFixture(t *testing.T) *fixture {
	f := setup(t)
	f.failureGate(t, 20)
	f.decisionGate(t, 30)
	f.closedTask(t, 40, "execute", "failed", "auth", "cancelled", "cancelled")
	f.closedTask(t, 60, "deliver", "succeeded", "", "done", "delivered")
	return f
}

// refusesWithoutRead expects every path refused, with no task in the
// answer, for a caller with no bearer, an unknown one and one that may only
// submit.
func refusesWithoutRead(t *testing.T, paths ...string) {
	t.Helper()
	f := setup(t)
	submitter := f.cfg.Clients[0]
	submitter.Name, submitter.TokenSHA256 = "submitter", digest("submit-only")
	submitter.May = []contract.ConfigClientsElemMayElem{contract.ConfigClientsElemMayElemSubmit}
	f.cfg.Clients = append(f.cfg.Clients, submitter)
	f.task(t, f.db, 10, "queued", "", "p2", nil, f.decl.Ref)
	h := f.screen(at(epoch))
	for _, path := range paths {
		shows(t, page(t, h, path, http.StatusOK), id(10))
		for _, c := range []struct {
			authorization string
			status        int
		}{
			{"", http.StatusUnauthorized},
			{"Bearer not-a-client", http.StatusUnauthorized},
			{"Bearer submit-only", http.StatusForbidden},
		} {
			hides(t, htmlAnswer(t, getAs(t, h, path, c.authorization), path, c.status), id(10))
		}
	}
}

// TestUIRefusesCallersWithoutRead pins AC-15: the pages need the read
// permission the /v1 reads need, and a refused caller sees no task.
func TestUIRefusesCallersWithoutRead(t *testing.T) {
	refusesWithoutRead(t, "/ui/", "/ui/tasks/"+id(10))
}

// TestUIFragmentRefusesCallersWithoutRead pins AC-15 for the live
// fragments: the same refusal as their pages.
func TestUIFragmentRefusesCallersWithoutRead(t *testing.T) {
	refusesWithoutRead(t, "/ui/live", "/ui/tasks/"+id(10)+"/live")
}

// links are every href, src and data-src value of markup.
func links(markup string) []string {
	var out []string
	for _, k := range tokens(markup) {
		for _, attr := range []string{"href", "src", "data-src"} {
			if v, ok := k.attrs[attr]; ok && !k.closing {
				out = append(out, v)
			}
		}
	}
	return out
}

// TestUILinksResolveUnderAPrefix pins AC-14: every link, the script and each
// page's fragment are relative, the screen and its fragment render the same
// bytes under a stripped prefix, and everything they reach answers 200.
func TestUILinksResolveUnderAPrefix(t *testing.T) {
	f := gatesFixture(t)
	f.task(t, f.db, 10, "queued", "", "p2", nil, f.decl.Ref)
	h := f.screen(at(minute))
	prefixed := http.StripPrefix("/faro", h)
	want(t, page(t, prefixed, "/faro/ui/", http.StatusOK), page(t, h, "/ui/", http.StatusOK))
	want(t, page(t, prefixed, "/faro/ui/live", http.StatusOK), page(t, h, "/ui/live", http.StatusOK))

	seen := map[string]bool{"/faro/ui/": true}
	queue := []string{"/faro/ui/"}
	for len(queue) > 0 {
		from := queue[0]
		queue = queue[1:]
		w := get(t, prefixed, from, token)
		want(t, w.Code, http.StatusOK)
		secured(t, from, w)
		// Assets hold no links; a fragment is its page's live region, whose
		// links resolve against the page, already followed.
		if strings.HasPrefix(from, "/faro/ui/static/") || strings.HasSuffix(from, "/live") {
			continue
		}
		for _, link := range links(w.Body.String()) {
			if strings.HasPrefix(link, "/") || strings.Contains(link, ":") {
				t.Fatalf("%s links to %q, which is not relative", from, link)
			}
			ref, err := url.Parse(link)
			must(t, err)
			base, err := url.Parse(from)
			must(t, err)
			target := base.ResolveReference(ref).Path
			if !strings.HasPrefix(target, "/faro/ui/") {
				t.Fatalf("%s links to %q, outside the UI", from, target)
			}
			if !seen[target] {
				seen[target] = true
				queue = append(queue, target)
			}
		}
	}
	for _, target := range []string{
		"/faro/ui/static/faro.css", "/faro/ui/static/faro.js", "/faro/ui/live",
		"/faro/ui/tasks/" + id(10), "/faro/ui/tasks/" + id(30), "/faro/ui/tasks/" + id(30) + "/live",
	} {
		if !seen[target] {
			t.Errorf("nothing links to %s; reached %v", target, seen)
		}
	}
}

// TestUITaskPage pins AC-17: a task page shows that task's header, run
// history and open gate inside its live region, links back, and never a
// stream or transcript path; an unknown or malformed id is the 404 page.
func TestUITaskPage(t *testing.T) {
	f := setup(t)
	task, runs := f.costTask(t, 10, []int{40, 20}, costs("0.1"), costs("0.2"))
	write(t, f.db, `UPDATE stage_runs SET transcript_path='/var/lib/faro/t.jsonl',transcript_sha256=?,transcript_bytes=10,
		transcript_offset_start=0,transcript_offset_end=10 WHERE id=?`, digest("t"), runs[0])
	f.failureGate(t, 20)
	h := f.screen(at(epoch))

	body := page(t, h, "/ui/tasks/"+string(task), http.StatusOK)
	shows(t, body, `href="../"`)
	hides(t, body, "t.jsonl", "inv-1.", "runs/")
	live := byID(t, body, "live")
	history := byID(t, live, "history")
	want(t, len(named(byID(t, history, "history-table"), "tr"))-1, len(runs))
	shows(t, visible(history), "execute", "transient", "$0.10", "$0.20")
	shows(t, visible(byID(t, live, "task")), "$0.30")

	failure := example[contract.GateRecord](t, "gate.failure")
	gates := byID(t, byID(t, page(t, h, "/ui/tasks/"+id(20), http.StatusOK), "live"), "gate")
	shows(t, visible(gates), "failure", failure.Question, "faro gate answer "+id(320)+" "+string(failure.DefaultOption))
	if !slices.Contains(titles(gates), gateTime) {
		t.Errorf("the deadline's full timestamp is in no title: %q", titles(gates))
	}
	for _, o := range failure.Options {
		shows(t, visible(gates), string(o.Label), "faro gate answer "+id(320)+" "+string(o.ID))
	}

	for _, unknown := range []string{id(999), "not-a-task"} {
		shows(t, page(t, h, "/ui/tasks/"+unknown, http.StatusNotFound), `href="../"`)
		htmlAnswer(t, get(t, h, "/ui/tasks/"+unknown+"/live", token), unknown+"/live", http.StatusNotFound)
	}
}

// injected answers one read with a refusal or with bytes of its choosing and
// passes every other read through.
type injected struct {
	next   http.Handler
	target func(*http.Request) bool
	answer func(http.ResponseWriter, *http.Request, *httptest.ResponseRecorder)
}

func (f injected) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !f.target(r) {
		f.next.ServeHTTP(w, r)
		return
	}
	served := httptest.NewRecorder()
	f.next.ServeHTTP(served, r)
	f.answer(w, r, served)
}

func readOf(path string, state bool) func(*http.Request) bool {
	return func(r *http.Request) bool { return r.URL.Path == path && r.URL.Query().Has("state") == state }
}

// listOf is the task list read filtered to one of states.
func listOf(states ...string) func(*http.Request) bool {
	return func(r *http.Request) bool {
		return r.URL.Path == "/v1/tasks" && slices.Contains(states, r.URL.Query().Get("state"))
	}
}

func refused(w http.ResponseWriter, r *http.Request, _ *httptest.ResponseRecorder) {
	api.Refuse(w, r, contract.ErrorCodeInternal, "injected failure")
}

func undecodable(w http.ResponseWriter, _ *http.Request, _ *httptest.ResponseRecorder) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"schema":"faro.api.v1.task_list","items":"none"}`))
}

// unknownWait rewrites the real queue answer so a wait has a kind this build
// does not know.
func unknownWait(w http.ResponseWriter, _ *http.Request, served *httptest.ResponseRecorder) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(strings.ReplaceAll(served.Body.String(), `"kind":"paused"`, `"kind":"future_wait"`)))
}

const unknownFormat = "Faro answered in a format this page does not know"

// errorBlock expects block to show its read's error and nothing that would
// read as "none".
func errorBlock(t *testing.T, block string, shown ...string) {
	t.Helper()
	if len(withClass(block, "error")) == 0 {
		t.Errorf("block shows no error:\n%s", block)
	}
	shows(t, block, shown...)
	hides(t, block, "<table", "<article", "<tr", "$0.00", "Nothing running", "Queue is empty.", "No finished tasks yet.")
}

// TestUIBlockErrors pins AC-10: a read that fails or answers what the strict
// decoder refuses shows its typed error in the blocks it feeds, never empty
// rows or a zero cost, while the other blocks keep their rows; Now needs all
// three of its reads; an unknown wait kind is never dropped silently.
// INV-3
func TestUIBlockErrors(t *testing.T) {
	f := queueFixture(t)
	f.closedTask(t, 60, "deliver", "succeeded", "", "done", "delivered")
	rows := map[string]string{"now": taskLink(14), "queue": taskLink(10), "recent": taskLink(60)}
	for _, c := range []struct {
		name            string
		target          func(*http.Request) bool
		answer          func(http.ResponseWriter, *http.Request, *httptest.ResponseRecorder)
		broken, healthy []string
		shown           []string
	}{
		{"queue refused", readOf("/v1/queue", false), refused, []string{"now", "queue"}, []string{"recent"}, []string{"internal", "500"}},
		{"unknown wait kind", readOf("/v1/queue", false), unknownWait, []string{"now", "queue"}, []string{"recent"}, []string{unknownFormat}},
		{"running list undecodable", listOf("running"), undecodable, []string{"now"}, []string{"queue", "recent"}, []string{unknownFormat}},
		{"blocked list refused", listOf("blocked"), refused, []string{"now"}, []string{"queue", "recent"}, []string{"internal", "500"}},
		{"done list undecodable", listOf("done"), undecodable, []string{"recent"}, []string{"now", "queue"}, []string{unknownFormat}},
		{"cancelled list refused", listOf("cancelled"), refused, []string{"recent"}, []string{"now", "queue"}, []string{"internal", "500"}},
		{"health refused", readOf("/v1/health", false), refused, nil, []string{"now", "queue", "recent"}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			body := page(t, ui.New(injected{next: f.reads(at(epoch)), target: c.target, answer: c.answer}), "/ui/", http.StatusOK)
			for _, name := range c.broken {
				errorBlock(t, byID(t, body, name), c.shown...)
			}
			for _, name := range c.healthy {
				block := byID(t, body, name)
				if errs := withClass(block, "error"); len(errs) > 0 {
					t.Errorf("healthy block %s shows %q", name, errs)
				}
				shows(t, block, rows[name])
			}
			if c.name == "health refused" {
				shows(t, visible(byID(t, body, "health")), "health unavailable")
			}
			if slices.Contains(c.broken, "queue") {
				if count := visible(byID(t, body, "count-queued")); strings.ContainsAny(count, "0123456789") {
					t.Errorf("the queued count reads %q while the queue read failed", count)
				}
			}
		})
	}
}

// TestUITaskPageReadErrors pins AC-10 for the task page: a task page whose
// own read fails shows that error in every block, with no table, row or
// zero total, and its live region, page and fragment alike, still names
// that task's fragment, so the next refresh asks for the same task.
// INV-3
func TestUITaskPageReadErrors(t *testing.T) {
	for _, c := range []struct {
		name   string
		answer func(http.ResponseWriter, *http.Request, *httptest.ResponseRecorder)
		shown  []string
	}{
		{"refused", refused, []string{"internal", "500"}},
		{"undecodable", undecodable, []string{unknownFormat}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := setup(t)
			f.failureGate(t, 20)
			h := ui.New(injected{next: f.reads(at(minute)), target: readOf("/v1/tasks/"+id(20), false), answer: c.answer})
			body := page(t, h, "/ui/tasks/"+id(20), http.StatusOK)
			shows(t, body, `href="../"`)
			for _, name := range []string{"task", "history"} {
				block := byID(t, body, name)
				shows(t, block, `class="error"`)
				shows(t, block, c.shown...)
				hides(t, block, "0s", "$0.00")
			}
			hides(t, byID(t, body, "live"), "<table", "<tr", "<pre", "faro gate answer")
			// The script resolves a swapped-in region's data-src against the
			// page, so the fragment's resolves against the page path too.
			path := "/ui/tasks/" + id(20)
			base, err := url.Parse(path)
			must(t, err)
			for _, served := range []string{path, path + "/live"} {
				live := byID(t, page(t, h, served, http.StatusOK), "live")
				ref, err := url.Parse(startOf(t, live).attrs["data-src"])
				must(t, err)
				if got := base.ResolveReference(ref).Path; got != path+"/live" {
					t.Errorf("GET %s after a failed read refreshes from %q, want %s", served, got, path+"/live")
				}
			}
		})
	}
}

// TestUITaskTitlesAreLinkText pins AC-14: every task link on the screen reads
// as the task's title, so the owner tells tasks apart without their ids.
func TestUITaskTitlesAreLinkText(t *testing.T) {
	f := gatesFixture(t)
	f.task(t, f.db, 10, "queued", "", "p2", nil, f.decl.Ref)
	f.waiting(t, f.db, 11, "retry", "p2")
	f.task(t, f.db, 14, "running", "execute", "p2", nil, f.decl.Ref)
	f.seedRun(t, runSeed{n: 140, task: 14, attempt: 1, stage: "execute", state: "running", routed: true, started: epoch})
	title := func(n int) string { return "Task number " + strconv.Itoa(n) }
	for _, n := range []int{10, 11, 14, 20, 30, 40, 60} {
		write(t, f.db, "UPDATE tasks SET title=? WHERE id=?", title(n), id(n))
	}
	body := page(t, f.screen(at(minute)), "/ui/", http.StatusOK)
	for block, tasks := range map[string][]int{"now": {11, 14, 20, 30}, "queue": {10}, "recent": {40, 60}} {
		markup := byID(t, body, block)
		for _, n := range tasks {
			texts := anchorTexts(markup, taskLink(n))
			if len(texts) == 0 {
				t.Errorf("block %s has no link to task %d:\n%s", block, n, markup)
			}
			for _, text := range texts {
				if text != title(n) {
					t.Errorf("block %s links task %d as %q, want its title %q", block, n, text, title(n))
				}
			}
		}
	}
}

// anchorTexts are the visible texts of every anchor in markup carrying attr.
func anchorTexts(markup, attr string) []string {
	var out []string
	for _, a := range named(markup, "a") {
		if strings.Contains(startTag(a), attr) {
			out = append(out, visible(a))
		}
	}
	return out
}

// startTag is the raw start tag of the element whose markup is el.
func startTag(el string) string {
	end := strings.IndexByte(el, '>')
	if end < 0 {
		return el
	}
	return el[:end+1]
}

// resetsIn is the "resets in" part a chip shows for a window that reports
// its reset, gateTime seen from minute.
const resetsIn = "resets in 29m"

// accountChips are the header's limit chips naming account: every chip
// whose text holds it, a "not reported yet" chip included.
func accountChips(header, account string) []string {
	var out []string
	for _, c := range withClass(header, "chip") {
		if slices.Contains(strings.FieldsFunc(visible(c), notKeyRune), account) {
			out = append(out, c)
		}
	}
	return out
}

// notKeyRune splits text into the words a key can be: an account id or a
// window name.
func notKeyRune(r rune) bool {
	isKey := r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.'
	return !isKey
}

// TestUIAccountWindows pins AC-9: the header shows one limit chip per
// reported window of each account, naming the account, the window and,
// when reported, when it resets, its status as the chip's class; an account
// without windows says so; each account has a usage pill apart from its
// chips. Since task 1536 the chips are the account's quota (/v1/quota), so
// the fixture stores each run's windows there as the writer folds them.
func TestUIAccountWindows(t *testing.T) {
	f := setup(t)
	windows := map[string][]object{
		"acct-none": nil,
		"acct-one":  {{"window": "five_hour", "status": "rejected", "resets_at": gateTime}},
		"acct-two": {{"window": "five_hour", "status": "allowed", "resets_at": gateTime},
			{"window": "seven_day", "status": "allowed_warning", "resets_at": gateTime}},
		"acct-three": {{"window": "five_hour", "status": "allowed", "resets_at": gateTime},
			{"window": "seven_day", "status": "rejected", "resets_at": nil},
			{"window": "seven_day_opus", "status": nil, "resets_at": nil}},
	}
	order := []string{"acct-none", "acct-one", "acct-two", "acct-three"}
	base := f.cfg.Routing.Accounts[0]
	f.cfg.Routing.Accounts = nil
	for i, name := range order {
		account := base
		account.ID = contract.Key(name)
		f.cfg.Routing.Accounts = append(f.cfg.Routing.Accounts, account)
		if windows[name] == nil {
			continue
		}
		f.finished(t, 10+i, "execute", "succeeded", "", 5, epoch)
		write(t, f.db, "UPDATE stage_runs SET account_id=?, limit_windows_json=? WHERE id=?", name, encoded(t, windows[name]), id((10+i)*10))
		seedQuota(t, f, name, (10+i)*10, windows[name])
	}
	header := byID(t, page(t, f.screen(at(minute)), "/ui/", http.StatusOK), "health")
	for _, name := range order {
		chips := accountChips(header, name)
		if windows[name] == nil {
			if len(chips) != 1 || !strings.Contains(visible(chips[0]), "not reported yet") {
				t.Errorf("account %s: chips %q, want one reading not reported yet", name, chips)
			}
		} else {
			want(t, len(chips), len(windows[name]))
		}
		for _, w := range windows[name] {
			status := "unknown"
			if w["status"] != nil {
				status = w["status"].(string)
			}
			found := slices.ContainsFunc(chips, func(c string) bool {
				k := startOf(t, c)
				resets := strings.Contains(visible(c), resetsIn)
				return k.hasClass("chip-"+status) && slices.Contains(strings.FieldsFunc(visible(c), notKeyRune), w["window"].(string)) &&
					resets == (w["resets_at"] != nil)
			})
			if !found {
				t.Errorf("account %s: no chip-%s chip names %s, %q only when it reports a reset, in %q", name, status, w["window"], resetsIn, chips)
			}
		}
		pills := 0
		for _, p := range withClass(header, "usage") {
			if startOf(t, p).hasClass("chip") {
				t.Errorf("a usage pill is styled as a limit chip: %s", p)
			}
			if slices.Contains(strings.FieldsFunc(visible(p), notKeyRune), name) {
				pills++
			}
		}
		want(t, pills, 1)
	}
}
