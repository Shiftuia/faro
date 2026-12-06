package backlog_test

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worktype"
)

// summaryOf reads one task's summary from the list, archived ones included.
func summaryOf(t *testing.T, h http.Handler, task string) object {
	t.Helper()
	for _, s := range items(t, read(t, h, "/v1/tasks?archived=true&limit=500", schemaTaskList)) {
		if s["id"] == task {
			return s
		}
	}
	t.Fatalf("task %s is not listed", task)
	return nil
}

// TestLabelsAtIntakeAndEdited pins AC-1: the labels a spec carries are the
// task's labels, listed in ascending order in its summary and its detail;
// `task.labelled` adds and removes them in any state, a cancelled task
// included, recording the edit; adding a label it has or removing one it
// lacks changes nothing.
func TestLabelsAtIntakeAndEdited(t *testing.T) {
	f := setup(t)
	h := f.writes(f.engine(at(epoch)))
	reads := f.reads(at(minute))
	task := intake(t, h, spec(t, "labelled", func(s object) {
		held(s)
		s["labels"] = []string{"project:faro", "b1", "later"}
	}))
	want(t, encoded(t, strs(summaryOf(t, reads, task)["labels"])), encoded(t, []string{"b1", "later", "project:faro"}))
	detail := read(t, reads, "/v1/tasks/"+task, schemaTask)["task"].(object)
	want(t, encoded(t, strs(detail["labels"])), encoded(t, []string{"b1", "later", "project:faro"}))

	accepted(t, h, "/v1/tasks/"+task+"/labels", labelsBody("edit-1", []string{"area:ui", "b1"}, []string{"later", "never-had"}))
	want(t, encoded(t, strs(summaryOf(t, reads, task)["labels"])), encoded(t, []string{"area:ui", "b1", "project:faro"}))
	var edit struct{ Add, Remove []string }
	must(t, json.Unmarshal([]byte(scalar[string](t, f.peer,
		"SELECT payload_json FROM events WHERE kind='task.labelled' AND task_id=?", task)), &edit))
	want(t, encoded(t, edit.Add), encoded(t, []string{"area:ui", "b1"}))
	want(t, encoded(t, edit.Remove), encoded(t, []string{"later", "never-had"}))

	plain := intake(t, h, spec(t, "unlabelled", nil))
	want(t, encoded(t, strs(summaryOf(t, reads, plain)["labels"])), "[]")
	accepted(t, h, "/v1/tasks/"+plain+"/cancel", cancelBody("cancel-unlabelled"))
	accepted(t, h, "/v1/tasks/"+plain+"/labels", labelsBody("edit-closed", []string{"wontfix"}, []string{}))
	want(t, encoded(t, strs(summaryOf(t, reads, plain)["labels"])), encoded(t, []string{"wontfix"}))
}

// TestLabelRefusals pins AC-1: an edit naming no label, one naming a label
// in both lists, or a label breaking the key rule is schema_invalid, as is a
// spec carrying such a label; an unknown task is unknown_task; nothing changes.
func TestLabelRefusals(t *testing.T) {
	f := setup(t)
	h := f.writes(f.engine(at(epoch)))
	task := intake(t, h, spec(t, "label-refusals", func(s object) { s["labels"] = []string{"keep"} }))
	for name, body := range map[string]object{
		"empty edit":   labelsBody("bad-1", []string{}, []string{}),
		"both lists":   labelsBody("bad-2", []string{"x"}, []string{"x"}),
		"space":        labelsBody("bad-3", []string{"two words"}, []string{}),
		"control byte": labelsBody("bad-4", []string{"tab\there"}, []string{}),
	} {
		refused(t, send(t, h, http.MethodPost, "/v1/tasks/"+task+"/labels", token, body), name, http.StatusUnprocessableEntity, "schema_invalid")
	}
	refused(t, send(t, h, http.MethodPost, "/v1/tasks/"+id(999)+"/labels", token, labelsBody("bad-5", []string{"x"}, []string{})),
		"labels of an unknown task", http.StatusNotFound, "unknown_task")
	w := send(t, h, http.MethodPost, "/v1/tasks", token, spec(t, "bad-intake", func(s object) { s["labels"] = []string{"no spaces"} }))
	refused(t, w, "a spec with a bad label", http.StatusUnprocessableEntity, "schema_invalid")
	want(t, encoded(t, strs(summaryOf(t, f.reads(at(minute)), task)["labels"])), encoded(t, []string{"keep"}))
}

// TestPriorityEditableOnlyInBacklog pins AC-1: `task.priority_set` changes a
// backlog task's class, which its summary reads; once released, or in any
// other state, it is invalid_transition.
func TestPriorityEditableOnlyInBacklog(t *testing.T) {
	f := setup(t)
	h := f.writes(f.engine(at(epoch)))
	reads := f.reads(at(minute))
	task := intake(t, h, spec(t, "prioritized", func(s object) { held(s); s["priority_class"] = "p3" }))
	accepted(t, h, "/v1/tasks/"+task+"/priority", priorityBody("to-p1", "p1"))
	want(t, summaryOf(t, reads, task)["priority_class"], any("p1"))
	want(t, scalar[int](t, f.peer, "SELECT count(*) FROM events WHERE kind='task.priority_set' AND task_id=?", task), 1)

	accepted(t, h, "/v1/tasks/"+task+"/release", releaseBody("release-prioritized"))
	refused(t, send(t, h, http.MethodPost, "/v1/tasks/"+task+"/priority", token, priorityBody("to-p2", "p2")),
		"priority of a queued task", http.StatusConflict, "invalid_transition")
	want(t, summaryOf(t, reads, task)["priority_class"], any("p1"))
	refused(t, send(t, h, http.MethodPost, "/v1/tasks/"+task+"/priority", token, priorityBody("to-p9", "p9")),
		"an unknown class", http.StatusUnprocessableEntity, "schema_invalid")
}

// TestArchiveHidesATerminalTask pins AC-1: archiving a cancelled task sets
// its archived_at to the archive's time; lists hide it unless archived=true,
// while its own read still serves it. Archiving it again, or a task that is
// not done or cancelled, is invalid_transition; an unknown task is unknown_task.
func TestArchiveHidesATerminalTask(t *testing.T) {
	f := setup(t)
	h := f.writes(f.engine(at(epoch)))
	gone := intake(t, h, spec(t, "to-archive", nil))
	accepted(t, h, "/v1/tasks/"+gone+"/cancel", cancelBody("cancel-to-archive"))
	backlog := intake(t, h, spec(t, "still-held", held))
	queued := intake(t, h, spec(t, "still-queued", nil))

	archivedAt := instant(epoch).Add(time.Hour)
	later := f.writes(f.engine(func() time.Time { return archivedAt }))
	accepted(t, later, "/v1/tasks/"+gone+"/archive", archiveBody("archive-1"))
	reads := f.reads(at(plus(2 * time.Hour)))
	listed := ids(t, read(t, reads, "/v1/tasks", schemaTaskList))
	if contains(listed, gone) || !contains(listed, backlog) || !contains(listed, queued) {
		t.Fatalf("default list %v: want the archived task hidden and the others shown", listed)
	}
	want(t, stamp(t, summaryOf(t, reads, gone)["archived_at"]).Equal(archivedAt), true)
	want(t, summaryOf(t, reads, backlog)["archived_at"], nil)
	detail := read(t, reads, "/v1/tasks/"+gone, schemaTask)["task"].(object)
	want(t, stamp(t, detail["archived_at"]).Equal(archivedAt), true)

	for name, task := range map[string]string{"again": gone, "backlog": backlog, "queued": queued} {
		refused(t, send(t, later, http.MethodPost, "/v1/tasks/"+task+"/archive", token, archiveBody("archive-"+name)),
			"archive "+name, http.StatusConflict, "invalid_transition")
	}
	refused(t, send(t, later, http.MethodPost, "/v1/tasks/"+id(999)+"/archive", token, archiveBody("archive-unknown")),
		"archive an unknown task", http.StatusNotFound, "unknown_task")
}

// TestTerminalTasksArchiveAfterThirtyDays pins AC-1's auto-archive: by the
// time the engine has scheduled at a clock 30 days or more past a terminal
// task's closed_at, lists read at that clock hide it and archived=true shows
// it with archived_at set; a task closed 29 days before, and a task still
// open since the start, stay listed and unarchived.
func TestTerminalTasksArchiveAfterThirtyDays(t *testing.T) {
	f := setup(t)
	h := f.writes(f.engine(at(epoch)))
	old := intake(t, h, spec(t, "closed-long-ago", nil))
	accepted(t, h, "/v1/tasks/"+old+"/cancel", cancelBody("cancel-old"))
	open := intake(t, h, spec(t, "open-since-start", held))
	recent := intake(t, f.writes(f.engine(at(plus(2*day)))), spec(t, "closed-recently", nil))
	accepted(t, f.writes(f.engine(at(plus(2*day)))), "/v1/tasks/"+recent+"/cancel", cancelBody("cancel-recent"))

	now := plus(31 * day)
	must(t, f.engine(at(now)).Schedule(t.Context()))
	reads := f.reads(at(now))
	listed := ids(t, read(t, reads, "/v1/tasks", schemaTaskList))
	if contains(listed, old) || !contains(listed, recent) || !contains(listed, open) {
		t.Fatalf("default list %v at day 31: want the task closed on day 0 hidden, the others shown", listed)
	}
	if summaryOf(t, reads, old)["archived_at"] == nil {
		t.Fatal("a task closed 31 days ago reads archived_at null")
	}
	want(t, summaryOf(t, reads, recent)["archived_at"], nil)
	want(t, summaryOf(t, reads, open)["archived_at"], nil)
}

// TestAutoArchiveOfAnOldPinKeepsScheduling pins AC-1's auto-archive for a
// task pinned to a declaration an earlier release stored, one today's schema
// no longer decodes: the scheduling pass archives it and still claims the
// queued task beside it.
func TestAutoArchiveOfAnOldPinKeepsScheduling(t *testing.T) {
	f := setup(t)
	current := f.types["research"]
	var decl object
	must(t, json.Unmarshal([]byte(encoded(t, current.Decl)), &decl))
	decl["version"] = current.Ref.Version + 1
	delete(decl, "intake")
	raw := encoded(t, decl)
	old := contract.WorkTypeRef{Name: "research", Version: current.Ref.Version + 1, SHA256: digest(raw)}
	write(t, f.db, "INSERT INTO work_types VALUES(?,?,?,?,?)", old.SHA256, old.Name, old.Version, raw, id(1))
	f.types["research"] = worktype.Declaration{Ref: old}
	f.seed(t, f.db, row{n: 40, state: "cancelled"})
	f.types["research"] = current

	e := f.engine(at(plus(31 * day)))
	queued := intake(t, f.writes(e), spec(t, "claimed-beside-the-archive", nil))
	must(t, e.Schedule(t.Context()))
	want(t, scalar[bool](t, f.peer, "SELECT archived_at IS NOT NULL FROM tasks WHERE id=?", id(40)), true)
	want(t, f.stateOf(t, queued), "running")
}

// TestEditsOfAnUnknownTaskReplayUnknownTask pins AC-1: a labels or priority
// edit aimed at no task is unknown_task, and so is an identical retry under
// its key; the same key with other labels or another class conflicts.
func TestEditsOfAnUnknownTaskReplayUnknownTask(t *testing.T) {
	f := setup(t)
	h := f.writes(f.engine(at(epoch)))
	for _, c := range []struct {
		path        string
		body, other object
	}{
		{"labels", labelsBody("ghost-labels", []string{"x"}, []string{"y"}), labelsBody("ghost-labels", []string{"z"}, []string{})},
		{"priority", priorityBody("ghost-priority", "p1"), priorityBody("ghost-priority", "p3")},
	} {
		path := "/v1/tasks/" + id(999) + "/" + c.path
		refused(t, send(t, h, http.MethodPost, path, token, c.body), c.path+" of an unknown task", http.StatusNotFound, "unknown_task")
		refused(t, send(t, h, http.MethodPost, path, token, c.body), "the identical retry", http.StatusNotFound, "unknown_task")
		refused(t, send(t, h, http.MethodPost, path, token, c.other), "another edit under the key", http.StatusConflict,
			"idempotency_conflict")
	}
}
