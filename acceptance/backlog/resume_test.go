package backlog_test

// Resume's refusals through the write API and `faro task resume` (task 18370). A resume creates a task only from a
// task that ended without landing and recorded an rw-main output; every other request is refused with its typed code
// and stores nothing. The continuation itself (the old output rebased onto main, the stage it enters at, the kept out
// ref) runs on local Git in acceptance/step10's resume_test.go.

import (
	"bytes"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract/decode"
)

const schemaResume = "faro/api-write.v1#/$defs/resume_request"

func resumeBody(k string, extra object) object { return with(key(k), "faro.task-resume.v1", extra) }

// resumeFixture holds a queued research task, a backlog one and one cancelled before any run (so it recorded no
// output), with the write handler and the reads over the same database.
type resumeFixture struct {
	f                         *fixture
	writes                    http.Handler
	queued, backlog, canceled string
}

func newResumeFixture(t *testing.T) resumeFixture {
	t.Helper()
	f := setup(t)
	writes := f.writes(f.engine(at(epoch)))
	r := resumeFixture{f: f, writes: writes,
		queued:   intake(t, writes, spec(t, "resume-queued", nil)),
		backlog:  intake(t, writes, spec(t, "resume-held", held)),
		canceled: intake(t, writes, spec(t, "resume-cancelled", nil)),
	}
	accepted(t, writes, "/v1/tasks/"+r.canceled+"/cancel", cancelBody("cancel-before-any-run"))
	want(t, f.stateOf(t, r.canceled), "cancelled")
	return r
}

// stored counts the tasks and events, so a refusal can be shown to store nothing.
func (r resumeFixture) stored(t *testing.T) [2]int {
	t.Helper()
	return [2]int{scalar[int](t, r.f.peer, "SELECT count(*) FROM tasks"), scalar[int](t, r.f.peer, "SELECT count(*) FROM events")}
}

// A cancelled task that never ran recorded no output to continue from: its resume, by id or by #seq, with or without
// a note, is 409 no_output, and nothing is stored, the key included (the same key then still answers the same
// refusal, not a replay).
func TestResumeWithoutARecordedOutputIsRefusedNoOutput(t *testing.T) {
	r := newResumeFixture(t)
	before := r.stored(t)
	seq := strconv.Itoa(scalar[int](t, r.f.peer, "SELECT seq FROM tasks WHERE id=?", r.canceled))
	for _, tc := range []struct {
		name, ref string
		body      object
	}{
		{"by id", r.canceled, resumeBody("resume-no-output", nil)},
		{"by seq", seq, resumeBody("resume-no-output-seq", nil)},
		{"with a note", r.canceled, resumeBody("resume-no-output-note", object{"note": "the run never started"})},
		{"the same key again", r.canceled, resumeBody("resume-no-output", nil)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			refused(t, send(t, r.writes, http.MethodPost, "/v1/tasks/"+tc.ref+"/resume", token, tc.body),
				"resume of a task without output", http.StatusConflict, "no_output")
		})
	}
	want(t, r.stored(t), before)
}

// Only an ended task resumes: a queued or a backlog task is 409 invalid_transition, an unknown task 404
// unknown_task, a client without submit 403 forbidden, and a body outside faro.task-resume.v1 422 schema_invalid.
// None stores anything.
func TestResumeRefusesTasksThatHaveNotEndedAndMalformedRequests(t *testing.T) {
	r := newResumeFixture(t)
	before := r.stored(t)
	for _, tc := range []struct {
		name, ref, tok string
		body           object
		status         int
		code           string
	}{
		{"a queued task", r.queued, token, resumeBody("resume-of-queued", nil), http.StatusConflict, "invalid_transition"},
		{"a backlog task", r.backlog, token, resumeBody("resume-backlog", nil), http.StatusConflict, "invalid_transition"},
		{"an unknown task", id(987), token, resumeBody("resume-unknown", nil), http.StatusNotFound, "unknown_task"},
		{"a reader", r.canceled, readToken, resumeBody("resume-reader", nil), http.StatusForbidden, "forbidden"},
		{"an unknown member", r.canceled, token, resumeBody("resume-extra", object{"base_branch": "feature"}),
			http.StatusUnprocessableEntity, "schema_invalid"},
		{"an empty note", r.canceled, token, resumeBody("resume-empty-note", object{"note": ""}),
			http.StatusUnprocessableEntity, "schema_invalid"},
		{"another schema", r.canceled, token, with(key("resume-other-schema"), "faro.task-release.v1", nil),
			http.StatusUnprocessableEntity, "schema_invalid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			refused(t, send(t, r.writes, http.MethodPost, "/v1/tasks/"+tc.ref+"/resume", tc.tok, tc.body),
				"resume of "+tc.name, tc.status, tc.code)
		})
	}
	want(t, r.stored(t), before)
	want(t, r.f.stateOf(t, r.queued), "queued")
	want(t, r.f.stateOf(t, r.backlog), "backlog")
}

// bodies serves h and keeps every request body it was sent.
type bodies struct {
	h    http.Handler
	sent [][]byte
}

func (b *bodies) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	b.sent = append(b.sent, raw)
	r.Body = io.NopCloser(bytes.NewReader(raw))
	b.h.ServeHTTP(w, r)
}

// resumeCLI is a client over the fixture's writes and reads that keeps what it posted.
func resumeCLI(r resumeFixture) (*loopback, *bodies) {
	b := &bodies{h: both{reads: r.f.reads(at(minute)), writes: r.writes}}
	return &loopback{h: b}, b
}

// resumePosts are the client's POSTs to /v1/tasks/<ref>/resume, any ref.
func resumePosts(l *loopback) []*http.Request {
	var out []*http.Request
	for _, r := range l.seen {
		ref, found := strings.CutPrefix(r.URL.Path, "/v1/tasks/")
		if r.Method == http.MethodPost && found && strings.HasSuffix(ref, "/resume") && strings.Count(ref, "/") == 1 {
			out = append(out, r)
		}
	}
	return out
}

// `faro task resume <id|#seq> [--from-stage S] [--note TEXT]` posts one faro.task-resume.v1 for the one task named,
// with the stage and note given and neither member without its flag; a refusal (here no_output) is reported with its
// code on stderr and exits 1 with nothing on stdout.
func TestCLITaskResumePostsTheResumeWithItsStageAndNote(t *testing.T) {
	r := newResumeFixture(t)
	seq := strconv.Itoa(scalar[int](t, r.f.peer, "SELECT seq FROM tasks WHERE id=?", r.canceled))
	for _, tc := range []struct {
		name  string
		args  []string
		stage any
		note  any
	}{
		{"stage and note", []string{"task", "resume", "#" + seq, "--from-stage", "check", "--note", "the check flaked under load"},
			"check", "the check flaked under load"},
		{"bare seq, no flags", []string{"task", "resume", seq}, nil, nil},
		{"id and note", []string{"task", "resume", r.canceled, "--note", "main was red"}, nil, "main was red"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l, b := resumeCLI(r)
			status, out, errOut := run(t, l, tc.args...)
			want(t, status, 1)
			want(t, out, "")
			if !strings.Contains(errOut, "no_output") {
				t.Fatalf("stderr %q, want the no_output refusal named", errOut)
			}
			posts := resumePosts(l)
			if len(posts) != 1 || len(b.sent) != 1 {
				t.Fatalf("%d resume posts of %d requests, want exactly one", len(posts), len(l.seen))
			}
			if _, err := decode.Decode(schemaResume, b.sent[0]); err != nil {
				t.Fatalf("posted body does not decode as %s: %v\n%s", schemaResume, err, b.sent[0])
			}
			body := numbers(t, b.sent[0]).(object)
			want(t, body["schema"], any("faro.task-resume.v1"))
			if k, _ := body["idempotency_key"].(string); k == "" {
				t.Errorf("posted body %v carries no idempotency key", body)
			}
			want(t, body["from_stage"], tc.stage)
			want(t, body["note"], tc.note)
		})
	}
	want(t, scalar[int](t, r.f.peer, "SELECT count(*) FROM tasks"), 3)
}

// A resume names exactly one task and takes --from-stage and --note at most once each, non-empty: anything else exits
// 2 with a message on stderr before any request.
func TestCLITaskResumeUsageErrorsSendNothing(t *testing.T) {
	r := newResumeFixture(t)
	for _, args := range [][]string{
		{"task", "resume"},
		{"task", "resume", r.canceled, r.queued},
		{"task", "resume", "--note", "no task"},
		{"task", "resume", r.canceled, "--from-stage"},
		{"task", "resume", r.canceled, "--from-stage", ""},
		{"task", "resume", r.canceled, "--note", ""},
		{"task", "resume", r.canceled, "--note", "a", "--note", "b"},
		{"task", "resume", r.canceled, "--force", "yes"},
		{"task", "resume", "#", "--note", "a"},
		{"task", "resume", "#x"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			l, _ := resumeCLI(r)
			status, out, errOut := run(t, l, args...)
			want(t, status, 2)
			want(t, out, "")
			want(t, errOut != "", true)
			want(t, len(l.seen), 0)
		})
	}
}
