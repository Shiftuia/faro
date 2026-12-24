//go:build realproc && linux

package uishots_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/api"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/internal/uishots"
	"github.com/Shiftuia/faro/ui"
	"github.com/Shiftuia/faro/worktype"
)

type tableTaskSeed struct {
	n                                     int
	title, wtName, wtSha, state, repo     string
	tier, class, outcome, created, closed string
	labels                                []string
}

func insertTableTask(t *testing.T, tx *sql.Tx, s tableTaskSeed) {
	t.Helper()
	taskID := fmt.Sprintf("0193a1b2-0000-7000-8000-%012x", 0x9000+s.n)
	evID := fmt.Sprintf("0193a1b2-0000-7000-8000-%012x", 0xa000+s.n)
	spec := contract.TaskSpec{
		Schema: "faro.task-spec.v1", IdempotencyKey: contract.IdempotencyKey(taskID), Title: s.title,
		WorkType: contract.Key(s.wtName), BriefMD: "Browser table test fixture.",
		Acceptance:    []contract.AcceptanceItem{{N: 1, Text: "Tables sort and filter."}},
		PriorityClass: contract.PriorityClass(s.class), Tier: contract.Tier(s.tier),
	}
	raw, err := json.Marshal(spec)
	must(t, err)
	sum := sha256.Sum256(raw)
	dig := hex.EncodeToString(sum[:])
	res, err := tx.ExecContext(t.Context(),
		`INSERT INTO events(id,ts,kind,task_id,actor_kind,actor_id,idempotency_key,payload_json)
		 VALUES(?,?,'task.submitted',?,'human','owner',?,?)`,
		evID, s.created, taskID, taskID, `{"submit_sha256":"`+dig+`"}`)
	must(t, err)
	seq, err := res.LastInsertId()
	must(t, err)
	var outCode, outJSON, closedVal any
	if s.outcome != "" {
		outCode = s.outcome
		outJSON = `{"code":"` + s.outcome + `","delivery_ref":null,"gate_id":null}`
		closedVal = s.closed
	}
	_, err = tx.ExecContext(t.Context(), `INSERT INTO tasks(id,seq,source_kind,source_id,idempotency_key,submit_sha256,
		spec_json,title,work_type_sha256,priority_class,tier,primary_repo,state,outcome_code,outcome_json,
		enqueued_at,enqueue_seq,created_at,updated_at,closed_at,notify_on_end)
		VALUES(?,?,'human','owner',?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,0)`,
		taskID, seq, taskID, dig, string(raw), s.title, s.wtSha, s.class, s.tier, s.repo, s.state, outCode, outJSON,
		s.created, seq, s.created, s.created, closedVal)
	must(t, err)
	for _, lbl := range s.labels {
		_, err = tx.ExecContext(t.Context(), `INSERT INTO task_labels(task_id,label) VALUES(?,?)`, taskID, lbl)
		must(t, err)
	}
}

// seedTableTasks enriches the seeded database with 4 backlog tasks and 85
// newer finished tasks (105 total across two pages of 100); fx.Recent[0] keeps
// the lowest seq so it falls on page 2 and is marked "Oldest target alpha".
func seedTableTasks(t *testing.T, fx uishots.Fixture) {
	t.Helper()
	cfg, _ := load(t, fx)
	path := filepath.Join(string(cfg.Server.DataDir), "faro.db")
	db, err := sql.Open("sqlite", path+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(1000)")
	must(t, err)
	defer func() { _ = db.Close() }()

	var devRef, cfgEvent string
	must(t, db.QueryRowContext(t.Context(), `SELECT sha256 FROM work_types WHERE name='dev.repo' LIMIT 1`).Scan(&devRef))
	must(t, db.QueryRowContext(t.Context(), `SELECT id FROM events WHERE kind='config.applied' LIMIT 1`).Scan(&cfgEvent))

	// Pin the shipped research work type beside dev.repo so work-type select filtering has two choices.
	decls, err := worktype.Load(shipped.WithSchemas(t, map[string][]byte{"research.json": shipped.WorkType(t, "research")}))
	must(t, err)
	resDecl := decls[0]
	resJSON, err := json.Marshal(resDecl.Decl)
	must(t, err)
	resRef := string(resDecl.Ref.SHA256)

	tx, err := db.BeginTx(t.Context(), nil)
	must(t, err)
	defer func() { _ = tx.Rollback() }()
	_, err = tx.ExecContext(t.Context(),
		`INSERT INTO work_types(sha256,name,version,declaration_json,applied_event_id) VALUES(?,?,?,?,?) ON CONFLICT DO NOTHING`,
		resRef, string(resDecl.Ref.Name), resDecl.Ref.Version, string(resJSON), cfgEvent)
	must(t, err)

	// fx.Recent[0] has the lowest seq of the 20 seeded closed tasks, so it sits on page 2.
	_, err = tx.ExecContext(t.Context(), `UPDATE tasks SET title='Oldest target alpha', primary_repo='second-brain',
		work_type_sha256=?, state='cancelled', outcome_code='cancelled',
		outcome_json='{"code":"cancelled","delivery_ref":null,"gate_id":null}' WHERE id=?`, resRef, fx.Recent[0])
	must(t, err)
	_, err = tx.ExecContext(t.Context(), `INSERT INTO task_labels(task_id,label) VALUES(?,'ui')`, fx.Recent[0])
	must(t, err)

	tsAgo := func(d time.Duration) string { return screenClock.Add(-d).Format("2006-01-02T15:04:05.000000000Z") }
	for i := range 85 {
		state, outcome, wt, sha, repo := "done", "checked", "dev.repo", devRef, "faro"
		var lbls []string
		if i < 20 {
			state, outcome, wt, sha, repo = "cancelled", "cancelled", "research", resRef, "second-brain"
		} else if i%5 == 0 {
			lbls = []string{"defect", "ui"}
		} else if i%7 == 0 {
			lbls = []string{"ui-extra"}
		}
		insertTableTask(t, tx, tableTaskSeed{
			n: 200 + i, title: fmt.Sprintf("Extra finished %02d", i), wtName: wt, wtSha: sha, state: state,
			repo: repo, tier: "M", class: "p2", outcome: outcome, labels: lbls,
			created: tsAgo(3 * time.Hour), closed: tsAgo(2*time.Hour - time.Duration(i)*time.Minute),
		})
	}
	for _, b := range []tableTaskSeed{
		{n: 1, title: "Alpha table sorting", wtName: "dev.repo", wtSha: devRef, state: "backlog", repo: "faro",
			tier: "L", class: "p1", labels: []string{"defect", "ui"}, created: tsAgo(12*24*time.Hour + 2*time.Hour)},
		{n: 2, title: "Beta research note", wtName: "research", wtSha: resRef, state: "backlog", repo: "second-brain",
			tier: "M", class: "p2", labels: []string{"ui-extra"}, created: tsAgo(2*24*time.Hour + time.Hour)},
		{n: 3, title: "Gamma alpha followup", wtName: "dev.repo", wtSha: devRef, state: "backlog", repo: "faro",
			tier: "S", class: "p3", labels: []string{"ops"}, created: tsAgo(5 * time.Hour)},
		{n: 4, title: "Delta cleanup", wtName: "dev.repo", wtSha: devRef, state: "backlog", repo: "second-brain",
			tier: "S", class: "p1", created: tsAgo(26 * time.Hour)},
	} {
		insertTableTask(t, tx, b)
	}
	must(t, tx.Commit())
}

// runBrowserJSON loads url in headless chromium and decodes the base64 JSON
// written into #out by the test harness.
func runBrowserJSON(t *testing.T, url string, dst any) {
	t.Helper()
	browser := os.Getenv("CHROMIUM")
	if browser == "" {
		browser = "chromium"
	}
	scratch, err := os.MkdirTemp("", "faro-tables-")
	must(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(scratch) })
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, browser,
		"--headless", "--no-sandbox", "--disable-gpu", "--disable-dev-shm-usage", "--hide-scrollbars",
		"--no-first-run", "--disable-extensions", "--disable-background-networking", "--disable-sync",
		"--disable-crash-reporter", "--no-proxy-server", "--force-device-scale-factor=1",
		"--user-data-dir="+filepath.Join(scratch, "profile"), "--window-size=1280,1000",
		"--virtual-time-budget=15000", "--dump-dom", url)
	cmd.Env = append(os.Environ(), "HOME="+scratch, "TMPDIR="+scratch)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 2 * time.Second
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err = cmd.Run()
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	if err != nil {
		t.Fatalf("%s --dump-dom: %v\n%s", browser, err, stderr.String())
	}
	dom := stdout.String()
	_, rest, ok := strings.Cut(dom, `<pre id="out">`)
	encoded, _, closed := strings.Cut(rest, "</pre>")
	if !ok || !closed || strings.TrimSpace(encoded) == "" {
		t.Fatalf("harness wrote no output:\n%s\n%s", dom, stderr.String())
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encoded))
	must(t, err)
	must(t, json.Unmarshal(raw, dst))
}

type tableInteractionReport struct {
	Error                    string   `json:"error"`
	BacklogInitial           int      `json:"backlog_initial"`
	BacklogHasShowMore       bool     `json:"backlog_has_show_more"`
	BacklogAgeAsc            []string `json:"backlog_age_asc"`
	BacklogAgeDesc           []string `json:"backlog_age_desc"`
	BacklogTitleAlpha        []string `json:"backlog_title_alpha"`
	BacklogLabelUI           []string `json:"backlog_label_ui"`
	BacklogCombined          []string `json:"backlog_combined"`
	FinishedInitial          int      `json:"finished_initial"`
	FinishedScopeBefore      string   `json:"finished_scope_before"`
	FinishedHasShowMore      bool     `json:"finished_has_show_more"`
	FinishedOldestBeforeMore int      `json:"finished_oldest_before_more"`
	FinishedAfterMore        int      `json:"finished_after_more"`
	FinishedScopeAfter       string   `json:"finished_scope_after"`
	FinishedHasMoreAfter     bool     `json:"finished_has_more_after"`
	FinishedOldestAfterMore  int      `json:"finished_oldest_after_more"`
	AfterRefreshBacklogOpen  bool     `json:"after_refresh_backlog_open"`
	AfterRefreshBacklogRows  []string `json:"after_refresh_backlog_rows"`
	AfterRefreshFinishedAll  int      `json:"after_refresh_finished_all"`
	AfterRefreshFinishedSort string   `json:"after_refresh_finished_sort"`
	AfterRefreshFinishedVis  int      `json:"after_refresh_finished_vis"`
	AfterRefreshScope        string   `json:"after_refresh_scope"`
}

// harnessOpen starts a harness page with the helpers that drive the screen framed in it.
const harnessOpen = `<!doctype html>
<html><head><meta charset="utf-8"><title>tables</title></head>
<body style="margin:0"><pre id="out"></pre><script>
(function () {
  function emit(obj) {
    document.getElementById("out").textContent = btoa(unescape(encodeURIComponent(JSON.stringify(obj))));
  }
  function visibleRows(doc, tableID) {
    return Array.prototype.slice.call(doc.querySelectorAll("#" + tableID + " tbody tr")).filter(function (tr) {
      return !tr.hidden && getComputedStyle(tr).display !== "none";
    });
  }
  function colIndex(doc, tableID, key) {
    var ths = doc.querySelectorAll("#" + tableID + " thead th[data-key]");
    for (var i = 0; i < ths.length; i++) if (ths[i].getAttribute("data-key") === key) return i;
    return -1;
  }
  function colTexts(doc, tableID, key) {
    var idx = colIndex(doc, tableID, key);
    return visibleRows(doc, tableID).map(function (tr) { return tr.children[idx].textContent.trim(); });
  }
  function findSelectWithOption(root, val) {
    var sels = root.querySelectorAll("select");
    for (var i = 0; i < sels.length; i++) {
      for (var j = 0; j < sels[i].options.length; j++) {
        if (sels[i].options[j].value === val) return sels[i];
      }
    }
    return null;
  }
  function setSelect(sel, val) { sel.value = val; sel.dispatchEvent(new Event("change", {bubbles: true})); }
  function setInput(inp, val) { inp.value = val; inp.dispatchEvent(new Event("input", {bubbles: true})); }
  function findShowMore(root) {
    var btns = root.querySelectorAll("button");
    for (var i = 0; i < btns.length; i++) {
      if (btns[i].textContent.toLowerCase().indexOf("show more") >= 0 && !btns[i].hidden && getComputedStyle(btns[i]).display !== "none") {
        return btns[i];
      }
    }
    return null;
  }
  function waitUntil(cond, cb, tries) {
    if (cond() || tries <= 0) return cb();
    setTimeout(function () { waitUntil(cond, cb, tries - 1); }, 30);
  }
  function scope(doc) { return doc.querySelector("#recent [data-loaded]").parentElement.textContent; }
`

const interactionHarness = harnessOpen + `

  var frame = document.createElement("iframe");
  frame.width = "1280"; frame.height = "900";
  frame.onload = function () {
    try {
      var d = frame.contentDocument;
      var r = {};
      var backlogSec = d.getElementById("backlog");
      backlogSec.open = true;
      r.backlog_initial = visibleRows(d, "backlog-table").length;
      r.backlog_has_show_more = !!findShowMore(backlogSec);

      var ageTh = d.querySelector('#backlog-table thead th[data-key="age"]');
      ageTh.click();
      r.backlog_age_asc = colTexts(d, "backlog-table", "age");
      ageTh.click();
      r.backlog_age_desc = colTexts(d, "backlog-table", "age");

      var bInput = backlogSec.querySelector("input");
      if (!bInput) throw new Error("no title filter input in backlog");
      setInput(bInput, "alpha");
      r.backlog_title_alpha = colTexts(d, "backlog-table", "task");
      setInput(bInput, "");

      var bLabel = findSelectWithOption(backlogSec, "ui");
      if (!bLabel) throw new Error("no label select with ui in backlog");
      setSelect(bLabel, "ui");
      r.backlog_label_ui = colTexts(d, "backlog-table", "task");
      setSelect(bLabel, "");

      var bRepo = findSelectWithOption(backlogSec, "second-brain");
      var bType = findSelectWithOption(backlogSec, "dev.repo");
      var bClass = findSelectWithOption(backlogSec, "p1");
      if (!bRepo || !bType || !bClass) throw new Error("missing backlog filter select");
      setSelect(bRepo, "second-brain");
      setSelect(bType, "dev.repo");
      setSelect(bClass, "p1");
      r.backlog_combined = colTexts(d, "backlog-table", "task");

      var recSec = d.getElementById("recent");
      r.finished_initial = d.querySelectorAll("#recent-table tbody tr").length;
      r.finished_scope_before = scope(d);
      var moreBtn = findShowMore(recSec);
      r.finished_has_show_more = !!moreBtn;
      var fInput = recSec.querySelector("input");
      if (!fInput) throw new Error("no title filter input in finished");
      setInput(fInput, "oldest target alpha");
      r.finished_oldest_before_more = visibleRows(d, "recent-table").length;
      if (!moreBtn) throw new Error("no show more button in finished");
      moreBtn.click();

      waitUntil(function () { return d.querySelectorAll("#recent-table tbody tr").length > 100; }, function () {
        r.finished_after_more = d.querySelectorAll("#recent-table tbody tr").length;
        r.finished_scope_after = scope(d);
        r.finished_has_more_after = !!findShowMore(recSec);
        r.finished_oldest_after_more = visibleRows(d, "recent-table").length;

        setInput(fInput, "");
        var fOutcome = findSelectWithOption(recSec, "cancelled");
        if (!fOutcome) throw new Error("no outcome select with cancelled in finished");
        setSelect(fOutcome, "cancelled");
        d.querySelector('#recent-table thead th[data-key="seq"]').click();

        var oldLive = d.getElementById("live");
        d.dispatchEvent(new Event("visibilitychange"));
        waitUntil(function () { return d.getElementById("live") !== oldLive; }, function () {
          r.after_refresh_backlog_open = !!d.getElementById("backlog").open;
          r.after_refresh_backlog_rows = colTexts(d, "backlog-table", "task");
          r.after_refresh_finished_all = d.querySelectorAll("#recent-table tbody tr").length;
          r.after_refresh_finished_sort = d.querySelector('#recent-table thead th[data-key="seq"]').getAttribute("aria-sort");
          r.after_refresh_finished_vis = visibleRows(d, "recent-table").length;
          r.after_refresh_scope = scope(d);
          emit(r);
        }, 80);
      }, 80);
    } catch (e) {
      emit({error: String(e)});
    }
  };
  frame.src = "/ui/";
  document.body.appendChild(frame);
})();
</script></body></html>`

// TestUIBacklogAndFinishedSortFilterShowMoreAndSurviveRefresh pins AC-1 and AC-2
// in headless Chromium: Backlog loads all held tasks, sorts by age asc/desc and
// filters client-side (title substring, repo, work type, class, exact label);
// Finished loads page 1 (100), shows scope note and 'show more', appends page 2
// via before_seq, updates scope note and hides 'show more'; filter, sort and
// loaded Finished rows survive a live refresh; only GET requests are sent.
func TestUIBacklogAndFinishedSortFilterShowMoreAndSurviveRefresh(t *testing.T) {
	fx, _ := seeded(t)
	seedTableTasks(t, fx)
	cfg, db := load(t, fx)
	reads := api.NewReadHandlerWith(db, cfg, api.ReadDeps{Now: func() time.Time { return screenClock }, Host: screenHost})

	var nonGet, liveHits atomic.Int32
	uiHandler := owned(ui.New(reads))
	mux := http.NewServeMux()
	mux.HandleFunc("/ui/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			nonGet.Add(1)
		}
		if r.URL.Path == "/ui/live" {
			liveHits.Add(1)
		}
		uiHandler.ServeHTTP(w, r)
	})
	mux.HandleFunc("/harness", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, interactionHarness)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	var r tableInteractionReport
	runBrowserJSON(t, srv.URL+"/harness", &r)
	if r.Error != "" {
		t.Fatalf("browser harness error: %s", r.Error)
	}
	if n := nonGet.Load(); n != 0 {
		t.Errorf("UI sent %d non-GET requests, want 0", n)
	}
	assertBacklogInteractions(t, r)
	assertFinishedInteractions(t, r, liveHits.Load())
}

func assertBacklogInteractions(t *testing.T, r tableInteractionReport) {
	t.Helper()
	if r.BacklogInitial != 4 || r.BacklogHasShowMore {
		t.Errorf("backlog initial=%d show_more=%v, want 4 and false", r.BacklogInitial, r.BacklogHasShowMore)
	}
	if !slices.Equal(r.BacklogAgeAsc, []string{"5h", "1d", "2d", "12d"}) {
		t.Errorf("backlog age asc = %q, want [5h 1d 2d 12d]", r.BacklogAgeAsc)
	}
	if !slices.Equal(r.BacklogAgeDesc, []string{"12d", "2d", "1d", "5h"}) {
		t.Errorf("backlog age desc = %q, want [12d 2d 1d 5h]", r.BacklogAgeDesc)
	}
	if !slices.Equal(r.BacklogTitleAlpha, []string{"Alpha table sorting", "Gamma alpha followup"}) {
		t.Errorf("backlog title filter 'alpha' = %q", r.BacklogTitleAlpha)
	}
	if !slices.Equal(r.BacklogLabelUI, []string{"Alpha table sorting"}) {
		t.Errorf("backlog label filter 'ui' = %q, want exact match [Alpha table sorting]", r.BacklogLabelUI)
	}
	if !slices.Equal(r.BacklogCombined, []string{"Delta cleanup"}) {
		t.Errorf("backlog combined filter = %q, want [Delta cleanup]", r.BacklogCombined)
	}
}

func assertFinishedInteractions(t *testing.T, r tableInteractionReport, liveHits int32) {
	t.Helper()
	if r.FinishedInitial != 100 || !r.FinishedHasShowMore || r.FinishedOldestBeforeMore != 0 {
		t.Errorf("finished before more: rows=%d show_more=%v oldest_match=%d", r.FinishedInitial, r.FinishedHasShowMore, r.FinishedOldestBeforeMore)
	}
	if oneLine(r.FinishedScopeBefore) != "filters apply to the 100 loaded tasks" {
		t.Errorf("finished scope before more: %q", r.FinishedScopeBefore)
	}
	if r.FinishedAfterMore != 105 || r.FinishedHasMoreAfter || r.FinishedOldestAfterMore != 1 {
		t.Errorf("finished after more: rows=%d show_more=%v oldest_match=%d", r.FinishedAfterMore, r.FinishedHasMoreAfter, r.FinishedOldestAfterMore)
	}
	if oneLine(r.FinishedScopeAfter) != "filters apply to the 105 loaded tasks" {
		t.Errorf("finished scope after more: %q", r.FinishedScopeAfter)
	}
	if liveHits == 0 {
		t.Error("live refresh did not hit /ui/live")
	}
	if !r.AfterRefreshBacklogOpen || !slices.Equal(r.AfterRefreshBacklogRows, []string{"Delta cleanup"}) {
		t.Errorf("after refresh backlog: open=%v rows=%q", r.AfterRefreshBacklogOpen, r.AfterRefreshBacklogRows)
	}
	if r.AfterRefreshFinishedAll != 105 || r.AfterRefreshFinishedSort != "ascending" || r.AfterRefreshFinishedVis != 21 {
		t.Errorf("after refresh finished: all=%d sort=%q visible_cancelled=%d (want 105, ascending, 21)",
			r.AfterRefreshFinishedAll, r.AfterRefreshFinishedSort, r.AfterRefreshFinishedVis)
	}
	if oneLine(r.AfterRefreshScope) != "filters apply to the 105 loaded tasks" {
		t.Errorf("after refresh scope: %q", r.AfterRefreshScope)
	}
}

// oneLine is page text with its runs of white space as one space each.
func oneLine(text string) string { return strings.Join(strings.Fields(text), " ") }

type lateCancelReport struct {
	Error          string   `json:"error"`
	BacklogBefore  []string `json:"backlog_before"`
	BacklogAfter   []string `json:"backlog_after"`
	FinishedBefore []string `json:"finished_before"`
	FinishedAfter  []string `json:"finished_after"`
	Scope          string   `json:"scope"`
	HasMore        bool     `json:"has_more"`
}

const lateCancelHarness = harnessOpen + `
  var frame = document.createElement("iframe");
  frame.width = "1280"; frame.height = "900";
  frame.onload = function () {
    var d = frame.contentDocument, r = {};
    var rows = function () { return d.querySelectorAll("#recent-table tbody tr").length; };
    d.getElementById("backlog").open = true;
    r.backlog_before = colTexts(d, "backlog-table", "seq");
    d.querySelector('#recent-table thead th[data-key="seq"]').click();
    findShowMore(d.getElementById("recent")).click();
    waitUntil(function () { return rows() > 100; }, function () {
      r.finished_before = colTexts(d, "recent-table", "seq");
      fetch("/cancel").then(function () {
        var oldLive = d.getElementById("live");
        d.dispatchEvent(new Event("visibilitychange"));
        waitUntil(function () { return d.getElementById("live") !== oldLive; }, function () {
          r.backlog_after = colTexts(d, "backlog-table", "seq");
          r.finished_after = colTexts(d, "recent-table", "seq");
          r.scope = scope(d);
          r.has_more = !!findShowMore(d.getElementById("recent"));
          emit(r);
        }, 80);
      }).catch(function (e) { emit({error: String(e)}); });
    }, 80);
  };
  frame.src = "/ui/";
  document.body.appendChild(frame);
})();
</script></body></html>`

// TestUIFinishedRefreshShowsATaskCancelledBelowTheFirstPage pins AC-2's loaded range: a task that leaves Backlog
// for a place among the further pages the reader loaded shows in Finished at the next refresh, in the chosen sort.
func TestUIFinishedRefreshShowsATaskCancelledBelowTheFirstPage(t *testing.T) {
	fx, _ := seeded(t)
	seedTableTasks(t, fx)
	cfg, db := load(t, fx)
	write, err := sql.Open("sqlite", filepath.Join(string(cfg.Server.DataDir), "faro.db")+"?_pragma=busy_timeout(1000)")
	must(t, err)
	t.Cleanup(func() { _ = write.Close() })
	_, err = write.ExecContext(t.Context(), `UPDATE tasks SET state='backlog', outcome_code=NULL, outcome_json=NULL,
		closed_at=NULL WHERE id=?`, fx.Recent[1])
	must(t, err)
	older := fmt.Sprintf("#%d", scalar[int](t, db, "SELECT seq FROM tasks WHERE id=?", fx.Recent[1]))

	reads := api.NewReadHandlerWith(db, cfg, api.ReadDeps{Now: func() time.Time { return screenClock }, Host: screenHost})
	mux := http.NewServeMux()
	mux.Handle("/ui/", owned(ui.New(reads)))
	mux.HandleFunc("/cancel", func(w http.ResponseWriter, r *http.Request) {
		_, err := write.ExecContext(r.Context(), `UPDATE tasks SET state='cancelled', outcome_code='cancelled',
			outcome_json='{"code":"cancelled","delivery_ref":null,"gate_id":null}', closed_at=? WHERE id=?`,
			screenClock.Format("2006-01-02T15:04:05.000000000Z"), fx.Recent[1])
		if err != nil {
			t.Errorf("cancel the older task: %v", err)
		}
	})
	mux.HandleFunc("/harness", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, lateCancelHarness)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	var r lateCancelReport
	runBrowserJSON(t, srv.URL+"/harness", &r)
	if r.Error != "" {
		t.Fatalf("browser harness error: %s", r.Error)
	}
	if !slices.Contains(r.BacklogBefore, older) || slices.Contains(r.BacklogAfter, older) {
		t.Errorf("backlog holds %s: before %q, after %q; want it to leave", older, r.BacklogBefore, r.BacklogAfter)
	}
	if len(r.FinishedBefore) != 104 || len(r.FinishedAfter) != 105 || r.FinishedAfter[1] != older {
		t.Errorf("finished rows %d then %d, second by seq %q; want 104, 105 and %s", len(r.FinishedBefore),
			len(r.FinishedAfter), r.FinishedAfter[:min(2, len(r.FinishedAfter))], older)
	}
	if oneLine(r.Scope) != "filters apply to the 105 loaded tasks" || r.HasMore {
		t.Errorf("after refresh scope=%q show_more=%v", r.Scope, r.HasMore)
	}
}

type tableLayoutReport struct {
	Name        string          `json:"name"`
	ClientWidth float64         `json:"client_width"`
	ScrollWidth float64         `json:"scroll_width"`
	Overflow    []string        `json:"overflow"`
	Squeezed    []string        `json:"squeezed"`
	BacklogCols map[string]bool `json:"backlog_cols"`
	RecentCols  map[string]bool `json:"recent_cols"`
	SortShown   []bool          `json:"sort_shown"`
	SortedAges  []string        `json:"sorted_ages"`
}

const layoutHarness = `<!doctype html>
<html><head><meta charset="utf-8"><title>layout</title></head>
<body style="margin:0"><pre id="out"></pre><script>
(function () {
  var viewports = [{name: "desktop", w: 1280, h: 800}, {name: "phone", w: 390, h: 844}];
  var results = [], left = viewports.length;
  function shown(e) { var b = e.getBoundingClientRect(); return b.width > 0 || b.height > 0; }
  function measureCols(doc, tableID) {
    var out = {};
    var ths = doc.querySelectorAll("#" + tableID + " thead th[data-key]");
    var row = doc.querySelector("#" + tableID + " tbody tr");
    for (var i = 0; i < ths.length; i++) {
      var k = ths[i].getAttribute("data-key");
      out[k] = !!(row && row.children[i] && shown(row.children[i]));
    }
    return out;
  }
  viewports.forEach(function (vp) {
    var frame = document.createElement("iframe");
    frame.width = String(vp.w); frame.height = String(vp.h);
    frame.style.border = "0"; frame.style.display = "block";
    frame.onload = function () {
      var d = frame.contentDocument, root = d.documentElement, vw = root.clientWidth;
      var backlog = d.getElementById("backlog");
      if (backlog) backlog.open = true;
      var r = {name: vp.name, client_width: vw, scroll_width: root.scrollWidth, overflow: [], squeezed: [],
        backlog_cols: measureCols(d, "backlog-table"), recent_cols: measureCols(d, "recent-table")};
      d.querySelectorAll("#backlog input, #backlog select, #recent input, #recent select, #recent button").forEach(function (el) {
        if (!shown(el)) return;
        var b = el.getBoundingClientRect();
        if (b.right > vw + 0.5 || b.left < -0.5) r.overflow.push(el.tagName + " " + Math.round(b.left) + ".." + Math.round(b.right));
      });
      if (vp.name === "phone") {
        d.querySelectorAll("#backlog-table tbody td, #recent-table tbody td").forEach(function (td) {
          if (!shown(td)) return;
          var b = td.getBoundingClientRect();
          if (b.right > vw + 0.5 || b.left < -0.5) r.overflow.push("td[" + td.getAttribute("data-label") + "] " + Math.round(b.left) + ".." + Math.round(b.right));
          if (b.width < 0.6 * vw) r.squeezed.push("td[" + td.getAttribute("data-label") + "] " + Math.round(b.width) + "px");
        });
      }
      r.sort_shown = Array.prototype.map.call(d.querySelectorAll("#backlog .sortby, #recent .sortby"), shown);
      if (vp.name === "phone") {
        var sort = d.querySelector("#backlog .sortby select");
        sort.value = "age:desc";
        sort.dispatchEvent(new Event("change"));
        r.sorted_ages = Array.prototype.map.call(d.querySelectorAll('#backlog-table td[data-label="age"]'), function (td) {
          return td.textContent;
        });
      }
      results.push(r);
      if (--left === 0) document.getElementById("out").textContent = btoa(unescape(encodeURIComponent(JSON.stringify(results))));
    };
    frame.src = "/ui/";
    document.body.appendChild(frame);
  });
})();
</script></body></html>`

// TestUIBacklogAndFinishedFit1280AndPhoneWithCollapsedColumns pins AC-2's
// responsive layout in headless Chromium: at 1280 px all Backlog (8) and
// Finished (9) columns and filter controls show with no horizontal scroll; on
// a 390 px phone less important columns collapse while primary columns render
// as full-width cards and filter controls fit inside 390 px.
func TestUIBacklogAndFinishedFit1280AndPhoneWithCollapsedColumns(t *testing.T) {
	fx, _ := seeded(t)
	seedTableTasks(t, fx)
	cfg, db := load(t, fx)
	reads := api.NewReadHandlerWith(db, cfg, api.ReadDeps{Now: func() time.Time { return screenClock }, Host: screenHost})
	mux := http.NewServeMux()
	mux.Handle("/ui/", owned(ui.New(reads)))
	mux.HandleFunc("/layout", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, layoutHarness)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	var reports []tableLayoutReport
	runBrowserJSON(t, srv.URL+"/layout", &reports)
	if len(reports) != 2 {
		t.Fatalf("got %d layout reports, want 2", len(reports))
	}
	for _, p := range reports {
		assertTableLayout(t, p)
	}
}

func assertTableLayout(t *testing.T, p tableLayoutReport) {
	t.Helper()
	if p.ScrollWidth > p.ClientWidth {
		t.Errorf("%s scrolls sideways: scrollWidth=%.0f clientWidth=%.0f", p.Name, p.ScrollWidth, p.ClientWidth)
	}
	if len(p.Overflow) > 0 {
		t.Errorf("%s elements overflow viewport: %q", p.Name, p.Overflow[:min(5, len(p.Overflow))])
	}
	if len(p.Squeezed) > 0 {
		t.Errorf("%s phone cells squeezed: %q", p.Name, p.Squeezed[:min(5, len(p.Squeezed))])
	}
	if p.Name == "desktop" {
		if !slices.Equal(p.SortShown, []bool{false, false}) {
			t.Errorf("desktop sorts by its headers; sort controls shown = %v", p.SortShown)
		}
		for _, k := range []string{"seq", "task", "repo", "type", "tier", "class", "labels", "age"} {
			if !p.BacklogCols[k] {
				t.Errorf("desktop backlog column %s is not visible: %v", k, p.BacklogCols)
			}
		}
		for _, k := range []string{"seq", "task", "repo", "type", "outcome", "finished", "duration", "cost", "labels"} {
			if !p.RecentCols[k] {
				t.Errorf("desktop finished column %s is not visible: %v", k, p.RecentCols)
			}
		}
		return
	}
	if !slices.Equal(p.SortShown, []bool{true, true}) || !slices.Equal(p.SortedAges, []string{"12d", "2d", "1d", "5h"}) {
		t.Errorf("phone sort controls shown = %v, ages sorted oldest first = %q", p.SortShown, p.SortedAges)
	}
	for _, k := range []string{"seq", "task", "class", "age"} {
		if !p.BacklogCols[k] {
			t.Errorf("phone backlog primary column %s is hidden", k)
		}
	}
	for _, k := range []string{"type", "tier", "labels"} {
		if p.BacklogCols[k] {
			t.Errorf("phone backlog secondary column %s did not collapse", k)
		}
	}
	for _, k := range []string{"seq", "task", "outcome", "finished"} {
		if !p.RecentCols[k] {
			t.Errorf("phone finished primary column %s is hidden", k)
		}
	}
	for _, k := range []string{"repo", "type", "duration", "cost", "labels"} {
		if p.RecentCols[k] {
			t.Errorf("phone finished secondary column %s did not collapse", k)
		}
	}
}
