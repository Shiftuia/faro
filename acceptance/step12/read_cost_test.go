package step12_test

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/api"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/ui"
	"modernc.org/sqlite"
)

// Both hits and misses count. The fixture's query-only pool has one connection,
// which must be returned before the handler can take it for its snapshot.
func (f *fixture) readPages(t *testing.T) int {
	t.Helper()
	conn, err := f.reader.Conn(t.Context())
	must(t, err)
	defer func() { _ = conn.Close() }()
	total := 0
	must(t, conn.Raw(func(raw any) error {
		for _, op := range []sqlite.DBStatusOp{sqlite.DBStatusCacheHit, sqlite.DBStatusCacheMiss} {
			n, _, err := raw.(sqlite.DBStatus).Status(op, true)
			if err != nil {
				return err
			}
			total += n
		}
		return nil
	}))
	return total
}

// Add only archived tasks, with invocations outside both usage windows. The
// first account stops reporting before the second account's history grows.
func (f *fixture) screenHistory(t *testing.T, first, count int, account string) {
	t.Helper()
	imported := encoded(t, example[contract.EventRecord](t, "event.broker-event-imported").Payload)
	windows := encoded(t, []object{{"window": "five_hour", "status": "allowed", "resets_at": gateTime}})
	for n := first; n < first+count; n++ {
		if n%2 == 0 {
			f.finished(t, n, "execute", "succeeded", "", 5, minute, costs("0.5")...)
			f.closeTask(t, n, "done", "delivered", nil)
		} else {
			f.finished(t, n, "execute", "stopped", "", 5, minute, costs("0.2")...)
			f.closeTask(t, n, "cancelled", "cancelled", nil)
		}
		write(t, f.db, `UPDATE stage_runs SET account_id=?, limit_windows_json=? WHERE id=?`, account, windows, id(n*10))
		cmd := id(n + 20000)
		write(t, f.db, `INSERT INTO events(id,ts,kind,actor_kind,actor_id,causation_kind,causation_id,causation_attempt,payload_json)
 VALUES(?,?,'command.finished','system','worker','command',?,1,?)`, id(n+30000), minute, cmd,
			encoded(t, object{"command_id": cmd, "kind": "send_notification", "ok": true, "error": nil, "result": object{"message_ref": nil}}))
		write(t, f.db, `INSERT INTO events(id,ts,kind,actor_kind,actor_id,causation_kind,causation_id,payload_json)
 VALUES(?,?,'event.rejected','system','engine','event',?,'{"rejected_kind":"command.finished","reason_code":"schema_invalid","detail":null}')`,
			id(n+40000), minute, id(n+30000))
		write(t, f.db, `INSERT INTO events(id,ts,kind,actor_kind,actor_id,payload_json)
 VALUES(?,?,'broker.event_imported','system','faro',?)`, id(n+50000), minute, imported)
	}
	// Force overflow pages as on a real task carrying a long brief.
	write(t, f.db, `UPDATE tasks SET archived_at=?, spec_json=json_set(spec_json,'$.brief_md',?)
 WHERE id BETWEEN ? AND ?`, gateTime, strings.Repeat("history ", 1900), id(first), id(first+count-1))
}

// Measure the reads the two live fragments actually issue. A failed response
// must never look like a cheaper read.
func (f *fixture) screenPages(t *testing.T) map[string]int {
	t.Helper()
	apiReads := f.reads(at(plus(8 * 24 * time.Hour)))
	schemas := map[string]string{
		"/v1/queue": schemaQueue, "/v1/quota": schemaQuota, "/v1/health": schemaHealth,
		"/v1/nodes": schemaNodes, "/v1/tasks": schemaTaskList, "/v1/tasks/" + id(10): schemaTask,
	}
	pages := map[string]int{}
	h := ui.New(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.RequestURI()
		rec := httptest.NewRecorder()
		f.readPages(t)
		apiReads.ServeHTTP(rec, r)
		n := f.readPages(t)
		readOK(t, rec, path, schemas[r.URL.Path])
		if n == 0 {
			t.Fatalf("GET %s: counter saw no database pages", path)
		}
		t.Logf("GET %s: %d bytes, %d pages", path, rec.Body.Len(), n)
		pages[path] += n
		_, err := w.Write(rec.Body.Bytes())
		must(t, err)
	}))
	page(t, h, "/ui/live", http.StatusOK)
	page(t, h, "/ui/tasks/"+id(10)+"/live", http.StatusOK)
	return pages
}

// The same visible work should cost the same on each poll. Health also
// owes an exact event_count, so allow the pages of that count separately.
func TestScreenReadsCostIndependentOfHistory(t *testing.T) {
	f := nodesFixture(t)
	idle := f.cfg.Routing.Accounts[0]
	idle.ID = "idle"
	f.cfg.Routing.Accounts = append(f.cfg.Routing.Accounts, idle)
	f.runningRoute(t, 10)
	f.failureGate(t, 11)
	f.seedTask(t, 12, "research", "backlog")
	f.seedTask(t, 13, "research", "queued")
	f.seedTask(t, 14, "research", "cancelled")
	f.closeTask(t, 14, "cancelled", "cancelled", nil)
	f.seedTask(t, 15, "research", "done")
	f.closeTask(t, 15, "done", "delivered", nil)
	gc := example[contract.EventRecord](t, "event.command-finished-gc").Payload
	write(t, f.db, `INSERT INTO events(id,ts,kind,actor_kind,actor_id,causation_kind,causation_id,causation_attempt,payload_json)
 VALUES(?,?,'command.finished','system','worker','command',?,1,?)`, id(80), minute, gc["command_id"], encoded(t, gc))
	f.screenHistory(t, 10000, 32, "idle")
	f.screenHistory(t, 10032, 8, "primary-account")
	short := f.screenPages(t)
	f.screenHistory(t, 10040, 384, "primary-account")
	long := f.screenPages(t)

	f.readPages(t)
	want(t, scalar[int](t, f.reader, "SELECT count(*) FROM events"), total(t, f, "events"))
	countPages := f.readPages(t)
	want(t, len(short), 10) // nine screen reads and one task detail
	want(t, len(long), len(short))
	for path, before := range short {
		slack := 24 // deeper b-trees for the same lookups
		if path == "/v1/health" {
			slack += countPages
		}
		if after := long[path]; after == 0 || after > before+slack {
			t.Errorf("GET %s: %d pages over 40 archived tasks, %d over 424, allowed growth %d", path, before, after, slack)
		}
	}
}

func TestTaskListMergesStatesInSeqOrder(t *testing.T) {
	f := listFixture(t)
	f.seedTask(t, 15, "research", "done")
	f.closeTask(t, 15, "done", "delivered", nil)
	f.seedTask(t, 16, "research", "backlog")
	f.seedTask(t, 17, "research", "cancelled")
	f.closeTask(t, 17, "cancelled", "cancelled", nil)
	// The newest task has the smallest id. Only seq orders the merged page.
	f.seedTask(t, 9, "research", "running")
	write(t, f.db, "UPDATE tasks SET archived_at=? WHERE id=?", gateTime, id(15))
	write(t, f.db, "UPDATE tasks SET title='needle' WHERE id IN (?,?,?)", id(10), id(15), id(9))
	write(t, f.db, "UPDATE tasks SET spec_json=json_set(spec_json,'$.brief_md','needle') WHERE id IN (?,?)", id(12), id(16))
	h := f.reads(at(minute))
	for _, c := range []struct {
		query string
		order []int
	}{
		{"", []int{9, 17, 16, 14, 13, 12, 11, 10}},
		{"&archived=true", []int{9, 17, 16, 15, 14, 13, 12, 11, 10}},
		{"&text=needle", []int{9, 16, 12, 10}},
		{"&text=needle&archived=true", []int{9, 16, 15, 12, 10}},
	} {
		cursor := ""
		for i := 0; i < len(c.order); i += 2 {
			path := "/v1/tasks?limit=2" + c.query + cursor
			doc := read(t, h, path, schemaTaskList)
			rows := summaries(t, doc)
			want(t, len(rows), min(2, len(c.order)-i))
			for j, row := range rows {
				want(t, row["id"], any(id(c.order[i+j])))
			}
			if i+2 >= len(c.order) {
				want(t, doc["next_before_seq"], nil)
				continue
			}
			want(t, doc["next_before_seq"], rows[1]["seq"])
			cursor = "&before_seq=" + strconv.Itoa(integer(t, doc["next_before_seq"]))
		}
	}
}

func TestQueueAccountWindowsAreTheLatestRunsOwn(t *testing.T) {
	f := setup(t)
	primary := f.cfg.Routing.Accounts[0]
	idle, empty := primary, primary
	idle.ID, empty.ID = "idle", "empty"
	f.cfg.Routing.Accounts = []contract.Account{primary, idle, empty}
	older := []object{{"window": "five_hour", "status": "allowed", "resets_at": gateTime}}
	latest := []object{{"window": "seven_day", "status": "allowed_warning", "resets_at": nil}}
	// Completion order differs from creation order. A later run without
	// windows cannot hide the most recently created report.
	for i, r := range []struct {
		account, ended string
		windows        []object
	}{
		{"idle", gateTime, older},
		{"idle", minute, latest},
		{"idle", gateTime, nil},
		{"primary-account", gateTime, older},
		{"empty", gateTime, nil},
		{"removed", gateTime, latest},
	} {
		n := 10 + i
		f.task(t, f.db, n, "running", "execute", "p2", nil, f.decl.Ref)
		f.seedRun(t, runSeed{task: n, n: n * 10, stage: "execute", attempt: 1, state: "succeeded", account: r.account, ended: r.ended})
		if r.windows != nil {
			write(t, f.db, "UPDATE stage_runs SET limit_windows_json=? WHERE id=?", encoded(t, r.windows), id(n*10))
		}
	}
	q := read(t, f.reads(at(plus(8*24*time.Hour))), "/v1/queue", schemaQueue)
	want(t, names(t, q["accounts"], "account_id"), `["primary-account","idle","empty"]`)
	a := accountRow(t, q, "idle")
	want(t, encoded(t, a["windows"]), encoded(t, latest))
	want(t, a["windows_stage_run_id"], any(id(110)))
	want(t, a["windows_observed_at"], any(minute))
	p := accountRow(t, q, "primary-account")
	want(t, encoded(t, p["windows"]), encoded(t, older))
	want(t, p["windows_stage_run_id"], any(id(130)))
	e := accountRow(t, q, "empty")
	want(t, encoded(t, e["windows"]), "[]")
	want(t, e["windows_stage_run_id"], nil)
	want(t, e["windows_observed_at"], nil)
}

func TestScreenStopsReadingWhenItsCallerLeft(t *testing.T) {
	f := setup(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	book := captureLogs(t)
	// The queue handler has accepted the request when it takes its clock.
	log := &readLog{next: f.reads(func() time.Time {
		cancel()
		return instant(minute)
	})}
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/ui/live", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	ui.New(log).ServeHTTP(httptest.NewRecorder(), req)
	if got := log.take(); len(got) != 1 || got[0] != "/v1/queue" {
		t.Errorf("after cancellation during queue, got reads %v, want only /v1/queue", got)
	}
	if got := book.atLeast(slog.LevelWarn); len(got) != 1 || !strings.HasPrefix(got[0], "WARN request abandoned ") || !strings.Contains(got[0], "path=/v1/queue") {
		t.Errorf("want one abandonment warning for /v1/queue and no errors, got %v", got)
	}
}

// A dependency may cancel its own work while the client is still waiting.
// Conversely, a client disconnect must not hide a genuine host failure.
func TestOnlyCallerCancellationDowngradesReadErrors(t *testing.T) {
	f := setup(t)
	for _, c := range []struct {
		name string
		left bool
		err  error
	}{
		{"live caller", false, context.Canceled},
		{"independent failure", true, errHost},
	} {
		t.Run(c.name, func(t *testing.T) {
			book := captureLogs(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			h := f.reads(at(minute), func(d *api.ReadDeps) {
				d.Host = func(context.Context) (api.HostFacts, error) {
					if c.left {
						cancel()
					}
					return api.HostFacts{}, c.err
				}
			})
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, "/v1/health", nil))
			wantReadError(t, rec, "/v1/health", http.StatusInternalServerError, "internal")
			got := book.atLeast(slog.LevelWarn)
			if len(got) != 1 || !strings.HasPrefix(got[0], "ERROR request failed ") || !strings.Contains(got[0], "path=/v1/health") {
				t.Errorf("want one request failure for /v1/health, got %v", got)
			}
		})
	}
}
