package backlog_test

// A task's notify_ref (task 44566): an opaque reference the client that files a task gets back. The spec that creates
// the task sets it, faro keeps it unchanged with the task, `faro task show` shows it, every event of the task in
// GET /v1/events carries it (absent when the task has none) and the read filters by it. The webhook body that carries
// it is acceptance/step6's notify_ref_test.go; a resume setting its own is acceptance/step10's.

import (
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const schemaEvents = "faro/api-read.v1#/$defs/events_page"

// odd is a notify_ref faro must keep byte for byte: a space, punctuation and non-ASCII letters, none of it meaningful.
const odd = "thread 7/ü: ✓ «réf»"

func withRef(ref string) func(object) { return func(s object) { s["notify_ref"] = ref } }

// specRef reads the notify_ref of a task's spec from its detail, and whether the member is there at all.
func specRef(t *testing.T, h http.Handler, task string) (string, bool) {
	t.Helper()
	detail := read(t, h, "/v1/tasks/"+task, schemaTask)
	ref, present := detail["task"].(object)["spec"].(object)["notify_ref"]
	if !present {
		return "", false
	}
	s, isString := ref.(string)
	if !isString {
		t.Fatalf("task %s: notify_ref %v is not a string", task, ref)
	}
	return s, true
}

// eventItems reads every event after since through the read API, page by page, with the extra query appended.
func eventItems(t *testing.T, h http.Handler, extra string) []object {
	t.Helper()
	var out []object
	cursor := "0"
	for range 100 {
		page := read(t, h, "/v1/events?limit=500&since="+cursor+extra, schemaEvents)
		got := page["items"].([]any)
		if len(got) == 0 {
			return out
		}
		for _, it := range got {
			out = append(out, it.(object))
		}
		cursor = page["last_seq"].(interface{ String() string }).String()
	}
	t.Fatal("the event pages do not end")
	return nil
}

func eventSeqs(items []object) []string {
	out := []string{}
	for _, it := range items {
		out = append(out, it["seq"].(interface{ String() string }).String())
	}
	return out
}

// A spec may carry notify_ref, any printable text of 1 to 256 characters (counted in characters, not bytes); the
// task keeps it exactly as sent and its detail and `faro task show` (by id or #seq) show it in the task's spec. A
// task created without one shows no notify_ref member at all.
func TestTaskSpecNotifyRefIsStoredAndShownByTaskShow(t *testing.T) {
	f := setup(t)
	writes := f.writes(f.engine(at(epoch)))
	reads := f.reads(at(minute))
	longest := strings.Repeat("é", 256)
	for i, ref := range []string{"r", odd, longest} {
		task := intake(t, writes, spec(t, "notify-ref-"+strconv.Itoa(i), withRef(ref)))
		got, present := specRef(t, reads, task)
		if !present || got != ref {
			t.Fatalf("task with notify_ref %q: detail shows %q (present %v)", ref, got, present)
		}
	}
	plain := intake(t, writes, spec(t, "notify-ref-none", nil))
	if got, present := specRef(t, reads, plain); present {
		t.Fatalf("a task created without notify_ref shows %q", got)
	}

	task := intake(t, writes, spec(t, "notify-ref-cli", withRef(odd)))
	seq := strconv.Itoa(scalar[int](t, f.peer, "SELECT seq FROM tasks WHERE id=?", task))
	l := &loopback{h: reads}
	for _, arg := range []string{task, "#" + seq} {
		shown := numbers(t, []byte(ok(t, l, "task", "show", arg))).(object)
		want(t, shown["task"].(object)["spec"].(object)["notify_ref"], any(odd))
	}
	shown := numbers(t, []byte(ok(t, l, "task", "show", plain))).(object)
	if ref, present := shown["task"].(object)["spec"].(object)["notify_ref"]; present {
		t.Fatalf("`faro task show` of a task without notify_ref shows %v", ref)
	}
}

// A notify_ref that is empty, longer than 256 characters, holds a control character (C0 such as tab, newline or NUL,
// DEL, or C1) or is not a string is refused 422 schema_invalid at intake, and nothing is stored.
func TestTaskSpecNotifyRefOutOfBoundsOrUnprintableIsRefused(t *testing.T) {
	f := setup(t)
	writes := f.writes(f.engine(at(epoch)))
	stored := func() [2]int {
		return [2]int{scalar[int](t, f.peer, "SELECT count(*) FROM tasks"), scalar[int](t, f.peer, "SELECT count(*) FROM events")}
	}
	before := stored()
	for _, tc := range []struct {
		name string
		ref  any
	}{
		{"empty", ""},
		{"257 characters", strings.Repeat("é", 257)},
		{"a tab", "thread\t7"},
		{"a newline", "thread\n7"},
		{"a carriage return", "thread\r7"},
		{"NUL", "thread\x007"},
		{"DEL", "thread\x7f7"},
		{"C1 next line", "thread\u00857"},
		{"C1 last", "thread\u009f7"},
		{"a number", 7},
		{"null", nil},
		{"an object", object{"thread": "7"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := spec(t, "notify-ref-bad-"+tc.name, func(s object) { s["notify_ref"] = tc.ref })
			refused(t, send(t, writes, http.MethodPost, "/v1/tasks", token, body), "intake with notify_ref "+tc.name,
				http.StatusUnprocessableEntity, "schema_invalid")
		})
	}
	want(t, stored(), before)
}

// notify_ref never changes once the task exists: the same idempotency key with another notify_ref is 409
// idempotency_conflict and leaves the task's own; label, priority and release edits keep it. A follow-up task naming
// the first as rerun_of_task_id sets its own, or none, and the first keeps its.
func TestTaskNotifyRefIsImmutableAfterCreate(t *testing.T) {
	f := setup(t)
	writes := f.writes(f.engine(at(epoch)))
	reads := f.reads(at(minute))
	first := spec(t, "notify-ref-immutable", func(s object) { held(s); s["notify_ref"] = "ref-a" })
	task := intake(t, writes, first)

	again := spec(t, "notify-ref-immutable", func(s object) { held(s); s["notify_ref"] = "ref-b" })
	refused(t, send(t, writes, http.MethodPost, "/v1/tasks", token, again), "the same key with another notify_ref",
		http.StatusConflict, "idempotency_conflict")
	unref := spec(t, "notify-ref-immutable", held)
	refused(t, send(t, writes, http.MethodPost, "/v1/tasks", token, unref), "the same key without notify_ref",
		http.StatusConflict, "idempotency_conflict")

	accepted(t, writes, "/v1/tasks/"+task+"/labels", labelsBody("notify-ref-label", []string{"thread"}, []string{}))
	accepted(t, writes, "/v1/tasks/"+task+"/priority", priorityBody("notify-ref-priority", "p1"))
	accepted(t, writes, "/v1/tasks/"+task+"/release", releaseBody("notify-ref-release"))
	want(t, f.stateOf(t, task), "queued")
	if got, present := specRef(t, reads, task); !present || got != "ref-a" {
		t.Fatalf("after edits and release the task's notify_ref is %q (present %v), want ref-a", got, present)
	}

	followUp := intake(t, writes, spec(t, "notify-ref-follow-up", func(s object) {
		s["rerun_of_task_id"], s["notify_ref"] = task, "ref-b"
	}))
	bare := intake(t, writes, spec(t, "notify-ref-follow-up-bare", func(s object) { s["rerun_of_task_id"] = task }))
	if got, _ := specRef(t, reads, followUp); got != "ref-b" {
		t.Fatalf("the follow-up's notify_ref is %q, want its own ref-b", got)
	}
	if got, present := specRef(t, reads, bare); present {
		t.Fatalf("a follow-up created without notify_ref shows %q", got)
	}
	if got, _ := specRef(t, reads, task); got != "ref-a" {
		t.Fatalf("the first task's notify_ref became %q", got)
	}
}

// refFixture holds four tasks with events of their own: a and b share odd, c has a longer ref that starts with odd,
// and plain has none. Each is submitted, labelled and scheduled; plain and c are cancelled too. The log also holds
// config.applied, an event of no task.
type refFixture struct {
	f              *fixture
	reads          http.Handler
	a, b, c, plain string
	longer         string
	owner          map[string]string
}

func newRefFixture(t *testing.T) refFixture {
	t.Helper()
	f := setup(t)
	e := f.engine(at(epoch))
	writes := f.writes(e)
	r := refFixture{f: f, reads: f.reads(at(minute)), longer: odd + "1"}
	r.a = intake(t, writes, spec(t, "events-ref-a", withRef(odd)))
	r.plain = intake(t, writes, spec(t, "events-ref-plain", nil))
	r.c = intake(t, writes, spec(t, "events-ref-c", withRef(r.longer)))
	r.b = intake(t, writes, spec(t, "events-ref-b", withRef(odd)))
	must(t, e.Schedule(t.Context()))
	for i, task := range []string{r.a, r.plain, r.c, r.b} {
		accepted(t, writes, "/v1/tasks/"+task+"/labels", labelsBody("events-ref-label-"+strconv.Itoa(i), []string{"seen"}, []string{}))
	}
	accepted(t, writes, "/v1/tasks/"+r.plain+"/cancel", cancelBody("events-ref-cancel-plain"))
	accepted(t, writes, "/v1/tasks/"+r.c+"/cancel", cancelBody("events-ref-cancel-c"))
	r.owner = map[string]string{r.a: odd, r.b: odd, r.c: r.longer, r.plain: ""}
	return r
}

// seqsOf lists the stored seqs of the events whose task is one of tasks, in seq order.
func (r refFixture) seqsOf(t *testing.T, tasks ...string) []string {
	t.Helper()
	rows, err := r.f.peer.QueryContext(t.Context(), "SELECT seq, coalesce(task_id,'') FROM events ORDER BY seq")
	must(t, err)
	defer func() { _ = rows.Close() }()
	out := []string{}
	for rows.Next() {
		var seq, task string
		must(t, rows.Scan(&seq, &task))
		if slices.Contains(tasks, task) {
			out = append(out, seq)
		}
	}
	must(t, rows.Err())
	return out
}

// Every event of a task with a notify_ref carries it in GET /v1/events, the same string the spec holds; an event of a
// task without one, and an event of no task, carries no notify_ref member at all.
func TestEventsCarryTheirTasksNotifyRef(t *testing.T) {
	r := newRefFixture(t)
	items := eventItems(t, r.reads, "")
	perTask := map[string]int{}
	taskless := 0
	for _, it := range items {
		task, _ := it["task_id"].(string)
		ref, present := it["notify_ref"]
		expected, known := r.owner[task]
		switch {
		case task == "":
			taskless++
			if present {
				t.Errorf("event %v of no task carries notify_ref %v", it["seq"], ref)
			}
		case !known:
			t.Fatalf("event %v of an unexpected task %s", it["seq"], task)
		case expected == "":
			perTask[task]++
			if present {
				t.Errorf("event %v (%v) of a task without notify_ref carries %v", it["seq"], it["kind"], ref)
			}
		default:
			perTask[task]++
			if ref != any(expected) {
				t.Errorf("event %v (%v) of task %s carries notify_ref %v, want %q", it["seq"], it["kind"], task, ref, expected)
			}
		}
	}
	want(t, len(items), scalar[int](t, r.f.peer, "SELECT count(*) FROM events"))
	if taskless == 0 {
		t.Fatal("the fixture's log holds no event of no task")
	}
	for task := range r.owner {
		if perTask[task] < 3 {
			t.Fatalf("task %s has %d events, want its submit, state change and label at least", task, perTask[task])
		}
	}
}

// notify_ref=R reads exactly the events of the tasks whose notify_ref is R, compared whole: never a task without
// one, a task whose ref only starts with R, or an event of no task. It combines with task (both hold), since and
// limit, and a ref no task has reads an empty page.
func TestEventsFilterByNotifyRef(t *testing.T) {
	r := newRefFixture(t)
	q := "&notify_ref=" + url.QueryEscape(odd)
	want(t, strings.Join(eventSeqs(eventItems(t, r.reads, q)), ","), strings.Join(r.seqsOf(t, r.a, r.b), ","))
	for _, it := range eventItems(t, r.reads, q) {
		want(t, it["notify_ref"], any(odd))
	}
	want(t, strings.Join(eventSeqs(eventItems(t, r.reads, "&notify_ref="+url.QueryEscape(r.longer))), ","),
		strings.Join(r.seqsOf(t, r.c), ","))
	want(t, strings.Join(eventSeqs(eventItems(t, r.reads, q+"&task="+r.b)), ","), strings.Join(r.seqsOf(t, r.b), ","))
	want(t, len(eventItems(t, r.reads, q+"&task="+r.c)), 0)
	want(t, len(eventItems(t, r.reads, q+"&task="+r.plain)), 0)
	want(t, len(eventItems(t, r.reads, "&notify_ref="+url.QueryEscape("thread 7"))), 0)
	want(t, len(eventItems(t, r.reads, "&notify_ref=nobody")), 0)

	all := r.seqsOf(t, r.a, r.b)
	page := read(t, r.reads, "/v1/events?limit=2&since="+all[0]+q, schemaEvents)
	want(t, strings.Join(eventSeqs(objects(page["items"])), ","), strings.Join(all[1:3], ","))
	want(t, page["last_seq"].(interface{ String() string }).String(), all[2])
}

func objects(v any) []object {
	out := []object{}
	for _, it := range v.([]any) {
		out = append(out, it.(object))
	}
	return out
}

// A notify_ref filter that is empty, over 256 characters, holds a control character or is repeated is 422
// schema_invalid, as every malformed events query.
func TestEventsRefusesAMalformedNotifyRefFilter(t *testing.T) {
	h := setup(t).reads(at(minute))
	for _, q := range []string{
		"notify_ref=", "notify_ref=" + url.QueryEscape(strings.Repeat("é", 257)), "notify_ref=a%09b", "notify_ref=a%0Ab",
		"notify_ref=a%00b", "notify_ref=a%7Fb", "notify_ref=" + url.QueryEscape("a\u0085b"), "notify_ref=a&notify_ref=a",
	} {
		t.Run(q, func(t *testing.T) {
			refused(t, send(t, h, http.MethodGet, "/v1/events?"+q, token, nil), "events?"+q,
				http.StatusUnprocessableEntity, "schema_invalid")
		})
	}
	read(t, h, "/v1/events?notify_ref="+url.QueryEscape(strings.Repeat("é", 256)), schemaEvents)
}

// `faro events --notify-ref R` reads /v1/events with notify_ref=R (any printable text, sent whole) and prints the
// page the API answers; it combines with --task, a #seq included. An empty --notify-ref, one without a value or a
// repeated one exits 2 before any request.
func TestCLIEventsTakesANotifyRef(t *testing.T) {
	r := newRefFixture(t)
	l := &loopback{h: r.reads}
	direct := send(t, r.reads, http.MethodGet, "/v1/events?notify_ref="+url.QueryEscape(odd), token, nil)
	want(t, canon(t, []byte(ok(t, l, "events", "--notify-ref", odd))), canon(t, direct.Body.Bytes()))
	last := l.seen[len(l.seen)-1]
	want(t, last.URL.Path, "/v1/events")
	want(t, last.URL.Query().Get("notify_ref"), odd)

	seq := strconv.Itoa(scalar[int](t, r.f.peer, "SELECT seq FROM tasks WHERE id=?", r.b))
	l.seen = nil
	scoped := numbers(t, []byte(ok(t, l, "events", "--notify-ref", odd, "--task", "#"+seq))).(object)
	want(t, strings.Join(eventSeqs(objects(scoped["items"])), ","), strings.Join(r.seqsOf(t, r.b), ","))
	last = l.seen[len(l.seen)-1]
	want(t, last.URL.Query().Get("notify_ref"), odd)
	want(t, last.URL.Query().Get("task"), r.b)

	for _, args := range [][]string{
		{"events", "--notify-ref"}, {"events", "--notify-ref", ""}, {"events", "--notify-ref", "a", "--notify-ref", "b"},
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
