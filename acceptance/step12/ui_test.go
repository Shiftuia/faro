package step12_test

import (
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/brokertest"
	"github.com/Shiftuia/faro/acceptance/internal/shipped"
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

// htmlAnswer expects status and an HTML page that is inert (see inert).
func htmlAnswer(t *testing.T, w *httptest.ResponseRecorder, path string, status int) string {
	t.Helper()
	if w.Code != status {
		t.Fatalf("GET %s: got %d, want %d\n%s", path, w.Code, status, w.Body)
	}
	if got := w.Header().Get("Content-Type"); !strings.HasPrefix(got, "text/html") {
		t.Fatalf("GET %s: content type %q, want text/html", path, got)
	}
	inert(t, path, w)
	return w.Body.String()
}

// inert checks what every UI answer carries: a policy that forbids script and
// framing by other origins, and markup with nothing that runs, posts or points
// at the API.
func inert(t *testing.T, path string, w *httptest.ResponseRecorder) {
	t.Helper()
	policy := w.Header().Get("Content-Security-Policy")
	for _, directive := range []string{"script-src 'none'", "frame-ancestors 'self'"} {
		if !strings.Contains(policy, directive) {
			t.Errorf("GET %s: Content-Security-Policy %q lacks %q", path, policy, directive)
		}
	}
	body := strings.ToLower(w.Body.String())
	for _, banned := range []string{"<script", "<form", "<button", "<input", `method="post"`, "/v1/"} {
		if strings.Contains(body, banned) {
			t.Errorf("GET %s: page contains %q", path, banned)
		}
	}
}

// section is the unescaped markup of the block carrying id, from its
// <section> to the end of it; blocks do not nest.
func section(t *testing.T, body, id string) string {
	t.Helper()
	at := strings.Index(body, `id="`+id+`"`)
	if at < 0 {
		t.Fatalf("no block %q in\n%s", id, body)
	}
	start := strings.LastIndex(body[:at], "<section")
	end := strings.Index(body[at:], "</section>")
	if start < 0 || end < 0 {
		t.Fatalf("block %q is not one <section>:\n%s", id, body)
	}
	return html.UnescapeString(body[start : at+end])
}

func shows(t *testing.T, block string, texts ...string) {
	t.Helper()
	for _, text := range texts {
		if !strings.Contains(block, text) {
			t.Errorf("block lacks %q:\n%s", text, block)
		}
	}
}

func hides(t *testing.T, block string, texts ...string) {
	t.Helper()
	for _, text := range texts {
		if strings.Contains(block, text) {
			t.Errorf("block shows %q:\n%s", text, block)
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

// gatesFixture holds a failure gate (task 20), a decision gate (task 30), an
// escalated task (40) and a delivered one (60).
func gatesFixture(t *testing.T) *fixture {
	f := setup(t)
	f.failureGate(t, 20)
	f.decisionGate(t, 30)
	f.closedTask(t, 40, "execute", "failed", "auth", "escalated", "escalated")
	f.closedTask(t, 60, "deliver", "succeeded", "", "done", "delivered")
	return f
}

// TestUIRefusesCallersWithoutRead pins AC-1: the pages need the read
// permission the /v1 reads need, and a refused caller sees no task.
func TestUIRefusesCallersWithoutRead(t *testing.T) {
	f := setup(t)
	submitter := f.cfg.Clients[0]
	submitter.Name, submitter.TokenSHA256 = "submitter", digest("submit-only")
	submitter.May = []contract.ConfigClientsElemMayElem{contract.ConfigClientsElemMayElemSubmit}
	f.cfg.Clients = append(f.cfg.Clients, submitter)
	f.task(t, f.db, 10, "queued", "", "p2", nil, f.decl.Ref)
	h := f.screen(at(epoch))
	shows(t, page(t, h, "/ui/", http.StatusOK), taskLink(10))
	for _, path := range []string{"/ui/", "/ui/tasks/" + id(10)} {
		for _, c := range []struct {
			authorization string
			status        int
		}{
			{"", http.StatusUnauthorized},
			{"Bearer not-a-client", http.StatusUnauthorized},
			{"Bearer submit-only", http.StatusForbidden},
		} {
			body := htmlAnswer(t, getAs(t, h, path, c.authorization), path, c.status)
			hides(t, body, id(10))
		}
	}
}

// TestUIPagesAreInert pins AC-2: the screen, a task page, the 404 page and
// the stylesheet all forbid script and foreign framing, and no page holds a
// script, a form, a POST or an API URL.
func TestUIPagesAreInert(t *testing.T) {
	f := gatesFixture(t)
	h := f.screen(at(minute))
	page(t, h, "/ui/", http.StatusOK)
	page(t, h, "/ui/tasks/"+id(20), http.StatusOK)
	page(t, h, "/ui/tasks/"+id(30), http.StatusOK)
	page(t, h, "/ui/tasks/"+id(999), http.StatusNotFound)
	w := get(t, h, "/ui/static/faro.css", token)
	want(t, w.Code, http.StatusOK)
	if got := w.Header().Get("Content-Type"); !strings.HasPrefix(got, "text/css") {
		t.Fatalf("stylesheet content type %q", got)
	}
	inert(t, "/ui/static/faro.css", w)
}

// links are every href and src value of a page; each must be quoted.
func links(t *testing.T, body string) []string {
	t.Helper()
	var out []string
	for _, attr := range []string{" href=", " src="} {
		for rest := body; ; {
			at := strings.Index(rest, attr)
			if at < 0 {
				break
			}
			rest = rest[at+len(attr):]
			if rest == "" || (rest[0] != '"' && rest[0] != '\'') {
				t.Fatalf("unquoted%s in %s", attr, body)
			}
			end := strings.IndexByte(rest[1:], rest[0])
			if end < 0 {
				t.Fatalf("unterminated%s in %s", attr, body)
			}
			out = append(out, html.UnescapeString(rest[1:1+end]))
			rest = rest[end+2:]
		}
	}
	return out
}

// TestUILinksResolveUnderAPrefix pins AC-3: every link is relative, the
// screen renders the same bytes under a stripped prefix, and every link
// followed from there answers 200.
func TestUILinksResolveUnderAPrefix(t *testing.T) {
	f := gatesFixture(t)
	f.task(t, f.db, 10, "queued", "", "p2", nil, f.decl.Ref)
	h := f.screen(at(minute))
	prefixed := http.StripPrefix("/faro", h)
	want(t, page(t, prefixed, "/faro/ui/", http.StatusOK), page(t, h, "/ui/", http.StatusOK))

	seen := map[string]bool{"/faro/ui/": true}
	queue := []string{"/faro/ui/"}
	for len(queue) > 0 {
		from := queue[0]
		queue = queue[1:]
		w := get(t, prefixed, from, token)
		want(t, w.Code, http.StatusOK)
		if strings.HasSuffix(from, ".css") {
			continue
		}
		for _, link := range links(t, w.Body.String()) {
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
	for _, target := range []string{"/faro/ui/static/faro.css", "/faro/ui/tasks/" + id(10), "/faro/ui/tasks/" + id(30)} {
		if !seen[target] {
			t.Errorf("no page links to %s; reached %v", target, seen)
		}
	}
}

// TestUIScreenShowsEveryBlock pins AC-4: each kind of work appears in its
// block with its fields, and every typed wait as its label.
func TestUIScreenShowsEveryBlock(t *testing.T) {
	t.Run("pause, backoff and a running run", func(t *testing.T) {
		body := page(t, queueFixture(t).screen(at(epoch)), "/ui/", http.StatusOK)
		shows(t, section(t, body, "running"), taskLink(14), "execute", "running", "subscription", "pinned-model", "high",
			"primary-account", "0.75")
		waiting := section(t, body, "waiting")
		shows(t, waiting, taskLink(10), taskLink(11), taskLink(12), "paused", taskLink(13), "retry at", minute)
		hides(t, waiting, taskLink(14))
		// Task 13's second attempt waits out the backoff its first, transient failure set.
		shows(t, visible(waiting), "attempt 2 after transient")
	})
	t.Run("contention", screenUnderContention)
	t.Run("priority", func(t *testing.T) {
		f := setup(t)
		f.cfg.Limits.AgentSlots = 1
		f.task(t, f.db, 10, "queued", "", "p2", nil, f.decl.Ref)
		f.task(t, f.db, 11, "queued", "", "p2", nil, f.decl.Ref)
		shows(t, section(t, page(t, f.screen(at(epoch)), "/ui/", http.StatusOK), "waiting"), taskLink(11), "#2 in queue")
	})
	t.Run("broker", screenWithBrokerWaits)
	t.Run("gates, failures and recent", func(t *testing.T) {
		f := gatesFixture(t)
		body := page(t, f.screen(at(minute)), "/ui/", http.StatusOK)
		decision := example[contract.GateRecord](t, "gate.decision")
		failure := example[contract.GateRecord](t, "gate.failure")
		gates := section(t, body, "gates")
		shows(t, gates, taskLink(30), "decision", decision.Question, taskLink(20), "failure", failure.Question)
		for _, o := range decision.Options {
			shows(t, gates, "faro gate answer "+id(330)+" "+string(o.ID))
		}
		for _, o := range failure.Options {
			shows(t, gates, "faro gate answer "+id(320)+" "+string(o.ID))
		}
		failed := section(t, body, "failed")
		shows(t, failed, taskLink(20), "execute", "lost", taskLink(40), "auth")
		hides(t, failed, taskLink(30), taskLink(60))
		shows(t, section(t, body, "recent"), taskLink(60), "done", "delivered", taskLink(40), "escalated", taskLink(30), "blocked")
		shows(t, section(t, body, "running"), "Nothing running.")
		shows(t, section(t, body, "waiting"), "Nothing waiting.")
	})
	t.Run("empty", func(t *testing.T) {
		body := page(t, setup(t).screen(at(epoch)), "/ui/", http.StatusOK)
		shows(t, section(t, body, "running"), "Nothing running.")
		shows(t, section(t, body, "waiting"), "Nothing waiting.")
		shows(t, section(t, body, "failed"), "No failures.")
		shows(t, section(t, body, "recent"), "No tasks yet.")
		shows(t, section(t, body, "health"), "aaaaaaaa")
	})
}

// screenUnderContention shows the agent slot, account and repo lease waits
// beside the runs that hold them.
func screenUnderContention(t *testing.T) {
	f := setup(t)
	f.cfg.Limits.AgentSlots = 3
	f.cfg.Routing.Accounts[0].MaxConcurrent = 2
	f.task(t, f.db, 10, "queued", "", "p2", nil, f.decl.Ref)
	f.waiting(t, f.db, 11, "retry", "p2")
	for _, n := range []int{12, 13, 16} {
		f.task(t, f.db, n, "running", "execute", "p2", nil, f.decl.Ref)
		f.seedRun(t, runSeed{n: 100 + n, task: n, attempt: 1, stage: "execute", state: "running", routed: true, started: epoch})
	}
	f.waiting(t, f.db, 14, "vault", "p2")
	f.waiting(t, f.db, 15, "vault", "p2")
	admit := contract.EventPayloadStageRunAdmitted{
		RepoLease: &contract.EventPayloadStageRunAdmittedRepoLease{RepoID: "second-brain"},
	}
	event := write(t, f.db, `INSERT INTO events(id,ts,kind,task_id,stage_run_id,actor_kind,actor_id,payload_json)
		VALUES(?,?,'stage_run.admitted',?,?,'system','engine',?)`, id(3000), epoch, id(14), id(214), encoded(t, admit))
	seq, err := event.LastInsertId()
	must(t, err)
	write(t, f.db, `UPDATE stage_runs SET state='starting', repo_lease_repo_id='second-brain',
		repo_lease_fencing_token=? WHERE id=?`, seq, id(214))
	body := page(t, f.screen(at(minute)), "/ui/", http.StatusOK)
	shows(t, section(t, body, "running"), taskLink(12), taskLink(13), taskLink(14), taskLink(16), "starting")
	waiting := section(t, body, "waiting")
	shows(t, waiting, taskLink(10), "all slots busy (3 runs)", taskLink(11), taskLink(15), "repo held")

	// The retry of task 11 waits for a slot and for its account, held by the three routed runs: the first wait
	// is its line, both are in the title.
	retry := rowWith(t, waiting, taskLink(11))
	shows(t, visible(retry), "all slots busy (3 runs)")
	hides(t, visible(retry), "account busy")
	if !slices.ContainsFunc(titles(retry), func(s string) bool {
		return strings.Contains(s, "all slots busy (3 runs)") && strings.Contains(s, "account busy (3 runs)")
	}) {
		t.Errorf("no title of the row holds both waits: %q\n%s", titles(retry), retry)
	}
}

// visible is the text of markup with every tag, attributes included, left out.
func visible(markup string) string {
	var b strings.Builder
	inTag := false
	for _, r := range markup {
		switch {
		case r == '<':
			inTag = true
		case r == '>':
			inTag = false
			b.WriteByte(' ')
		case !inTag:
			b.WriteRune(r)
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

// titles are the values of every title attribute in markup.
func titles(markup string) []string {
	var out []string
	for rest := markup; ; {
		at := strings.Index(rest, ` title="`)
		if at < 0 {
			return out
		}
		rest = rest[at+len(` title="`):]
		end := strings.IndexByte(rest, '"')
		if end < 0 {
			return out
		}
		out = append(out, rest[:end])
		rest = rest[end:]
	}
}

// rowWith is the table row of block whose markup holds text.
func rowWith(t *testing.T, block, text string) string {
	t.Helper()
	for _, row := range strings.Split(block, "<tr")[1:] {
		row = row[:strings.Index(row+"</tr>", "</tr>")]
		if strings.Contains(row, text) {
			return row
		}
	}
	t.Fatalf("no row holds %q in\n%s", text, block)
	return ""
}

// screenWithBrokerWaits shows a reservation the broker keeps waiting and a
// request it never answered.
func screenWithBrokerWaits(t *testing.T) {
	cfg := brokerConfig(t, example[contract.Config](t, "config.example"), "fake")
	f := setupWithDeclarations(t, cfg, shipped.WorkTypes(t))
	task, _, _ := waitingRun(t, f, brokertest.NewFake("waiting"), "ui-broker-waiting")
	running := section(t, page(t, f.screen(at(minute)), "/ui/", http.StatusOK), "running")
	shows(t, running, `href="tasks/`+string(task)+`"`, "starting", "waiting for host capacity")

	lost := brokertest.NewFake("held")
	lost.LoseFirstReply = true
	f2 := setupWithDeclarations(t, cfg, shipped.WorkTypes(t))
	e := f2.brokerEngine(at(epoch), lost)
	task2 := submit(t, f2.writes(e), "ui-broker-unavailable")
	must(t, e.Schedule(t.Context()))
	_, cmd, _ := claimedJob(t, f2, task2)
	_, err := e.ClaimCommandAttempt(t.Context(), string(cmd), 0, epoch)
	must(t, err)
	_ = e.ReconcileCapacity(t.Context())
	shows(t, section(t, page(t, f2.screen(at(minute)), "/ui/", http.StatusOK), "running"), "no answer from host broker")
}

// TestUITaskPage pins AC-5: a task page shows that task's timeline, gate,
// waits and totals, links back, and never a stream or transcript path; an
// unknown or malformed id is the 404 page.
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
	timeline := section(t, body, "timeline")
	want(t, strings.Count(timeline, "<tr")-1, len(runs))
	shows(t, timeline, "execute", "transient", "waiting", "0.1", "0.2")
	shows(t, section(t, body, "waits"), "retry at", minute)
	shows(t, section(t, body, "totals"), "0.3")

	failure := example[contract.GateRecord](t, "gate.failure")
	gates := section(t, page(t, h, "/ui/tasks/"+id(20), http.StatusOK), "gates")
	shows(t, gates, "failure", "open", failure.Question, gateTime, "faro gate answer "+id(320)+" "+string(failure.DefaultOption))
	for _, o := range failure.Options {
		shows(t, gates, string(o.ID), string(o.Label))
	}

	for _, unknown := range []string{id(999), "not-a-task"} {
		shows(t, page(t, h, "/ui/tasks/"+unknown, http.StatusNotFound), `href="../"`)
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

// TestUIBlockErrors pins AC-6: a read that fails or answers what the strict
// decoder refuses shows its typed error in the blocks it feeds, never empty
// rows or a zero cost, while the other blocks keep their rows; an unknown
// wait kind is never dropped silently.
// INV-3
func TestUIBlockErrors(t *testing.T) {
	f := queueFixture(t)
	queueBlocks := []string{"running", "waiting", "accounts"}
	for _, c := range []struct {
		name            string
		target          func(*http.Request) bool
		answer          func(http.ResponseWriter, *http.Request, *httptest.ResponseRecorder)
		broken, healthy []string
		shown           []string
	}{
		{"queue refused", readOf("/v1/queue", false), refused, queueBlocks, []string{"recent"}, []string{"internal", "500"}},
		{"unknown wait kind", readOf("/v1/queue", false), unknownWait, queueBlocks, []string{"recent"}, []string{unknownFormat}},
		{"task list undecodable", readOf("/v1/tasks", false), undecodable, []string{"recent"}, []string{"running", "waiting"}, []string{unknownFormat}},
		{"health refused", readOf("/v1/health", false), refused, []string{"health"}, []string{"running", "recent"}, []string{"health unavailable"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := ui.New(injected{next: f.reads(at(epoch)), target: c.target, answer: c.answer})
			body := page(t, h, "/ui/", http.StatusOK)
			for _, name := range c.broken {
				block := section(t, body, name)
				shows(t, block, `class="error"`)
				shows(t, block, c.shown...)
				hides(t, block, "<table", "$0.00", "Nothing running.", "Nothing waiting.", "No tasks yet.")
			}
			for _, name := range c.healthy {
				block := section(t, body, name)
				hides(t, block, `class="error"`)
				if !slices.ContainsFunc([]string{taskLink(10), taskLink(14)}, func(s string) bool { return strings.Contains(block, s) }) {
					t.Errorf("block %s lost its rows:\n%s", name, block)
				}
			}
		})
	}
}

// TestUIDetailReadErrors pins AC-6 for the per-task reads: a task detail the
// screen needs for a gate, a failure or a retry that fails or is refused
// shows its error in the blocks it feeds, never a false "none"; a task page
// whose own read fails shows that error in every block, with no table, row
// or zero total.
// INV-3
func TestUIDetailReadErrors(t *testing.T) {
	detail := func(n int) func(*http.Request) bool { return readOf("/v1/tasks/"+id(n), false) }
	for _, c := range []struct {
		name    string
		fixture func(*testing.T) *fixture
		target  func(*http.Request) bool
		answer  func(http.ResponseWriter, *http.Request, *httptest.ResponseRecorder)
		broken  []string
		healthy map[string]string
		shown   []string
	}{
		{"failure gate refused", gatesFixture, detail(20), refused, []string{"gates", "failed"},
			map[string]string{"recent": taskLink(20)}, []string{"internal", "500"}},
		{"escalated undecodable", gatesFixture, detail(40), undecodable, []string{"failed"},
			map[string]string{"gates": taskLink(20), "recent": taskLink(40)}, []string{unknownFormat}},
		{"retry refused", queueFixture, detail(13), refused, []string{"waiting"},
			map[string]string{"running": taskLink(14), "recent": taskLink(13)}, []string{"internal", "500"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := ui.New(injected{next: c.fixture(t).reads(at(minute)), target: c.target, answer: c.answer})
			body := page(t, h, "/ui/", http.StatusOK)
			for _, name := range c.broken {
				block := section(t, body, name)
				shows(t, block, `class="error"`)
				shows(t, block, c.shown...)
				hides(t, block, "No gates", "No failures.", "Nothing waiting.")
			}
			for name, row := range c.healthy {
				block := section(t, body, name)
				hides(t, block, `class="error"`)
				shows(t, block, row)
			}
		})
	}
	for _, c := range []struct {
		name   string
		answer func(http.ResponseWriter, *http.Request, *httptest.ResponseRecorder)
		shown  []string
	}{
		{"task page refused", refused, []string{"internal", "500"}},
		{"task page undecodable", undecodable, []string{unknownFormat}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := setup(t)
			f.failureGate(t, 20)
			h := ui.New(injected{next: f.reads(at(minute)), target: readOf("/v1/tasks/"+id(20), false), answer: c.answer})
			body := page(t, h, "/ui/tasks/"+id(20), http.StatusOK)
			shows(t, body, `href="../"`)
			for _, name := range []string{"task", "timeline", "gates", "waits", "totals"} {
				block := section(t, body, name)
				shows(t, block, `class="error"`)
				shows(t, block, c.shown...)
				hides(t, block, "<table", "<tr", "<li", "No gates", "No waits", "0s")
			}
		})
	}
}

// TestUITaskTitlesAreLinkText pins AC-4: every task link on the screen reads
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
	for block, tasks := range map[string][]int{
		"running": {14}, "waiting": {10, 11}, "gates": {20, 30}, "failed": {20, 40}, "recent": {10, 11, 14, 20, 30, 40, 60},
	} {
		markup := section(t, body, block)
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
	for rest := markup; ; {
		at := strings.Index(rest, attr)
		if at < 0 {
			return out
		}
		rest = rest[at:]
		open := strings.IndexByte(rest, '>')
		end := strings.Index(rest, "</a>")
		if open < 0 || end < open {
			return out
		}
		out = append(out, visible(rest[open+1:end]))
		rest = rest[end:]
	}
}

// TestUIAccountWindows pins AC-9: each account row shows one chip per
// reported window, the name verbatim and its status as the chip's class, for
// none, one, two and three windows.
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
	}
	block := section(t, page(t, f.screen(at(minute)), "/ui/", http.StatusOK), "accounts")
	for _, name := range order {
		row := rowOf(t, block, name)
		want(t, strings.Count(row, `class="chip `), len(windows[name]))
		for _, w := range windows[name] {
			status := "unknown"
			if w["status"] != nil {
				status = w["status"].(string)
			}
			shows(t, row, w["window"].(string), `class="chip chip-`+status+`"`)
		}
		if windows[name] == nil {
			shows(t, row, "not reported yet")
		}
	}
}

// rowOf is the table row of block that names text.
func rowOf(t *testing.T, block, text string) string {
	t.Helper()
	for _, row := range strings.Split(block, "<tr")[1:] {
		row = row[:strings.Index(row+"</tr>", "</tr>")]
		if strings.Contains(row, ">"+text+"<") {
			return row
		}
	}
	t.Fatalf("no row names %q in\n%s", text, block)
	return ""
}
