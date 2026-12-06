package step12_test

import (
	"encoding/json"
	"log/slog"
	"maps"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/ui"
	"github.com/Shiftuia/faro/worktype"
)

// storedPin pins research as an earlier release stored it: today's shipped
// declaration at version, after edit, under its own sha256.
func (f *fixture) storedPin(t *testing.T, version int, edit func(decl, stage object)) contract.WorkTypeRef {
	t.Helper()
	var decl object
	must(t, json.Unmarshal([]byte(encoded(t, f.types["research"].Decl)), &decl))
	decl["version"] = version
	edit(decl, decl["stages"].([]any)[0].(object))
	return f.pinStored(t, version, encoded(t, decl))
}

// pinStored stores raw as research's declaration at version, byte for byte.
func (f *fixture) pinStored(t *testing.T, version int, raw string) contract.WorkTypeRef {
	t.Helper()
	ref := contract.WorkTypeRef{Name: "research", Version: version, SHA256: digest(raw)}
	write(t, f.db, "INSERT INTO work_types VALUES(?,?,?,?,?)", ref.SHA256, ref.Name, ref.Version, raw, id(1))
	return ref
}

// pinAs makes ref the pin seedTask uses for key.
func (f *fixture) pinAs(key contract.Key, ref contract.WorkTypeRef) {
	f.types[key] = worktype.Declaration{Ref: ref}
}

// missingIntake drops intake, a member today's declaration must carry and no
// list read uses.
func missingIntake(decl, _ object) { delete(decl, "intake") }

// removedFields adds members an earlier release stored and today's
// declaration no longer declares (a stage's network went in v0.19.0).
func removedFields(decl, stage object) {
	decl["retired_top_level"] = true
	stage["network"] = "none"
}

// broken declarations no release ever stored: each lists the texts of which
// its reason must hold one, the member or the location of the one missing.
var broken = []struct {
	name  string
	names []string
	edit  func(decl, stage object)
}{
	{"stage without kind", []string{"kind", "stages/0"}, func(_, stage object) { delete(stage, "kind") }},
	{"unknown stage kind", []string{"kind"}, func(_, stage object) { stage["kind"] = "teleport" }},
	{"stages not a list", []string{"stages"}, func(decl, _ object) { decl["stages"] = "execute" }},
}

// delivered is research's two runs of a delivered task.
var delivered = []stage{
	{id: "execute", kind: "execute", attempt: 1, state: "succeeded"},
	{id: "deliver", kind: "deliver", attempt: 1, state: "succeeded"},
}

// queued is the queue entry's summary of task, nil when the queue does not
// list it.
func queued(t *testing.T, queue object, task contract.UUID) object {
	t.Helper()
	for _, e := range list(t, queue["tasks"]) {
		if s := e.(object)["task"].(object); s["id"] == string(task) {
			return s
		}
	}
	return nil
}

// available expects summary's pipeline read: no marker and nodes.
func available(t *testing.T, read string, summary object, nodes ...object) {
	t.Helper()
	if summary["pipeline_unavailable"] != nil {
		t.Fatalf("%s: pipeline_unavailable = %v, want null", read, summary["pipeline_unavailable"])
	}
	if got, expected := encoded(t, summary["pipeline"]), encoded(t, nodes); got != expected {
		t.Fatalf("%s pipeline\n got %s\nwant %s", read, got, expected)
	}
}

// unavailable expects doc's pipeline marked unavailable with a reason holding
// one of names, and empty, and returns the reason.
func unavailable(t *testing.T, read string, doc object, names []string) string {
	t.Helper()
	marker, ok := doc["pipeline_unavailable"].(object)
	if !ok {
		t.Fatalf("%s: pipeline_unavailable = %v, want the marker", read, doc["pipeline_unavailable"])
	}
	reason, _ := marker["reason"].(string)
	named := false
	for _, n := range names {
		named = named || strings.Contains(reason, n)
	}
	if !named {
		t.Fatalf("%s: reason %q names none of %q", read, reason, names)
	}
	if n := len(list(t, doc["pipeline"])); n != 0 {
		t.Fatalf("%s: an unavailable pipeline lists %d nodes, want none", read, n)
	}
	return reason
}

// marked expects markup to say "pipeline unavailable" with reason in a
// title, and to draw no circle.
func marked(t *testing.T, where, markup, reason string) {
	t.Helper()
	shows(t, visible(markup), "pipeline unavailable")
	found := false
	for _, title := range titles(markup) {
		found = found || strings.Contains(title, reason)
	}
	if !found {
		t.Errorf("%s: no title holds the reason %q:\n%s", where, reason, markup)
	}
	if states := nodeStates(markup); len(states) != 0 {
		t.Errorf("%s draws circles %q for an unavailable pipeline", where, states)
	}
}

// TestReadsServeTasksPinnedToOldDeclarations pins AC-1: a task pinned to a
// declaration lacking a member a later release made required, carrying one
// it removed, or written before work-type v2, is listed, queued, shown on
// the screen and read on its own with its whole pipeline. List reads decode
// only the members their pipeline uses.
func TestReadsServeTasksPinnedToOldDeclarations(t *testing.T) {
	for _, c := range []struct {
		name string
		pin  func(*testing.T, *fixture) contract.WorkTypeRef
	}{
		{"missing intake", func(t *testing.T, f *fixture) contract.WorkTypeRef {
			return f.storedPin(t, 1, missingIntake)
		}},
		{"intake without repos", func(t *testing.T, f *fixture) contract.WorkTypeRef {
			return f.storedPin(t, 5, func(decl, _ object) { delete(decl["intake"].(object), "repos") })
		}},
		{"missing intake, carrying removed fields", func(t *testing.T, f *fixture) contract.WorkTypeRef {
			return f.storedPin(t, 2, func(decl, stage object) { missingIntake(decl, stage); removedFields(decl, stage) })
		}},
		{"removed fields", func(t *testing.T, f *fixture) contract.WorkTypeRef {
			return f.storedPin(t, 3, removedFields)
		}},
		{"before work-type v2", func(t *testing.T, f *fixture) contract.WorkTypeRef {
			return f.pinStored(t, 4, string(file(t, filepath.Join("testdata", "research.v4.json"))))
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := pipelineFixture(t)
			f.pinAs("old", c.pin(t, f))
			done := f.seedTask(t, 10, "old", "running", delivered...)
			f.closeTask(t, 10, "done", "delivered", nil)
			waiting := f.seedTask(t, 11, "old", "queued")
			current := f.seedTask(t, 12, "research", "queued")
			h := f.reads(at(minute))
			fresh := []object{node("execute", "execute", "", 0, ""), node("deliver", "deliver", "", 0, "")}
			finished := []object{node("execute", "execute", "succeeded", 1, ""), node("deliver", "deliver", "succeeded", 1, "")}

			listed := read(t, h, "/v1/tasks", schemaTaskList)
			want(t, len(summaries(t, listed)), 3)
			for task, nodes := range map[contract.UUID][]object{done: finished, waiting: fresh, current: fresh} {
				available(t, "task list", item(t, listed, task), nodes...)
				detail := read(t, h, "/v1/tasks/"+string(task), schemaTask)
				available(t, "task detail", detail, nodes...)
			}

			q := read(t, h, "/v1/queue", schemaQueue)
			for _, task := range []contract.UUID{waiting, current} {
				s := queued(t, q, task)
				if s == nil {
					t.Fatalf("queue does not list queued task %s: %v", task, q["tasks"])
				}
				available(t, "queue", s, fresh...)
			}

			screen := ui.New(h)
			recent := byID(t, page(t, screen, "/ui/", http.StatusOK), "recent")
			row := rowWith(t, recent, taskLink(10))
			want(t, len(nodeStates(row)), 2)
			hides(t, visible(row), "pipeline unavailable")
			steps := byID(t, page(t, screen, "/ui/tasks/"+id(10), http.StatusOK), "pipeline")
			want(t, len(nodeStates(steps)), 2)
		})
	}
}

// TestUnreadableDeclarationMarksOnlyItsOwnRow pins AC-2: a declaration that
// does not decode even through the list read's projection marks its tasks'
// pipelines unavailable, with a reason naming the member, in the list, the
// queue, the task's own read and the screen; every other task reads whole.
func TestUnreadableDeclarationMarksOnlyItsOwnRow(t *testing.T) {
	for _, c := range broken {
		t.Run(c.name, func(t *testing.T) {
			f := pipelineFixture(t)
			f.pinAs("bad", f.storedPin(t, 1, c.edit))
			bad := f.seedTask(t, 10, "bad", "running", delivered...)
			f.closeTask(t, 10, "done", "delivered", nil)
			badQueued := f.seedTask(t, 11, "bad", "queued")
			good := f.seedTask(t, 12, "research", "running", delivered[0])
			goodDone := f.seedTask(t, 13, "research", "running", delivered...)
			f.closeTask(t, 13, "done", "delivered", nil)
			goodQueued := f.seedTask(t, 14, "research", "queued")
			h := f.reads(at(minute))

			listed := read(t, h, "/v1/tasks", schemaTaskList)
			want(t, len(summaries(t, listed)), 5)
			reason := unavailable(t, "task list", item(t, listed, bad), c.names)
			unavailable(t, "task list", item(t, listed, badQueued), c.names)
			s := item(t, listed, bad)
			want(t, s["state"], any("done"))
			want(t, s["outcome_code"], any("delivered"))
			available(t, "task list", item(t, listed, good),
				node("execute", "execute", "succeeded", 1, ""), node("deliver", "deliver", "", 0, ""))
			available(t, "task list", item(t, listed, goodDone),
				node("execute", "execute", "succeeded", 1, ""), node("deliver", "deliver", "succeeded", 1, ""))
			available(t, "task list", item(t, listed, goodQueued),
				node("execute", "execute", "", 0, ""), node("deliver", "deliver", "", 0, ""))

			q := read(t, h, "/v1/queue", schemaQueue)
			if s := queued(t, q, goodQueued); s == nil {
				t.Fatalf("queue lost its readable task: %v", q["tasks"])
			} else {
				available(t, "queue", s, node("execute", "execute", "", 0, ""), node("deliver", "deliver", "", 0, ""))
			}
			if s := queued(t, q, badQueued); s != nil {
				unavailable(t, "queue", s, c.names)
			}

			detail := read(t, h, "/v1/tasks/"+string(bad), schemaTask)
			unavailable(t, "task detail", detail, c.names)
			want(t, len(list(t, detail["stage_runs"])), 2)
			want(t, detail["task"].(object)["state"], any("done"))

			screen := ui.New(h)
			body := page(t, screen, "/ui/", http.StatusOK)
			recent := byID(t, body, "recent")
			marked(t, "Recent row", rowWith(t, recent, taskLink(10)), reason)
			want(t, len(nodeStates(rowWith(t, recent, taskLink(13)))), 2)
			want(t, len(nodeStates(laneWith(t, byID(t, body, "now"), taskLink(12)))), 2)
			marked(t, "task page", byID(t, page(t, screen, "/ui/tasks/"+id(10), http.StatusOK), "pipeline"), reason)
		})
	}
}

// TestUnreadableDeclarationIsLoggedOncePerSha pins AC-2: however many reads
// meet an unreadable declaration, through the list, the queue, the screen
// and the task's own read, one WARN or ERROR record names its sha256.
func TestUnreadableDeclarationIsLoggedOncePerSha(t *testing.T) {
	book := captureLogs(t)
	f := pipelineFixture(t)
	// Versions no other test pins, so the sha256s are this test's own.
	first := f.storedPin(t, 777, broken[0].edit)
	second := f.storedPin(t, 778, broken[1].edit)
	f.pinAs("first", first)
	f.pinAs("second", second)
	f.seedTask(t, 10, "first", "running", delivered...)
	f.closeTask(t, 10, "done", "delivered", nil)
	f.seedTask(t, 11, "first", "queued")
	f.seedTask(t, 12, "second", "running", delivered...)
	f.closeTask(t, 12, "done", "delivered", nil)
	f.seedTask(t, 13, "research", "queued")
	h := f.reads(at(minute))
	screen := ui.New(h)

	for range 2 {
		read(t, h, "/v1/tasks", schemaTaskList)
		read(t, h, "/v1/tasks?state=done", schemaTaskList)
		read(t, h, "/v1/queue", schemaQueue)
		read(t, h, "/v1/tasks/"+id(10), schemaTask)
		read(t, h, "/v1/tasks/"+id(12), schemaTask)
		page(t, screen, "/ui/", http.StatusOK)
		page(t, screen, "/ui/live", http.StatusOK)
		page(t, screen, "/ui/tasks/"+id(10), http.StatusOK)
	}
	for _, sha := range []contract.SHA256{first.SHA256, second.SHA256} {
		var named []string
		for _, e := range book.atLeast(slog.LevelWarn) {
			if strings.Contains(e, string(sha)) {
				named = append(named, e)
			}
		}
		if len(named) != 1 {
			t.Errorf("declaration %s logged %d times at WARN or above, want once:\n%s", sha, len(named), strings.Join(named, "\n"))
		}
	}
}

// TestWritePathsStayStrictForOldDeclarations pins AC-2: config load still
// refuses a declaration that lacks intake or carries a removed member, and
// intake still refuses a spec with a member its schema does not declare.
func TestWritePathsStayStrictForOldDeclarations(t *testing.T) {
	for name, edit := range map[string]func(decl, stage object){
		"missing intake": missingIntake,
		"removed fields": removedFields,
	} {
		var decl object
		must(t, json.Unmarshal(shipped.WorkType(t, "research"), &decl))
		edit(decl, decl["stages"].([]any)[0].(object))
		files := maps.Clone(shipped.AllWorkTypes(t))
		files["research.json"] = []byte(encoded(t, decl))
		if _, err := worktype.Load(shipped.WithSchemas(t, files)); err == nil {
			t.Errorf("config load accepted a declaration with %s", name)
		}
	}

	f := setup(t)
	spec := intake(t, "strict-1")
	spec["network"] = "none"
	reply := post(t, f.writes(f.engine(at(minute))), "/v1/tasks", spec, http.StatusUnprocessableEntity)
	want(t, reply["code"], any("schema_invalid"))
}
