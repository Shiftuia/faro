package step12_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// readPaths lists every read route with the schema its 200 body decodes as.
func readPaths(task, run contract.UUID) []struct{ path, schema string } {
	return []struct{ path, schema string }{
		{"/v1/tasks", schemaTaskList},
		{"/v1/tasks/" + string(task), schemaTask},
		{"/v1/stage-runs/" + string(run), schemaStageRun},
		{"/v1/queue", schemaQueue},
		{"/v1/events", schemaEvents},
		{"/v1/insights/cost?from=2026-11-26T00:00:00Z&to=2026-11-27T00:00:00Z", schemaInsight},
		{"/v1/insights/time?from=2026-11-26T00:00:00Z&to=2026-11-27T00:00:00Z", schemaInsight},
		{"/v1/insights/failure_rate?from=2026-11-26T00:00:00Z&to=2026-11-27T00:00:00Z", schemaInsight},
		{"/v1/health", schemaHealth},
	}
}

// TestReadAuthAndSchemas pins AC-1: every read route needs a known bearer
// token whose client may read, except health; every 200 body decodes against
// its schema; and no read writes (the pool under the handler is query-only).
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
		t.Run(p.path, func(t *testing.T) {
			read(t, h, p.path, p.schema)
			if strings.HasPrefix(p.path, "/v1/health") {
				// Health is for probes: no credential is needed or checked.
				for _, authorization := range []string{"", "Bearer nonsense", "Bearer write-only", "Basic abc"} {
					w := getAs(t, h, p.path, authorization)
					want(t, w.Code, http.StatusOK)
				}
				return
			}
			for _, authorization := range []string{"", "Bearer", "Bearer ", "Bearer nonsense", "bearer " + token, "Basic " + token, token} {
				refuse(t, h, p.path, authorization, http.StatusUnauthorized, "unauthenticated")
			}
			refuse(t, h, p.path, "Bearer write-only", http.StatusForbidden, "forbidden")
		})
	}
	want(t, total(t, f, "events"), events)
}

// TestReadUnknownEntities pins AC-1: an id that names nothing is a typed 404
// whether or not it is well formed, and a bad insight name is not found.
func TestReadUnknownEntities(t *testing.T) {
	f := setup(t)
	h := f.reads(at(minute))
	bearer := "Bearer " + token
	for _, p := range []struct{ path, code string }{
		{"/v1/stage-runs/" + id(999), "not_found"},
		{"/v1/stage-runs/not-a-uuid", "not_found"},
		{"/v1/tasks/" + id(999), "unknown_task"},
		{"/v1/insights/latency?from=2026-11-26T00:00:00Z&to=2026-11-27T00:00:00Z", "not_found"},
	} {
		refuse(t, h, p.path, bearer, http.StatusNotFound, p.code)
	}
}
