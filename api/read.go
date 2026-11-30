package api

import (
	"database/sql"
	"net/http"
	"slices"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/engine"
)

// readTimeLayout is the wire form of the time a read is evaluated at.
const readTimeLayout = "2006-01-02T15:04:05.000000000Z"

// NewReadHandler serves the task detail read. A caller is the configured client
// whose token digest matches its bearer token, with the read permission. Waits
// and aging are evaluated at the time of the request.
func NewReadHandler(db *sql.DB, cfg contract.Config) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/tasks/{id}", func(w http.ResponseWriter, r *http.Request) {
		client, ok := authenticate(cfg.Clients, r.Header.Get("Authorization"))
		if !ok {
			fail(w, r, &engine.Refusal{Code: contract.ErrorCodeUnauthenticated, Detail: "a known bearer token is required"})
			return
		}
		if !slices.Contains(client.May, contract.ConfigClientsElemMayElemRead) {
			fail(w, r, &engine.Refusal{Code: contract.ErrorCodeForbidden, Detail: "the client lacks read"})
			return
		}
		// An id of no task, well formed or not, is simply unknown.
		id := contract.UUID(r.PathValue("id"))
		now := contract.Timestamp(time.Now().UTC().Format(readTimeLayout))
		detail, found, err := engine.TaskDetail(r.Context(), db, cfg, now, id)
		if err != nil {
			fail(w, r, err)
			return
		}
		if !found {
			fail(w, r, &engine.Refusal{Code: contract.ErrorCodeUnknownTask, Detail: "unknown task"})
			return
		}
		respond(w, r, http.StatusOK, detail)
	})
	return mux
}
