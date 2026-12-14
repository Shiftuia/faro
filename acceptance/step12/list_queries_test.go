package step12_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/Shiftuia/faro/api"
	"github.com/Shiftuia/faro/contract"
)

// population seeds count tasks numbered from first, alternating research and
// dev.repo-lite and cycling through queued, running between stages, blocked
// on a failure gate, done and cancelled. Every task but a queued one has runs
// with usage; none has an active run. With revise, each task pins its own
// revision of its work type.
func (f *fixture) population(t *testing.T, first, count int, revise bool) {
	t.Helper()
	for i := range count {
		n := first + i
		workType, entry := contract.Key("research"), "execute"
		if i%2 == 1 {
			workType, entry = "dev.repo-lite", "implement"
		}
		if revise {
			workType = f.revision(t, workType, 100+n)
		}
		failed := stage{id: entry, kind: "execute", attempt: 1, state: "failed", failure: "limit", runningS: 30, invs: costs("0.25", nil)}
		switch (i / 2) % 5 {
		case 0:
			f.seedTask(t, n, workType, "queued")
		case 1:
			f.seedTask(t, n, workType, "running", failed)
		case 2:
			f.seedTask(t, n, workType, "running", failed)
			f.openGate(t, n, "failure", n*10, gateTime)
		case 3:
			if entry == "execute" {
				f.seedTask(t, n, workType, "done", failed,
					stage{id: "execute", kind: "execute", attempt: 2, state: "succeeded", runningS: 40, invs: costs("1.5")},
					stage{id: "deliver", kind: "deliver", attempt: 1, state: "succeeded"})
				f.closeTask(t, n, "done", "delivered", "research/note-"+strconv.Itoa(n)+".md@"+strings.Repeat("c", 40))
			} else {
				f.seedTask(t, n, workType, "done", failed)
				f.closeTask(t, n, "done", "checked", nil)
			}
		case 4:
			failed.state, failed.failure = "stopped", ""
			f.seedTask(t, n, workType, "cancelled", failed)
			f.closeTask(t, n, "cancelled", "cancelled", nil)
		}
	}
}

// revision pins version of a shipped work type, its stages and edges
// unchanged, and returns the key seedTask knows it by.
func (f *fixture) revision(t *testing.T, name contract.Key, version int) contract.Key {
	t.Helper()
	d := f.types[name]
	d.Decl.Version = version
	d.Ref.Version = version
	d.Ref.SHA256 = digest(encoded(t, d.Decl))
	f.pin(t, f.db, d)
	key := contract.Key(string(name) + "@" + strconv.Itoa(version))
	f.types[key] = d
	return key
}

// retrying seeds task n, running with one active run: a retry waiting after
// a failed first attempt.
func (f *fixture) retrying(t *testing.T, n int) {
	t.Helper()
	f.seedTask(t, n, "research", "running",
		stage{id: "execute", kind: "execute", attempt: 1, state: "failed", failure: "transient", runningS: 12, invs: costs("0.5")},
		stage{id: "execute", kind: "execute", attempt: 2, state: "waiting"})
}

// statementLog keeps the text of every statement a pool's connections
// prepare, query or execute.
type statementLog struct {
	mu    sync.Mutex
	texts []string
}

func (l *statementLog) add(query string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.texts = append(l.texts, query)
}

// take returns the statements logged since the last take.
func (l *statementLog) take() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := l.texts
	l.texts = nil
	return out
}

// countingReader is a query-only pool over the fixture's database whose
// connections log every statement they run.
func countingReader(t *testing.T, f *fixture) (*sql.DB, *statementLog) {
	t.Helper()
	log := &statementLog{}
	db := sql.OpenDB(countingConnector{
		dsn: f.path + "?_pragma=foreign_keys(1)&_pragma=busy_timeout(0)&_pragma=query_only(1)",
		drv: f.reader.Driver(), log: log,
	})
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	return db, log
}

type countingConnector struct {
	dsn string
	drv driver.Driver
	log *statementLog
}

func (c countingConnector) Connect(context.Context) (driver.Conn, error) {
	conn, err := c.drv.Open(c.dsn)
	if err != nil {
		return nil, err
	}
	return countingConn{Conn: conn, log: c.log}, nil
}

func (c countingConnector) Driver() driver.Driver { return c.drv }

// countingConn forwards to the SQLite connection, logging each statement.
type countingConn struct {
	driver.Conn
	log *statementLog
}

func (c countingConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	return c.Conn.(driver.ConnBeginTx).BeginTx(ctx, opts)
}

func (c countingConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	c.log.add(query)
	return c.Conn.(driver.ConnPrepareContext).PrepareContext(ctx, query)
}

func (c countingConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	c.log.add(query)
	return c.Conn.(driver.QueryerContext).QueryContext(ctx, query, args)
}

func (c countingConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	c.log.add(query)
	return c.Conn.(driver.ExecerContext).ExecContext(ctx, query, args)
}

func (c countingConn) ResetSession(ctx context.Context) error {
	if r, ok := c.Conn.(driver.SessionResetter); ok {
		return r.ResetSession(ctx)
	}
	return nil
}

func (c countingConn) IsValid() bool {
	if v, ok := c.Conn.(driver.Validator); ok {
		return v.IsValid()
	}
	return true
}

// TestListReadQueryCountIsConstant pins AC-7: the task list and the queue
// read their summaries, pipelines, totals and gates in as many store
// statements over a few tasks of two pinned declarations as over 40 more,
// each pinning its own revision, in every state. A task list never reads a
// result schema: the pipeline needs only the declaration's stages and edges.
func TestListReadQueryCountIsConstant(t *testing.T) {
	f := pipelineFixture(t)
	f.population(t, 20, 10, false)
	// The one active run stays: the queue loads the task owning it either way.
	f.retrying(t, 19)
	db, statements := countingReader(t, f)
	h := api.NewReadHandlerWith(db, f.cfg, api.ReadDeps{Now: at(minute), Host: hostFacts, Roles: suiteRoles()})
	paths := []struct{ path, schema string }{
		{"/v1/tasks?limit=500", schemaTaskList},
		{"/v1/tasks?state=done", schemaTaskList},
		{"/v1/tasks?state=blocked", schemaTaskList},
		{"/v1/queue", schemaQueue},
	}
	count := func() map[string]int {
		out := map[string]int{}
		for _, p := range paths {
			statements.take()
			read(t, h, p.path, p.schema)
			ran := statements.take()
			out[p.path] = len(ran)
			if !strings.HasPrefix(p.path, "/v1/tasks") {
				continue
			}
			for _, q := range ran {
				if strings.Contains(q, "result_schemas") {
					t.Errorf("GET %s read result schemas: %s", p.path, q)
					break
				}
			}
		}
		return out
	}
	count() // The pool's first connection opens outside the measured reads.
	few := count()
	f.population(t, 100, 40, true)
	many := count()

	want(t, len(summaries(t, read(t, h, "/v1/tasks?limit=500", schemaTaskList))), 51)
	want(t, len(list(t, read(t, h, "/v1/queue", schemaQueue)["tasks"])), 10)
	for _, p := range paths {
		if few[p.path] == 0 {
			t.Fatalf("GET %s ran no counted statement; the counter does not see the reads", p.path)
		}
		if few[p.path] != many[p.path] {
			t.Errorf("GET %s ran %d store statements over 11 tasks on 2 pins and %d over 51 on 42", p.path, few[p.path], many[p.path])
		}
	}
}

// retiredPin pins a research declaration written under a retired work-type
// contract, as tasks submitted before the current one keep, and returns it.
func (f *fixture) retiredPin(t *testing.T) contract.WorkTypeRef {
	t.Helper()
	var decl object
	must(t, json.Unmarshal([]byte(encoded(t, f.types["research"].Decl)), &decl))
	decl["schema"], decl["version"] = "faro.work-type.v1", 4
	raw := encoded(t, decl)
	ref := contract.WorkTypeRef{Name: "research", Version: 4, SHA256: digest(raw)}
	write(t, f.db, "INSERT INTO work_types VALUES(?,?,?,?,?)", ref.SHA256, ref.Name, ref.Version, raw, id(1))
	return ref
}

// TestTaskPageNeverReadsBeyondItsLimit pins AC-8: a task list page is built
// from its own rows only. The older task just past the limit, which only
// shows that another page exists, cannot refuse the page: neither a usage
// sum no 32-character literal can write nor a pin the current work-type
// contract no longer decodes. The page beyond still refuses the unwritable
// sum.
func TestTaskPageNeverReadsBeyondItsLimit(t *testing.T) {
	ok := stage{id: "execute", kind: "execute", attempt: 1, state: "succeeded", runningS: 5, invs: costs("0.5")}
	for _, c := range []struct {
		name  string
		older func(*testing.T, *fixture)
		// refusedAlone: the older task's own page is refused internal.
		refusedAlone bool
	}{
		{"unwritable usage sum", func(t *testing.T, f *fixture) {
			f.seedTask(t, 10, "research", "running",
				stage{id: "execute", kind: "execute", attempt: 1, state: "succeeded", runningS: 5, invs: costs("1e999999999", "0.1")})
		}, true},
		{"retired declaration", func(t *testing.T, f *fixture) {
			f.task(t, f.db, 10, "running", "", "p2", nil, f.retiredPin(t))
		}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := pipelineFixture(t)
			c.older(t, f)
			newer := f.seedTask(t, 20, "research", "running", ok)
			h := f.reads(at(minute))

			page := read(t, h, "/v1/tasks?limit=1", schemaTaskList)
			want(t, len(summaries(t, page)), 1)
			wantCost(t, item(t, page, newer)["usage"].(object)["cost_usd"], "0.5")
			seq := scalar[int](t, f.peer, "SELECT seq FROM tasks WHERE id=?", newer)
			want(t, integer(t, page["next_before_seq"]), seq)
			if c.refusedAlone {
				refuse(t, h, "/v1/tasks?limit=1&before_seq="+strconv.Itoa(seq), "Bearer "+token, http.StatusInternalServerError, "internal")
			}
		})
	}
}

// TestReadAnswersValidateAgainstApiRead pins AC-7: the task list in every
// state, the queue and every task detail over tasks of both shipped work
// types in every state, gates with and without a run included, decode
// strictly as api-read.v1.
func TestReadAnswersValidateAgainstApiRead(t *testing.T) {
	f := pipelineFixture(t)
	f.population(t, 20, 10, false)
	f.retrying(t, 19)
	f.seedTask(t, 18, "dev.repo-lite", "running")
	f.openGate(t, 18, "decision", 0, nil)
	h := f.reads(at(minute))

	page := read(t, h, "/v1/tasks?limit=500", schemaTaskList)
	want(t, len(summaries(t, page)), 12)
	for _, state := range []string{"queued", "running", "blocked", "done", "cancelled"} {
		for _, s := range summaries(t, read(t, h, "/v1/tasks?state="+state, schemaTaskList)) {
			want(t, s["state"], any(state))
		}
	}
	queue := read(t, h, "/v1/queue", schemaQueue)
	want(t, len(list(t, queue["tasks"])), 2)
	for _, s := range summaries(t, page) {
		read(t, h, "/v1/tasks/"+s["id"].(string), schemaTask)
	}
}
