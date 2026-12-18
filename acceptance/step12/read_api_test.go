package step12_test

import (
	"database/sql"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
	"gopkg.in/yaml.v3"
	"modernc.org/sqlite"
)

// readOperation is one GET operation of contracts/api.v1.yaml: its path with every {parameter} replaced by a
// well-formed id, and whether it declares no security (security: []).
type readOperation struct {
	path string
	open bool
}

// readOperations are every GET operation contracts/api.v1.yaml declares, so a read route added there is held to the
// bearer rule without a list kept here.
func readOperations(t *testing.T) []readOperation {
	t.Helper()
	var doc struct {
		Paths map[string]map[string]any `yaml:"paths"`
	}
	must(t, yaml.Unmarshal(shipped.Read(t, "contracts/api.v1.yaml"), &doc))
	var out []readOperation
	for template, methods := range doc.Paths {
		op, ok := methods["get"].(map[string]any)
		if !ok {
			continue
		}
		security, declared := op["security"].([]any)
		var segments []string
		for segment := range strings.SplitSeq(template, "/") {
			if strings.HasPrefix(segment, "{") && strings.HasSuffix(segment, "}") {
				segment = id(999)
			}
			segments = append(segments, segment)
		}
		out = append(out, readOperation{strings.Join(segments, "/"), declared && len(security) == 0})
	}
	if len(out) == 0 {
		t.Fatal("contracts/api.v1.yaml declares no GET operation")
	}
	return out
}

// readPaths lists the read routes this suite seeds an answer for, with the schema its 200 body decodes as.
func readPaths(task, run contract.UUID) []struct{ path, schema string } {
	return []struct{ path, schema string }{
		{"/v1/tasks", schemaTaskList},
		{"/v1/tasks/" + string(task), schemaTask},
		{"/v1/stage-runs/" + string(run), schemaStageRun},
		{"/v1/queue", schemaQueue},
		{"/v1/quota", schemaQuota},
		{"/v1/nodes", schemaNodes},
		{"/v1/events", schemaEvents},
		{"/v1/insights/usage?from=2026-11-26T00:00:00Z&to=2026-11-27T00:00:00Z", schemaInsight},
		{"/v1/insights/usage?from=2026-11-26T00:00:00Z&to=2026-11-27T00:00:00Z&group_by=billing,model", schemaInsight},
		{"/v1/insights/time?from=2026-11-26T00:00:00Z&to=2026-11-27T00:00:00Z", schemaInsight},
		{"/v1/insights/failure_rate?from=2026-11-26T00:00:00Z&to=2026-11-27T00:00:00Z", schemaInsight},
		{"/v1/insights/models?from=2026-11-26T00:00:00Z&to=2026-11-27T00:00:00Z", schemaInsight},
		{"/v1/health", schemaHealth},
	}
}

// TestQueueSnapshotAcrossPeerCommit pins AC-1: a commit between
// SELECTs becomes visible together in the next request.
// INV-10
func TestQueueSnapshotAcrossPeerCommit(t *testing.T) {
	f := setup(t)
	f.task(t, f.db, 10, "queued", "", "p2", nil, f.decl.Ref)
	operatorSwitch(t, f.db, 50, "pause", 1, epoch, nil)
	h := f.reads(at(minute))
	before := read(t, h, "/v1/queue", schemaQueue)

	tx, err := f.peer.BeginTx(t.Context(), nil)
	must(t, err)
	defer func() { _ = tx.Rollback() }()
	f.task(t, tx, 11, "queued", "", "p1", nil, f.decl.Ref)
	operatorSwitch(t, tx, 51, "pause", 0, minute, nil)

	var selects atomic.Int32
	var committed bool
	var commitErr error
	atSelect := func(action sqlite.AuthorizerActionCode, _, _, _, _ string) sqlite.AuthorizerReturnCode {
		// SQLite authorizes a SELECT as it prepares it. The first query is
		// consumed before the second is prepared, so the snapshot is open.
		if action == sqlite.AuthSelect && selects.Add(1) == 2 {
			commitErr = tx.Commit()
			committed = true
		}
		return sqlite.AuthorizerOK
	}
	watchQueueSelects(t, f.reader, atSelect)
	during := read(t, h, "/v1/queue", schemaQueue)
	want(t, committed, true)
	must(t, commitErr)
	want(t, encoded(t, during), encoded(t, before))

	after := read(t, h, "/v1/queue", schemaQueue)
	tasks := list(t, after["tasks"])
	want(t, len(tasks), 2)
	for i, n := range []int{11, 10} {
		row := tasks[i].(object)
		want(t, row["task"].(object)["id"], any(id(n)))
		want(t, encoded(t, row["waits"]), "[]")
	}
}

func watchQueueSelects(t *testing.T, db *sql.DB, watch func(sqlite.AuthorizerActionCode, string, string, string, string) sqlite.AuthorizerReturnCode) {
	t.Helper()
	// Allow a query that escapes the transaction to execute on a second
	// connection so its view of the newer rows can reach the assertion.
	db.SetMaxOpenConns(2)
	for range 2 {
		conn, err := db.Conn(t.Context())
		must(t, err)
		defer func() { _ = conn.Close() }()
		must(t, conn.Raw(func(raw any) error {
			return raw.(sqlite.AuthorizerRegisterer).RegisterAuthorizer(watch)
		}))
	}
}

// TestReadAuthAndSchemas pins AC-1: every read route of the contract needs a
// known bearer token whose client may read, except one declaring no security
// (health); every 200 body decodes against its schema; and no read writes (the
// pool under the handler is query-only).
// INV-9
func TestReadAuthAndSchemas(t *testing.T) {
	f := setup(t)
	noRead := f.cfg.Clients[0]
	noRead.Name, noRead.TokenSHA256 = "writer", digest("write-only")
	noRead.May = []contract.ConfigClientsElemMayElem{"submit", "control"}
	f.cfg.Clients = append(f.cfg.Clients, noRead)
	f.finished(t, 10, "execute", "failed", "transient", 30, epoch, costs("0.5")...)
	h := f.reads(at(minute))
	events := total(t, f, "events")

	for _, p := range readPaths(contract.UUID(id(10)), contract.UUID(id(100))) {
		t.Run(p.path, func(t *testing.T) { read(t, h, p.path, p.schema) })
	}
	for _, op := range readOperations(t) {
		t.Run("auth "+op.path, func(t *testing.T) {
			if op.open {
				// Health is for probes: no credential is needed or checked.
				for _, authorization := range []string{"", "Bearer nonsense", "Bearer write-only", "Basic abc"} {
					w := getAs(t, h, op.path, authorization)
					want(t, w.Code, http.StatusOK)
				}
				return
			}
			for _, authorization := range []string{"", "Bearer", "Bearer ", "Bearer nonsense", "bearer " + token, "Basic " + token, token} {
				refuse(t, h, op.path, authorization, http.StatusUnauthorized, "unauthenticated")
			}
			refuse(t, h, op.path, "Bearer write-only", http.StatusForbidden, "forbidden")
		})
	}
	want(t, total(t, f, "events"), events)
}

// TestReadUnknownEntities pins AC-1: an id that names nothing is a typed 404
// whether or not it is well formed, and a bad insight name, the retired cost
// insight included, is not found (AC-3).
func TestReadUnknownEntities(t *testing.T) {
	f := setup(t)
	h := f.reads(at(minute))
	bearer := "Bearer " + token
	for _, p := range []struct{ path, code string }{
		{"/v1/stage-runs/" + id(999), "not_found"},
		{"/v1/stage-runs/not-a-uuid", "not_found"},
		{"/v1/tasks/" + id(999), "unknown_task"},
		{"/v1/insights/latency?from=2026-11-26T00:00:00Z&to=2026-11-27T00:00:00Z", "not_found"},
		// The cost insight is gone; usage replaced it.
		{"/v1/insights/cost?from=2026-11-26T00:00:00Z&to=2026-11-27T00:00:00Z", "not_found"},
	} {
		refuse(t, h, p.path, bearer, http.StatusNotFound, p.code)
	}
}
