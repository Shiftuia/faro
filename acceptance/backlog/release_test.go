package backlog_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
)

// TestIntakeWithReleaseFalseRecordsABacklogTask pins AC-1: a spec with
// release false is created in backlog (201, state backlog), recorded by a
// state change from nothing to backlog caused by the submit; the scheduler
// never claims it while a queued task beside it is claimed; a repeat of the
// same intake answers 200 with the same task still in backlog; a spec
// without release, or with release true, is queued as before.
func TestIntakeWithReleaseFalseRecordsABacklogTask(t *testing.T) {
	f := setup(t)
	e := f.engine(at(epoch))
	h := f.writes(e)
	body := spec(t, "held-1", held)
	reply := post(t, h, "/v1/tasks", body, http.StatusCreated)
	want(t, reply["state"], any("backlog"))
	backlog := reply["task_id"].(string)
	want(t, f.stateOf(t, backlog), "backlog")
	want(t, encoded(t, f.changes(t, backlog)), encoded(t, []string{"null>backlog:submitted"}))

	queued := intake(t, h, spec(t, "plain-1", nil))
	released := intake(t, h, spec(t, "plain-2", func(s object) { s["release"] = true }))
	want(t, f.stateOf(t, released), "queued")
	must(t, e.Schedule(t.Context()))
	want(t, f.stateOf(t, queued), "running")
	want(t, f.stateOf(t, backlog), "backlog")
	want(t, scalar[int](t, f.peer, "SELECT count(*) FROM stage_runs WHERE task_id=?", backlog), 0)

	again := post(t, h, "/v1/tasks", body, http.StatusOK)
	want(t, again["created"], any(false))
	want(t, again["task_id"], any(backlog))
	want(t, again["state"], any("backlog"))
}

// TestReleaseQueuesAtTheReleaseSeq pins AC-1: POST /v1/tasks/{id}/release
// moves a backlog task to queued in one input, task.released, whose seq
// becomes the task's enqueue position, so a task released after another was
// submitted queues behind it; the change reads backlog to queued, caused by
// the release. A repeat with the same key is replayed; releasing a task that
// is not in backlog is invalid_transition, an unknown task unknown_task.
func TestReleaseQueuesAtTheReleaseSeq(t *testing.T) {
	f := setup(t)
	h := f.writes(f.engine(at(epoch)))
	first := intake(t, h, spec(t, "order-a", nil))
	backlog := intake(t, h, spec(t, "order-b", held))
	last := intake(t, h, spec(t, "order-c", nil))

	reply := accepted(t, h, "/v1/tasks/"+backlog+"/release", releaseBody("release-b"))
	want(t, reply["replayed"], any(false))
	want(t, f.stateOf(t, backlog), "queued")
	releasedSeq := scalar[int](t, f.peer, "SELECT seq FROM events WHERE kind='task.released' AND task_id=?", backlog)
	want(t, json.Number(strconv.Itoa(releasedSeq)), reply["seq"].(json.Number))
	want(t, scalar[int](t, f.peer, "SELECT enqueue_seq FROM tasks WHERE id=?", backlog), releasedSeq)
	lastSeq := scalar[int](t, f.peer, "SELECT enqueue_seq FROM tasks WHERE id=?", last)
	if releasedSeq <= lastSeq {
		t.Fatalf("released task enqueued at %d, not behind the task submitted before the release (%d)", releasedSeq, lastSeq)
	}
	want(t, encoded(t, f.changes(t, backlog)), encoded(t, []string{"null>backlog:submitted", "backlog>queued:released"}))

	again := accepted(t, h, "/v1/tasks/"+backlog+"/release", releaseBody("release-b"))
	want(t, again["replayed"], any(true))
	want(t, scalar[int](t, f.peer, "SELECT count(*) FROM events WHERE kind='task.released'"), 1)

	refused(t, send(t, h, http.MethodPost, "/v1/tasks/"+backlog+"/release", token, releaseBody("release-b-twice")),
		"release a queued task", http.StatusConflict, "invalid_transition")
	refused(t, send(t, h, http.MethodPost, "/v1/tasks/"+first+"/release", token, releaseBody("release-a")),
		"release a task never held", http.StatusConflict, "invalid_transition")
	refused(t, send(t, h, http.MethodPost, "/v1/tasks/"+id(999)+"/release", token, releaseBody("release-unknown")),
		"release an unknown task", http.StatusNotFound, "unknown_task")
}

// TestReleaseRepinsTheCurrentDeclaration pins AC-1: a task held under
// research v1 and released after the config applied research v2 is queued
// on v2: the release records the new pin and the task reads it.
func TestReleaseRepinsTheCurrentDeclaration(t *testing.T) {
	f := setup(t)
	h := f.writes(f.engine(at(epoch)))
	task := intake(t, h, spec(t, "repin", held))
	old := f.types["research"].Ref
	want(t, scalar[string](t, f.peer, "SELECT work_type_sha256 FROM tasks WHERE id=?", task), string(old.SHA256))

	var decl object
	must(t, json.Unmarshal(shipped.WorkType(t, "research"), &decl))
	decl["version"] = old.Version + 1
	files := shipped.WorkTypes(t)
	files["research.json"] = []byte(encoded(t, decl))
	next := f.apply(t, 2, files)["research"].Ref
	if next.SHA256 == old.SHA256 {
		t.Fatal("the bumped declaration pins the same sha")
	}

	accepted(t, h, "/v1/tasks/"+task+"/release", releaseBody("repin-release"))
	want(t, scalar[string](t, f.peer, "SELECT work_type_sha256 FROM tasks WHERE id=?", task), string(next.SHA256))
	var payload contract.EventPayloadTaskReleased
	must(t, json.Unmarshal([]byte(scalar[string](t, f.peer,
		"SELECT payload_json FROM events WHERE kind='task.released' AND task_id=?", task)), &payload))
	want(t, payload.WorkType, next)
	pinned := read(t, f.reads(at(minute)), "/v1/tasks/"+task, schemaTask)["task"].(object)["work_type"].(object)
	want(t, pinned["sha256"], any(string(next.SHA256)))
	want(t, pinned["version"], any(json.Number(strconv.Itoa(next.Version))))
}

// TestReleaseRefusalKeepsTheTaskInBacklog pins AC-1: release checks the spec
// again against the current config as intake does; when the work type is
// gone, renamed (unknown_work_type), or is now a preview (work_type_preview) the
// answer carries intake's code, nothing is recorded, and the task stays in
// backlog on its old pin, released once the config allows it.
func TestReleaseRefusalKeepsTheTaskInBacklog(t *testing.T) {
	f := setup(t)
	h := f.writes(f.engine(at(epoch)))
	task := intake(t, h, spec(t, "refused", held))
	pin := string(f.types["research"].Ref.SHA256)

	var renamed object
	must(t, json.Unmarshal(shipped.WorkType(t, "research"), &renamed))
	renamed["name"] = "research-next"
	gone := shipped.WorkTypes(t)
	delete(gone, "research.json")
	gone["research-next.json"] = []byte(encoded(t, renamed))
	preview := shipped.WorkTypes(t)
	// A changed declaration carries a new version (work_types is UNIQUE by name and version).
	var previewed object
	must(t, json.Unmarshal(shipped.Preview(t, "research"), &previewed))
	previewed["version"] = previewed["version"].(float64) + 1
	preview["research.json"] = []byte(encoded(t, previewed))
	for i, c := range []struct {
		files  map[string][]byte
		status int
		code   string
	}{
		{gone, http.StatusUnprocessableEntity, "unknown_work_type"},
		{preview, http.StatusConflict, "work_type_preview"},
	} {
		f.apply(t, 2+i, c.files)
		refused(t, send(t, h, http.MethodPost, "/v1/tasks/"+task+"/release", token, releaseBody("refused-"+c.code)),
			"release under "+c.code, c.status, c.code)
		want(t, f.stateOf(t, task), "backlog")
		want(t, scalar[string](t, f.peer, "SELECT work_type_sha256 FROM tasks WHERE id=?", task), pin)
		want(t, scalar[int](t, f.peer, "SELECT count(*) FROM events WHERE kind='task.released'"), 0)
	}
	f.apply(t, 9, shipped.WorkTypes(t))
	accepted(t, h, "/v1/tasks/"+task+"/release", releaseBody("refused-then-allowed"))
	want(t, f.stateOf(t, task), "queued")
}

// TestReleaseWhilePausedFollowsRejectIfPaused pins AC-1: release applies
// intake's pause check, so while the pause switch is on a backlog task whose
// spec sets reject_if_paused is refused 409 paused, recording nothing and
// keeping its old pin, and a retry is refused alike; a held task without it
// is released; once the pause is off the first one is released and re-pinned.
func TestReleaseWhilePausedFollowsRejectIfPaused(t *testing.T) {
	f := setup(t)
	h := f.writes(f.engine(at(epoch)))
	strict := intake(t, h, spec(t, "strict-held", func(s object) { held(s); s["reject_if_paused"] = true }))
	lenient := intake(t, h, spec(t, "lenient-held", held))
	pin := string(f.types["research"].Ref.SHA256)
	var decl object
	must(t, json.Unmarshal(shipped.WorkType(t, "research"), &decl))
	decl["version"] = f.types["research"].Ref.Version + 1
	files := shipped.WorkTypes(t)
	files["research.json"] = []byte(encoded(t, decl))
	next := f.apply(t, 2, files)["research"].Ref

	post(t, h, "/v1/switches", pauseBody("pause-on", 1), http.StatusOK)
	for _, k := range []string{"strict-release", "strict-release"} {
		refused(t, send(t, h, http.MethodPost, "/v1/tasks/"+strict+"/release", token, releaseBody(k)),
			"release while paused", http.StatusConflict, "paused")
		want(t, f.stateOf(t, strict), "backlog")
		want(t, scalar[string](t, f.peer, "SELECT work_type_sha256 FROM tasks WHERE id=?", strict), pin)
		want(t, scalar[int](t, f.peer, "SELECT count(*) FROM events WHERE task_id=? AND kind='task.released'", strict), 0)
	}
	accepted(t, h, "/v1/tasks/"+lenient+"/release", releaseBody("lenient-release"))
	want(t, f.stateOf(t, lenient), "queued")

	post(t, h, "/v1/switches", pauseBody("pause-off", 0), http.StatusOK)
	accepted(t, h, "/v1/tasks/"+strict+"/release", releaseBody("strict-release"))
	want(t, f.stateOf(t, strict), "queued")
	want(t, scalar[string](t, f.peer, "SELECT work_type_sha256 FROM tasks WHERE id=?", strict), string(next.SHA256))
}

// TestCancelFromBacklogIsInstant pins AC-1: cancelling a backlog task ends it
// at once, as from queued: cancelled with its outcome and closed_at, no run
// and no command.
func TestCancelFromBacklogIsInstant(t *testing.T) {
	f := setup(t)
	h := f.writes(f.engine(at(epoch)))
	task := intake(t, h, spec(t, "cancel-held", held))
	commands := scalar[int](t, f.peer, "SELECT count(*) FROM outbox WHERE kind <> 'send_notification'")
	accepted(t, h, "/v1/tasks/"+task+"/cancel", cancelBody("cancel-the-held-task"))
	want(t, f.stateOf(t, task), "cancelled")
	want(t, scalar[string](t, f.peer, "SELECT outcome_code FROM tasks WHERE id=?", task), "cancelled")
	want(t, scalar[bool](t, f.peer, "SELECT closed_at IS NOT NULL FROM tasks WHERE id=?", task), true)
	want(t, scalar[int](t, f.peer, "SELECT count(*) FROM stage_runs WHERE task_id=?", task), 0)
	want(t, scalar[int](t, f.peer, "SELECT count(*) FROM outbox WHERE kind <> 'send_notification'"), commands)
	want(t, encoded(t, f.changes(t, task)), encoded(t, []string{"null>backlog:submitted", "backlog>cancelled:cancelled"}))
}

// TestBacklogWritesNeedSubmit pins AC-1: release, labels, priority and
// archive need the submit permission; a client that may only read is
// refused forbidden and nothing changes.
func TestBacklogWritesNeedSubmit(t *testing.T) {
	f := setup(t)
	h := f.writes(f.engine(at(epoch)))
	task := intake(t, h, spec(t, "forbidden", held))
	for path, body := range map[string]object{
		"release":  releaseBody("r"),
		"labels":   labelsBody("l", []string{"x"}, []string{}),
		"priority": priorityBody("p", "p1"),
		"archive":  archiveBody("a"),
	} {
		w := send(t, h, http.MethodPost, "/v1/tasks/"+task+"/"+path, readToken, body)
		refused(t, w, "a reader's "+path, http.StatusForbidden, "forbidden")
	}
	want(t, f.stateOf(t, task), "backlog")
	if n := scalar[int](t, f.peer, "SELECT count(*) FROM events WHERE task_id=? AND kind <> 'task.submitted' AND kind <> 'task.state_changed'", task); n != 0 {
		t.Fatalf("refused writes recorded %d events", n)
	}
}

// TestTaskPathsTakeTheSeq pins AC-2 (#seq wherever an id is): a task path
// takes the task's seq in decimal as well as its id; both read the same
// document and write the same task; an unknown seq is unknown_task.
func TestTaskPathsTakeTheSeq(t *testing.T) {
	f := setup(t)
	h := f.writes(f.engine(at(epoch)))
	task := intake(t, h, spec(t, "by-seq", held))
	seq := strconv.Itoa(scalar[int](t, f.peer, "SELECT seq FROM tasks WHERE id=?", task))
	reads := f.reads(at(minute))
	byID := send(t, reads, http.MethodGet, "/v1/tasks/"+task, token, nil)
	bySeq := send(t, reads, http.MethodGet, "/v1/tasks/"+seq, token, nil)
	want(t, bySeq.Code, http.StatusOK)
	want(t, canon(t, bySeq.Body.Bytes()), canon(t, byID.Body.Bytes()))
	refused(t, send(t, reads, http.MethodGet, "/v1/tasks/987654", token, nil), "read an unknown seq", http.StatusNotFound, "unknown_task")

	accepted(t, h, "/v1/tasks/"+seq+"/priority", priorityBody("seq-priority", "p1"))
	accepted(t, h, "/v1/tasks/"+seq+"/release", releaseBody("seq-release"))
	want(t, f.stateOf(t, task), "queued")
	want(t, scalar[string](t, f.peer, "SELECT priority_class FROM tasks WHERE id=?", task), "p1")
	refused(t, send(t, h, http.MethodPost, "/v1/tasks/987654/release", token, releaseBody("seq-unknown")),
		"release an unknown seq", http.StatusNotFound, "unknown_task")
}

// stamp reads a summary's timestamp member as an instant.
func stamp(t *testing.T, v any) time.Time {
	t.Helper()
	s, isString := v.(string)
	if !isString {
		t.Fatalf("%v is not a timestamp", v)
	}
	parsed, err := time.Parse(time.RFC3339Nano, s)
	must(t, err)
	return parsed
}

func contains(list []string, s string) bool { return slices.Contains(list, s) }
