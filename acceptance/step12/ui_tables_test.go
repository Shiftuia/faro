package step12_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/ui"
)

// pageCap wraps a /v1 read handler to enforce a smaller page limit on matching
// /v1/tasks requests, proving the UI pages through next_before_seq regardless
// of the limit it asks for.
type pageCap struct {
	next   http.Handler
	state  string
	limit  int
	calls  atomic.Int32
	failAt int32
}

func (p *pageCap) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/v1/tasks" && r.URL.Query().Get("state") == p.state {
		n := p.calls.Add(1)
		if p.failAt > 0 && n == p.failAt {
			refused(w, r, nil)
			return
		}
		q := r.URL.Query()
		q.Set("limit", strconv.Itoa(p.limit))
		r = r.Clone(r.Context())
		r.URL.RawQuery = q.Encode()
		r.RequestURI = r.URL.RequestURI()
	}
	p.next.ServeHTTP(w, r)
}

// backlogSeed describes one held task to insert for Backlog table tests.
type backlogSeed struct {
	n         int
	title     string
	workType  string
	repo      string // empty means NULL primary_repo
	tier      string
	class     string
	labels    []string
	createdAt string
}

// seedBacklogBatch inserts every backlogSeed in one transaction so seeding
// 100+ held tasks stays fast and deterministic.
func (f *fixture) seedBacklogBatch(t *testing.T, rows []backlogSeed) {
	t.Helper()
	tx, err := f.db.BeginTx(t.Context(), nil)
	must(t, err)
	for _, r := range rows {
		wt := r.workType
		if wt == "" {
			wt = "research"
		}
		class := r.class
		if class == "" {
			class = "p2"
		}
		tier := r.tier
		if tier == "" {
			tier = "S"
		}
		created := r.createdAt
		if created == "" {
			created = epoch
		}
		f.task(t, tx, r.n, "backlog", "", class, nil, f.types[contract.Key(wt)].Ref)
		repoVal := any(r.repo)
		if r.repo == "" {
			repoVal = nil
		}
		write(t, tx, `UPDATE tasks SET title=?, tier=?, primary_repo=?, created_at=?, updated_at=?, enqueued_at=? WHERE id=?`,
			r.title, tier, repoVal, created, created, created, id(r.n))
		for _, lbl := range r.labels {
			write(t, tx, `INSERT INTO task_labels(task_id,label) VALUES(?,?)`, id(r.n), lbl)
		}
	}
	must(t, tx.Commit())
}

// finishedSeed describes one closed task (done or cancelled) for Finished tests.
type finishedSeed struct {
	n         int
	title     string
	workType  string
	repo      string
	state     string
	outcome   string
	labels    []string
	createdAt string
	closedAt  string
	cost      any
}

// seedFinishedBatch inserts closed tasks in one transaction for paging tests.
func (f *fixture) seedFinishedBatch(t *testing.T, rows []finishedSeed) {
	t.Helper()
	tx, err := f.db.BeginTx(t.Context(), nil)
	must(t, err)
	for _, code := range []string{"landed", "check_exhausted"} {
		write(t, tx, "INSERT INTO ref_outcome_codes (value, origin, added_seq) VALUES (?, 'fixture', 1) ON CONFLICT DO NOTHING", code)
	}
	for _, r := range rows {
		wt := r.workType
		if wt == "" {
			wt = "research"
		}
		f.task(t, tx, r.n, "running", "", "p2", nil, f.types[contract.Key(wt)].Ref)
		repoVal := any(r.repo)
		if r.repo == "" {
			repoVal = nil
		}
		outcome := encoded(t, object{"code": r.outcome, "delivery_ref": nil, "gate_id": nil})
		write(t, tx, `UPDATE tasks SET state=?, title=?, primary_repo=?, outcome_code=?, outcome_json=?,
			created_at=?, enqueued_at=?, closed_at=?, updated_at=? WHERE id=?`,
			r.state, r.title, repoVal, r.outcome, outcome, r.createdAt, r.createdAt, r.closedAt, r.closedAt, id(r.n))
		for _, lbl := range r.labels {
			write(t, tx, `INSERT INTO task_labels(task_id,label) VALUES(?,?)`, id(r.n), lbl)
		}
		if r.cost != nil {
			runN := r.n*10 + 1
			runID := id(runN)
			cseq := created(t, tx, r.n, runN, "execute", 1, nil)
			write(t, tx, `INSERT INTO stage_runs(id,task_id,stage,kind,attempt,state,created_seq,started_at,ended_at,running_s,result_json,result_schema,routing_key,created_at)
				VALUES(?,?,'execute','execute',1,'succeeded',?,?,?,60,'{}','faro/result.research.v2','done',?)`, runID, id(r.n), cseq, r.createdAt, r.closedAt, r.createdAt)
			write(t, tx, `INSERT INTO invocations(stage_run_id,n,kind,started_at,ended_at,terminal_event,model_reported,input_tokens,output_tokens,
				cache_read_tokens,cache_write_tokens,reasoning_tokens,cost_usd,usage_partial,stdout_sha256,stdout_bytes,stderr_sha256,stderr_bytes,event_id)
				VALUES(?,1,'initial',?,?,1,NULL,100,50,0,0,NULL,?,0,?,0,?,0,?)`, runID, r.createdAt, r.closedAt, r.cost, digest("o"), digest("e"), id(r.n+1000))
		}
	}
	must(t, tx.Commit())
}

// assertFilterAttrs verifies each expected column's data-filter attribute and
// that no other column declares one.
func assertFilterAttrs(t *testing.T, table string, s sortable, expected map[string]string) {
	t.Helper()
	for i, key := range s.keys {
		got := s.heads[i].attrs["data-filter"]
		if got != expected[key] {
			t.Errorf("%s column %s has data-filter %q, want %q", table, key, got, expected[key])
		}
	}
}

// TestUIBacklogLoadsAllHeldTasksWithAgeAndFilters pins AC-1: Backlog pages
// through /v1/tasks?state=backlog to the end so every held task renders in one
// table without pagination (exact count, never "100+"), showing #seq, title,
// repo, work type, tier, priority class, labels and age in days ('12d', hours
// below one day, exact created timestamp in title; age only in Backlog), with
// sortable headers and declarative client-side filter controls.
func TestUIBacklogLoadsAllHeldTasksWithAgeAndFilters(t *testing.T) {
	t.Run("all held tasks beyond one page and age", testBacklogAllHeldAndAge)
	t.Run("follows next_before_seq across pages and reports later page failure", testBacklogPagingAndError)
}

func testBacklogAllHeldAndAge(t *testing.T) {
	f := pipelineFixture(t)
	now := instant(epoch).Add(15*24*time.Hour + 3*time.Hour)
	tsAgo := func(d time.Duration) string { return now.Add(-d).Format("2006-01-02T15:04:05.000000000Z") }

	featured := []backlogSeed{
		{n: 500, title: "Oldest defect", workType: "dev.repo-lite", repo: "second-brain", tier: "L", class: "p1",
			labels: []string{"defect", "ui"}, createdAt: tsAgo(12*24*time.Hour + 3*time.Hour)},
		{n: 501, title: "Just over a day", workType: "research", repo: "hostres", tier: "M", class: "p2",
			labels: []string{"ops"}, createdAt: tsAgo(26 * time.Hour)},
		{n: 502, title: "Almost a day", workType: "research", repo: "hostres", tier: "S", class: "p2",
			createdAt: tsAgo(23 * time.Hour)},
		{n: 503, title: "Five hours old", workType: "research", repo: "", tier: "S", class: "p3",
			createdAt: tsAgo(5 * time.Hour)},
		{n: 504, title: "Half hour old", workType: "research", repo: "hostres", tier: "S", class: "p3",
			createdAt: tsAgo(30 * time.Minute)},
	}
	rows := append(slices.Clone(featured), make([]backlogSeed, 0, 110)...)
	for i := range 110 {
		rows = append(rows, backlogSeed{
			n: 600 + i, title: fmt.Sprintf("Held backlog item %03d", i), workType: "research",
			repo: "hostres", tier: "S", class: "p3", createdAt: tsAgo(48 * time.Hour),
		})
	}
	f.seedBacklogBatch(t, rows)
	f.runningRoute(t, 20)
	f.seedTask(t, 10, "research", "queued")
	f.seedTask(t, 30, "research", "done", stage{id: "execute", kind: "execute", attempt: 1, state: "succeeded"})
	f.closeAt(t, 30, "done", "delivered", nil, tsAgo(time.Hour))

	h := f.screen(func() time.Time { return now })
	for _, path := range []string{"/ui/", "/ui/live"} {
		t.Run(path, func(t *testing.T) {
			assertBacklogRender(t, page(t, h, path, http.StatusOK), featured)
		})
	}
}

func assertBacklogRender(t *testing.T, body string, featured []backlogSeed) {
	t.Helper()
	backlog := byID(t, body, "backlog")
	s := tableOf(t, body, "backlog-table")
	want(t, len(s.rows), 115)
	if !slices.Equal(s.keys, backlogKeys) {
		t.Fatalf("backlog-table keys %q, want %q", s.keys, backlogKeys)
	}
	tblTag := startOf(t, byID(t, body, "backlog-table"))
	if tblTag.attrs["data-next-before-seq"] != "" || tblTag.attrs["data-more-src"] != "" {
		t.Errorf("backlog-table must not paginate: attrs %v", tblTag.attrs)
	}
	assertFilterAttrs(t, "backlog-table", s, map[string]string{
		"task": "text", "repo": "select", "type": "select", "class": "select", "labels": "labels",
	})
	want(t, s.types[s.column(t, "age")], "num")
	for _, other := range []string{"now-table", "queue-table", "recent-table"} {
		if slices.Contains(tableOf(t, body, other).keys, "age") {
			t.Errorf("%s carries an age column; age belongs in Backlog only", other)
		}
	}
	for _, label := range []string{visible(byID(t, body, "count-backlog")), visible(named(backlog, "summary")[0])} {
		shows(t, label, "115")
		hides(t, label, "+")
	}
	checkAge := func(n int, text, stamp string, secs int) {
		cells := named(rowWith(t, backlog, taskLink(n)), "td")
		cell := cells[s.column(t, "age")]
		want(t, visible(cell), text)
		want(t, startOf(t, cell).attrs["title"], stamp)
		sameDecimal(t, startOf(t, cell).attrs["data-v"], strconv.Itoa(secs))
	}
	checkAge(500, "12d", featured[0].createdAt, int((12*24*time.Hour+3*time.Hour)/time.Second))
	checkAge(501, "1d", featured[1].createdAt, int(26*time.Hour/time.Second))
	checkAge(502, "23h", featured[2].createdAt, int(23*time.Hour/time.Second))
	checkAge(503, "5h", featured[3].createdAt, int(5*time.Hour/time.Second))
	checkAge(504, "0h", featured[4].createdAt, int(30*time.Minute/time.Second))

	row500 := named(rowWith(t, backlog, taskLink(500)), "td")
	want(t, visible(row500[s.column(t, "repo")]), "second-brain")
	want(t, visible(row500[s.column(t, "type")]), "dev.repo-lite")
	want(t, visible(row500[s.column(t, "tier")]), "L")
	want(t, visible(row500[s.column(t, "class")]), "p1")
	shows(t, visible(row500[s.column(t, "labels")]), "defect", "ui")

	row503 := named(rowWith(t, backlog, taskLink(503)), "td")
	want(t, visible(row503[s.column(t, "repo")]), "—")
	want(t, startOf(t, row503[s.column(t, "repo")]).attrs["data-v"], "")
	want(t, visible(row503[s.column(t, "labels")]), "—")
	want(t, startOf(t, row503[s.column(t, "labels")]).attrs["data-v"], "")
}

func testBacklogPagingAndError(t *testing.T) {
	f := pipelineFixture(t)
	rows := make([]backlogSeed, 5)
	for i := range 5 {
		rows[i] = backlogSeed{n: 700 + i, title: fmt.Sprintf("Paged held %d", i), repo: "hostres", createdAt: epoch}
	}
	f.seedBacklogBatch(t, rows)

	capped := &pageCap{next: f.reads(at(plus(time.Hour))), state: "backlog", limit: 2}
	body := page(t, ui.New(capped), "/ui/", http.StatusOK)
	want(t, len(tableOf(t, body, "backlog-table").rows), 5)
	if capped.calls.Load() < 3 {
		t.Errorf("backlog made %d API calls at page size 2 over 5 tasks, want at least 3", capped.calls.Load())
	}
	shows(t, visible(byID(t, body, "count-backlog")), "5")

	failing := &pageCap{next: f.reads(at(plus(time.Hour))), state: "backlog", limit: 2, failAt: 2}
	broken := page(t, ui.New(failing), "/ui/", http.StatusOK)
	errorBlock(t, byID(t, broken, "backlog"), "internal", "500")
}

// TestUIFinishedPagesWithShowMoreAndDeclaresScope pins AC-2 for Finished:
// initial load shows the newest page (100 done+cancelled tasks) with its
// columns, filter declarations, loaded-count scope note and next cursor;
// GET /ui/finished?before_seq= loads the next page without gaps or duplicates,
// under a prefix too, with read auth, 405 on writes, 400/422 on bad queries
// and an error on a backing read failure.
func TestUIFinishedPagesWithShowMoreAndDeclaresScope(t *testing.T) {
	t.Run("pages 100 newest and loads rest via before_seq", testFinishedTwoPages)
	t.Run("no cursor when all finished tasks fit one page", testFinishedSinglePage)
	t.Run("auth, methods, malformed before_seq, and read failure", testFinishedRefusals)
}

func testFinishedTwoPages(t *testing.T) {
	f := pipelineFixture(t)
	rows := make([]finishedSeed, 0, 105)
	for i := range 105 {
		state, outcome, wt, repo := "done", "landed", "dev.repo-lite", "hostres"
		var cost any = "0.25"
		var lbls []string
		if i%3 == 0 {
			state, outcome, wt, repo, cost = "cancelled", "cancelled", "research", "second-brain", nil
		} else if i%5 == 0 {
			outcome, lbls = "check_exhausted", []string{"defect", "ui"}
		}
		closed := plus(time.Duration(i+1) * time.Minute)
		rows = append(rows, finishedSeed{
			n: 800 + i, title: fmt.Sprintf("Finished item %03d", i), workType: wt, repo: repo,
			state: state, outcome: outcome, labels: lbls, createdAt: epoch, closedAt: closed, cost: cost,
		})
	}
	f.seedFinishedBatch(t, rows)
	h := f.screen(at(plus(3 * time.Hour)))

	body := page(t, h, "/ui/", http.StatusOK)
	recent := byID(t, body, "recent")
	s := tableOf(t, body, "recent-table")
	if !slices.Equal(s.keys, recentKeys) {
		t.Fatalf("recent-table keys %q, want %q", s.keys, recentKeys)
	}
	assertFilterAttrs(t, "recent-table", s, map[string]string{
		"task": "text", "repo": "select", "type": "select", "outcome": "select", "labels": "labels",
	})
	want(t, len(s.rows), 100)
	shows(t, strings.ToLower(visible(recent)), "filters apply to the 100 loaded tasks")

	tblTag := startOf(t, byID(t, body, "recent-table"))
	want(t, tblTag.attrs["data-more-src"], "finished")
	nextSeq := tblTag.attrs["data-next-before-seq"]
	if nextSeq == "" {
		t.Fatal("recent-table carries no data-next-before-seq while 5 older tasks remain")
	}
	seen := map[string]bool{}
	for r, cells := range s.cells {
		seen[hrefOf(t, "recent-table", r, "seq", cells[0])] = true
	}

	more := page(t, h, "/ui/finished?before_seq="+nextSeq, http.StatusOK)
	want(t, page(t, http.StripPrefix("/faro", h), "/faro/ui/finished?before_seq="+nextSeq, http.StatusOK), more)
	if rootNext := startOf(t, more).attrs["data-next-before-seq"]; rootNext != "" {
		t.Errorf("last /ui/finished page still sets data-next-before-seq=%q", rootNext)
	}
	page2Rows := named(more, "tr")
	want(t, len(page2Rows), 5)
	for r, tr := range page2Rows {
		tds := named(tr, "td")
		want(t, len(tds), len(recentKeys))
		href := hrefOf(t, "finished-page-2", r, "seq", tds[0])
		if seen[href] {
			t.Errorf("page 2 repeats task %s already on page 1", href)
		}
		seen[href] = true
	}
	want(t, len(seen), 105)
	for i := range 105 {
		if !seen["tasks/"+id(800+i)] {
			t.Errorf("paging lost finished task %d", 800+i)
		}
	}
}

func testFinishedSinglePage(t *testing.T) {
	f := pipelineFixture(t)
	rows := make([]finishedSeed, 4)
	for i := range 4 {
		rows[i] = finishedSeed{
			n: 950 + i, title: fmt.Sprintf("Small finished %d", i), workType: "research", repo: "hostres",
			state: "done", outcome: "delivered", createdAt: epoch, closedAt: plus(time.Duration(i+1) * time.Minute),
		}
	}
	f.seedFinishedBatch(t, rows)
	body := page(t, f.screen(at(plus(time.Hour))), "/ui/", http.StatusOK)
	want(t, len(tableOf(t, body, "recent-table").rows), 4)
	want(t, startOf(t, byID(t, body, "recent-table")).attrs["data-next-before-seq"], "")
	shows(t, strings.ToLower(visible(byID(t, body, "recent"))), "filters apply to the 4 loaded tasks")
}

func testFinishedRefusals(t *testing.T) {
	f := pipelineFixture(t)
	f.seedFinishedBatch(t, []finishedSeed{{
		n: 10, title: "Closed task", workType: "research", repo: "hostres",
		state: "done", outcome: "delivered", createdAt: epoch, closedAt: minute,
	}})
	submitter := f.cfg.Clients[0]
	submitter.Name, submitter.TokenSHA256 = "submitter", digest("submit-only")
	submitter.May = []contract.ConfigClientsElemMayElem{contract.ConfigClientsElemMayElemSubmit}
	f.cfg.Clients = append(f.cfg.Clients, submitter)

	log := &readLog{next: f.reads(at(plus(time.Hour)))}
	h := ui.New(log)
	shows(t, page(t, h, "/ui/finished", http.StatusOK), id(10))
	log.take()

	for _, c := range []struct {
		auth   string
		status int
	}{
		{"", http.StatusUnauthorized},
		{"Bearer not-a-client", http.StatusUnauthorized},
		{"Bearer submit-only", http.StatusForbidden},
	} {
		hides(t, htmlAnswer(t, getAs(t, h, "/ui/finished", c.auth), "/ui/finished", c.status), id(10))
	}
	log.take()

	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
		req := httptest.NewRequestWithContext(t.Context(), method, "/ui/finished", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		htmlAnswer(t, w, method+" /ui/finished", http.StatusMethodNotAllowed)
	}
	for _, bad := range []string{
		"/ui/finished?before_seq=0",
		"/ui/finished?before_seq=-1",
		"/ui/finished?before_seq=abc",
		"/ui/finished?before_seq=1&before_seq=2",
		"/ui/finished?unknown=1",
	} {
		w := get(t, h, bad, token)
		if w.Code != http.StatusUnprocessableEntity && w.Code != http.StatusBadRequest {
			t.Errorf("GET %s: got %d, want 422 or 400", bad, w.Code)
		}
		secured(t, bad, w)
		inert(t, bad, w.Body.String())
	}
	if got := log.take(); len(got) != 0 {
		t.Errorf("refused methods and bad queries made /v1 reads: %q", got)
	}

	broken := ui.New(injected{next: f.reads(at(plus(time.Hour))), target: listOf("done"), answer: refused})
	w := get(t, broken, "/ui/finished", token)
	if w.Code < 500 {
		t.Errorf("GET /ui/finished on backing read failure: got %d, want 5xx", w.Code)
	}
	secured(t, "/ui/finished failure", w)
	inert(t, "/ui/finished failure", w.Body.String())
}

// TestUIOneTableComponentInFaroJSStaysReadOnly pins AC-2: one data-driven table
// component in static/faro.js serves both Backlog and Finished (referencing the
// generic data-filter and pagination attributes with no table-id branches),
// under the unchanged CSP and with GET-only requests.
func TestUIOneTableComponentInFaroJSStaysReadOnly(t *testing.T) {
	h := setup(t).screen(at(minute))
	w := get(t, h, "/ui/static/faro.js", token)
	want(t, w.Code, http.StatusOK)
	secured(t, "/ui/static/faro.js", w)
	script := w.Body.String()
	for _, attr := range []string{`"data-filter"`, `"data-more-src"`, `"data-next-before-seq"`} {
		if !strings.Contains(script, attr) {
			t.Errorf("static/faro.js does not reference %s for the shared table component", attr)
		}
	}
	for _, specific := range []string{"backlog-table", "recent-table"} {
		if strings.Contains(script, specific) {
			t.Errorf("static/faro.js hardcodes %q instead of one column-driven table component", specific)
		}
	}
	for _, writeMethod := range []string{`"POST"`, `"PUT"`, `"DELETE"`, `"PATCH"`} {
		if strings.Contains(script, writeMethod) {
			t.Errorf("static/faro.js contains write method %s", writeMethod)
		}
	}
}
