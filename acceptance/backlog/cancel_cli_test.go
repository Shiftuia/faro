package backlog_test

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// cancelFixture holds a backlog task, a queued task and a client over both handlers.
func cancelFixture(t *testing.T) (*fixture, *loopback, string, string) {
	f := setup(t)
	writes := f.writes(f.engine(at(epoch)))
	backlog := intake(t, writes, spec(t, "cancel-held", held))
	queued := intake(t, writes, spec(t, "cancel-queued", nil))
	return f, &loopback{h: both{reads: f.reads(at(minute)), writes: writes}}, backlog, queued
}

// cancelReason is the reason the task.cancelled event of task recorded.
func cancelReason(t *testing.T, f *fixture, task string) string {
	t.Helper()
	var payload contract.EventPayloadTaskCancelled
	must(t, json.Unmarshal([]byte(scalar[string](t, f.peer,
		"SELECT payload_json FROM events WHERE kind='task.cancelled' AND task_id=?", task)), &payload))
	return string(payload.Reason)
}

// cancelPosts counts the client's POSTs to /v1/tasks/<ref>/cancel, any ref.
func cancelPosts(l *loopback) int {
	n := 0
	for _, r := range l.seen {
		ref, found := strings.CutPrefix(r.URL.Path, "/v1/tasks/")
		if r.Method == http.MethodPost && found && strings.HasSuffix(ref, "/cancel") {
			n++
		}
	}
	return n
}

// posted reports whether the client posted POST /v1/tasks/<task>/cancel.
func posted(l *loopback, task string) bool {
	for _, r := range l.seen {
		if r.Method == http.MethodPost && r.URL.Path == "/v1/tasks/"+task+"/cancel" {
			return true
		}
	}
	return false
}

// TestCLITaskCancelPostsTheCancelWithItsReason pins AC-1: `faro task cancel
// <id|#seq>... --reason TEXT` posts one faro.task-cancel.v1 per task, a task
// named by id to /v1/tasks/{id}/cancel (a #seq is resolved by the server, as
// for release and archive), each recorded as task.cancelled with the given
// reason; on success it exits 0 with nothing on stderr.
func TestCLITaskCancelPostsTheCancelWithItsReason(t *testing.T) {
	f, l, backlog, queued := cancelFixture(t)
	seq := strconv.Itoa(scalar[int](t, f.peer, "SELECT seq FROM tasks WHERE id=?", queued))

	ok(t, l, "task", "cancel", backlog, "#"+seq, "--reason", "superseded by #1520")
	for _, task := range []string{backlog, queued} {
		want(t, f.stateOf(t, task), "cancelled")
		want(t, cancelReason(t, f, task), "superseded by #1520")
	}
	if !posted(l, backlog) {
		t.Errorf("task cancel never posted /v1/tasks/%s/cancel", backlog)
	}
	want(t, cancelPosts(l), 2)
	want(t, scalar[int](t, f.peer, "SELECT count(*) FROM events WHERE kind='task.cancelled'"), 2)
}

// TestCLITaskCancelTakesABareSeq pins AC-1: a decimal seq without # names the
// task as its id does.
func TestCLITaskCancelTakesABareSeq(t *testing.T) {
	f, l, backlog, _ := cancelFixture(t)
	seq := strconv.Itoa(scalar[int](t, f.peer, "SELECT seq FROM tasks WHERE id=?", backlog))
	ok(t, l, "task", "cancel", seq, "--reason", "not needed")
	want(t, f.stateOf(t, backlog), "cancelled")
	want(t, cancelReason(t, f, backlog), "not needed")
}

// TestCLITaskCancelRefusalStillCancelsTheRest pins AC-1: as release and
// archive do, a cancel the server refuses for one task is reported with its
// code on stderr, the remaining tasks are still cancelled, and the exit is 1.
func TestCLITaskCancelRefusalStillCancelsTheRest(t *testing.T) {
	f, l, backlog, queued := cancelFixture(t)
	status, _, errOut := run(t, l, "task", "cancel", backlog, id(987), queued, "--reason", "batch cleanup")
	want(t, status, 1)
	want(t, strings.Contains(errOut, "unknown_task"), true)
	want(t, f.stateOf(t, backlog), "cancelled")
	want(t, f.stateOf(t, queued), "cancelled")
	want(t, cancelReason(t, f, queued), "batch cleanup")
}

// TestCLITaskCancelUsageErrorsSendNothing pins AC-1: a cancel without a task,
// without --reason, with an empty, valueless or repeated --reason, with an
// unknown flag or with a malformed #seq exits 2 with a message on stderr
// before any request. INV-3
func TestCLITaskCancelUsageErrorsSendNothing(t *testing.T) {
	_, l, backlog, _ := cancelFixture(t)
	for _, args := range [][]string{
		{"task", "cancel"},
		{"task", "cancel", backlog},
		{"task", "cancel", "--reason", "no task"},
		{"task", "cancel", backlog, "--reason"},
		{"task", "cancel", backlog, "--reason", ""},
		{"task", "cancel", backlog, "--reason", "a", "--reason", "b"},
		{"task", "cancel", backlog, "--reason", "a", "--force", "yes"},
		{"task", "cancel", "#", "--reason", "a"},
		{"task", "cancel", "#x", "--reason", "a"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			l.seen = nil
			status, out, errOut := run(t, l, args...)
			want(t, status, 2)
			want(t, out, "")
			want(t, errOut != "", true)
			want(t, len(l.seen), 0)
		})
	}
}
