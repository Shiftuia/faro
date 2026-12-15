package step12_test

// Task 46658: `faro events` stopped on a live page and the watcher that calls it stopped with it.
//
// AC-1. The live call answered "validation failed at /items/0/payload/config (required)". A stage_run.admitted as
// v0.56.0 recorded a check admitted on the host (placement "host", route and repo lease null, waited 84 s) conforms to
// event.v1 as published then and now, so the emitter of that event agrees with the contract. The violation is the one
// today's event.v1 reports for a config.applied an earlier release recorded: event.v1 pins the payload's config to
// today's config.v1, which since v0.13.0 requires capacity and images, so the contract refuses the config snapshot
// faro itself appended before that. testdata/config-applied.v0.12.0.json is that payload as v0.12.0 recorded it.
// The log is append-only, so the contract the CLI reads it with must accept what faro appended: the fix is on the
// contract side, not on the emitter's.
//
// AC-3, the contract behaviour chosen for a reader of the stream: `faro events` checks the answer's envelope as
// before, then each item on its own against event.v1. A conforming item is printed; a non-conforming one is left out
// of the printed page and reported on stderr as one line naming it ("event <seq>") and why. The printed page keeps
// the server's last_seq, so a reader polling with it moves past the item instead of stopping on it, and the exit
// status is 0. An answer that is not an events page at all still fails whole: exit 1, nothing printed.

import (
	"io"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract/decode"
)

// liveTask is the task whose check admission the watcher's call met first (seq 43817 on the host).
const liveTask = "01a275bf-0eea-7a9d-89a4-3240b6c2294c"

// liveAdmission is that stage_run.admitted payload as v0.56.0 recorded it.
const liveAdmission = `{"placement":"host","repo_lease":null,"route":null,` +
	`"wait":{"contention_s":84,"paused_s":0,"retry_backoff_s":0},"waited_s":84}`

// eventsCall runs `faro events --since since --limit 500` and requires it to answer every event after since: exit
// 0, nothing on stderr, and the document the read API serves for the same query. It returns the printed page.
func eventsCall(t *testing.T, f *fixture, since int64) object {
	t.Helper()
	l := &loopback{h: f.reads(at(minute))}
	cursor := strconv.FormatInt(since, 10)
	status, out, errOut := run(t, l, token, "events", "--since", cursor, "--limit", "500")
	if status != 0 || errOut != "" {
		t.Fatalf("faro events --since %s --limit 500: exit %d, stderr %q", cursor, status, errOut)
	}
	direct := get(t, f.reads(at(minute)), "/v1/events?limit=500&since="+cursor, token)
	want(t, direct.Code, http.StatusOK)
	want(t, canon(t, []byte(out)), canon(t, direct.Body.Bytes()))
	return numbers(t, []byte(out)).(object)
}

// TestEventsReadsTheLogEarlierReleasesWrote pins AC-1: over a log holding a config.applied v0.12.0 recorded, the
// writer's own events and the check admission v0.56.0 recorded, the watcher's call succeeds, both from just before
// the admission (it is item 0, as on the host) and over the whole log.
func TestEventsReadsTheLogEarlierReleasesWrote(t *testing.T) {
	f := setup(t)
	e := f.engine(at(epoch))
	// The release of v0.12.0 recorded its config.applied; a later start recorded today's again, which intake reads.
	old := string(file(t, filepath.Join("testdata", "config-applied.v0.12.0.json")))
	current := scalar[string](t, f.peer, "SELECT payload_json FROM events WHERE id=?", id(1))
	for n, payload := range []string{old, current} {
		write(t, f.db, "INSERT INTO events(id,ts,kind,actor_kind,actor_id,payload_json) VALUES(?,?,'config.applied','system','faro',?)",
			id(2+n), epoch, payload)
	}
	submit(t, f.writes(e), "history-live")
	must(t, e.Schedule(t.Context()))
	res := write(t, f.db, `INSERT INTO events(id,ts,kind,task_id,stage_run_id,actor_kind,actor_id,payload_json)
		VALUES(?,?,'stage_run.admitted',?,?,'system','core/queue',?)`, id(43817), minute, liveTask, id(43818), liveAdmission)
	admitted, err := res.LastInsertId()
	must(t, err)

	page := eventsCall(t, f, admitted-1)
	items := list(t, page["items"])
	want(t, len(items), 1)
	item := items[0].(object)
	want(t, integer(t, item["seq"]), int(admitted))
	want(t, item["kind"], any("stage_run.admitted"))
	want(t, item["task_id"], any(liveTask))
	want(t, canon(t, []byte(encoded(t, item["payload"]))), canon(t, []byte(liveAdmission)))

	whole := eventsCall(t, f, 0)
	want(t, len(eventSeqs(t, whole)), total(t, f, "events"))
	var recorded object
	for _, it := range list(t, whole["items"]) {
		if o := it.(object); o["id"] == any(id(2)) {
			recorded = o
		}
	}
	if recorded == nil {
		t.Fatal("the config.applied v0.12.0 recorded is missing from the page")
	}
	want(t, canon(t, []byte(encoded(t, recorded["payload"]))), canon(t, []byte(old)))
}

// streamItem is a conforming event of the stream at seq.
func streamItem(t *testing.T, seq int) object {
	t.Helper()
	item := numbers(t, []byte(encoded(t, example[object](t, "event.task-state-changed")))).(object)
	item["id"], item["seq"] = id(5000+seq), seq
	return item
}

// eventsAnswer serves body as the answer to every request.
func eventsAnswer(body string) *loopback {
	return &loopback{h: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, body)
	})}
}

// TestEventsReportsANonConformingItemAndPrintsTheRest pins AC-3: one event the CLI's contract refuses (a kind a
// newer daemon emits, an admission without its wait split) does not stop the read. The conforming items are printed
// as a page the CLI's own contract reads, unchanged and in order, with the server's last_seq; each refused item is one
// stderr line naming its seq; the exit status is 0.
func TestEventsReportsANonConformingItemAndPrintsTheRest(t *testing.T) {
	newerKind := streamItem(t, 42)
	newerKind["kind"], newerKind["payload"] = "stage_run.teleported", object{"to": "elsewhere"}
	noWait := numbers(t, []byte(encoded(t, example[object](t, "event.stage-run-admitted-deliver")))).(object)
	noWait["id"], noWait["seq"] = id(5044), 44
	delete(noWait["payload"].(object), "wait")
	for _, c := range []struct {
		name     string
		items    []object
		printed  []int
		reported []int
	}{
		{"one refused among conforming", []object{streamItem(t, 41), newerKind, streamItem(t, 43), noWait}, []int{41, 43}, []int{42, 44}},
		{"every item refused", []object{newerKind, noWait}, nil, []int{42, 44}},
	} {
		t.Run(c.name, func(t *testing.T) {
			body := encoded(t, object{"schema": "faro.api.v1.events_page", "items": c.items, "last_seq": 44})
			status, out, errOut := run(t, eventsAnswer(body), token, "events", "--since", "40", "--limit", "500")
			want(t, status, 0)
			if _, err := decode.DecodeReadAnswer(schemaEvents, []byte(out)); err != nil {
				t.Fatalf("printed page does not decode as %s: %v\n%s", schemaEvents, err, out)
			}
			page := numbers(t, []byte(out)).(object)
			want(t, page["schema"], any("faro.api.v1.events_page"))
			want(t, integer(t, page["last_seq"]), 44)
			want(t, encoded(t, eventSeqs(t, page)), encoded(t, c.printed))
			sent := map[int]object{}
			for _, s := range c.items {
				sent[s["seq"].(int)] = s // the test set each seq itself, as a Go int
			}
			for i, it := range list(t, page["items"]) {
				want(t, canon(t, []byte(encoded(t, it))), canon(t, []byte(encoded(t, sent[c.printed[i]]))))
			}
			var lines []string
			for _, line := range strings.Split(errOut, "\n") {
				if strings.TrimSpace(line) != "" {
					lines = append(lines, line)
				}
			}
			if len(lines) != len(c.reported) {
				t.Fatalf("stderr has %d lines, want one per refused item %v:\n%s", len(lines), c.reported, errOut)
			}
			for i, seq := range c.reported {
				if !strings.Contains(lines[i], "event "+strconv.Itoa(seq)) {
					t.Fatalf("stderr line %d is %q, want it to name event %d", i+1, lines[i], seq)
				}
			}
			want(t, strings.Contains(errOut, token), false)
		})
	}
}

// TestEventsRefusesAnAnswerThatIsNoEventsPage pins AC-3's bound: per-item reporting applies to the items of an
// events page; an answer whose envelope is not one still fails whole, with nothing printed.
func TestEventsRefusesAnAnswerThatIsNoEventsPage(t *testing.T) {
	for name, body := range map[string]string{
		"items not a list": `{"schema":"faro.api.v1.events_page","items":{},"last_seq":null}`,
		"another document": `{"schema":"faro.api.v1.queue","items":[],"last_seq":null}`,
		"no last_seq":      encoded(t, object{"schema": "faro.api.v1.events_page", "items": []object{streamItem(t, 7)}}),
	} {
		t.Run(name, func(t *testing.T) {
			status, out, errOut := run(t, eventsAnswer(body), token, "events")
			want(t, status, 1)
			want(t, out, "")
			want(t, strings.Contains(errOut, "not a faro document"), true)
		})
	}
}
