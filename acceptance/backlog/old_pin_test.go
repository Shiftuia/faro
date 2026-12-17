package backlog_test

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worktype"
)

// pinInvalid stores a research declaration that decodes but no longer builds a
// stage graph (execute has no edge for its blocked outcome, as old pins lacked
// later outcomes), seeds rows on it and puts the current pin back. It returns
// the invalid pin.
func (f *fixture) pinInvalid(t *testing.T, rows ...row) contract.WorkTypeRef {
	t.Helper()
	current := f.types["research"]
	var decl object
	must(t, json.Unmarshal([]byte(encoded(t, current.Decl)), &decl))
	decl["version"] = current.Ref.Version + 1
	var edges []any
	for _, e := range decl["edges"].([]any) {
		if e.(object)["on"] != "blocked" {
			edges = append(edges, e)
		}
	}
	decl["edges"] = edges
	raw := encoded(t, decl)
	old := contract.WorkTypeRef{Name: "research", Version: current.Ref.Version + 1, SHA256: digest(raw)}
	write(t, f.db, "INSERT INTO work_types VALUES(?,?,?,?,?)", old.SHA256, old.Name, old.Version, raw, id(1))
	f.types["research"] = worktype.Declaration{Ref: old}
	for _, r := range rows {
		f.seed(t, f.db, r)
	}
	f.types["research"] = current
	return old
}

// TestANeverStartedTaskOnAnInvalidPinCancelsAndArchives pins AC-1 and AC-2: a
// backlog and a queued task pinned to a declaration that no longer builds a
// graph cancel at once (no run, no job), and the cancelled task archives.
func TestANeverStartedTaskOnAnInvalidPinCancelsAndArchives(t *testing.T) {
	f := setup(t)
	f.pinInvalid(t, row{n: 40, state: "backlog"}, row{n: 41, state: "queued"})
	h := f.writes(f.engine(at(epoch)))
	for _, c := range []struct {
		n    int
		from string
	}{{40, "backlog"}, {41, "queued"}} {
		n, from := c.n, c.from
		accepted(t, h, "/v1/tasks/"+id(n)+"/cancel", cancelBody("cancel-old-pin-"+from))
		want(t, f.stateOf(t, id(n)), "cancelled")
		changes := f.changes(t, id(n))
		want(t, changes[len(changes)-1], from+">cancelled:cancelled")
		want(t, scalar[int](t, f.peer, "SELECT count(*) FROM stage_runs WHERE task_id=?", id(n)), 0)
		want(t, scalar[int](t, f.peer, "SELECT count(*) FROM outbox WHERE task_id=? AND kind IN ('start_job','stop_job')", id(n)), 0)
	}
	again := post(t, h, "/v1/tasks/"+id(40)+"/cancel", cancelBody("cancel-old-pin-backlog"), http.StatusOK)
	want(t, again["replayed"], any(true))

	accepted(t, h, "/v1/tasks/"+id(40)+"/archive", archiveBody("archive-old-pin"))
	want(t, scalar[bool](t, f.peer, "SELECT archived_at IS NOT NULL FROM tasks WHERE id=?", id(40)), true)
}

// TestAStartedTaskOnAnInvalidPinRefusesTyped pins AC-1 and AC-2: on a blocked
// task pinned to a declaration that no longer builds a graph, the gate answer
// that would start its stage again and its cancel are 409 work_type_unusable
// naming the pinned version, never 500; each stores nothing, its key included.
func TestAStartedTaskOnAnInvalidPinRefusesTyped(t *testing.T) {
	f := setup(t)
	old := f.pinInvalid(t, row{n: 43, state: "blocked"})
	h := f.writes(f.engine(at(epoch)))
	events := scalar[int](t, f.peer, "SELECT count(*) FROM events")
	for _, c := range []struct {
		what, path string
		body       object
	}{
		{"retry answer", "/v1/gates/" + id(43+300) + "/answer",
			with(key("answer-old-pin"), "faro.gate-answer.v1", object{"option": "retry"})},
		{"cancel", "/v1/tasks/" + id(43) + "/cancel", cancelBody("cancel-old-pin-blocked")},
	} {
		w := send(t, h, http.MethodPost, c.path, token, c.body)
		refused(t, w, c.what+" on an invalid pin", http.StatusConflict, "work_type_unusable")
		message := numbers(t, w.Body.Bytes()).(object)["message"].(string)
		for _, part := range []string{string(old.Name), strconv.Itoa(old.Version), string(old.SHA256)} {
			if !strings.Contains(message, part) {
				t.Errorf("%s: message %q does not name the pinned %s", c.what, message, part)
			}
		}
		refused(t, send(t, h, http.MethodPost, c.path, token, c.body), c.what+" retried", http.StatusConflict, "work_type_unusable")
	}
	want(t, scalar[int](t, f.peer, "SELECT count(*) FROM events"), events)
	want(t, f.stateOf(t, id(43)), "blocked")
	want(t, scalar[string](t, f.peer, "SELECT state FROM gates WHERE id=?", id(43+300)), "open")
}
