package step12_test

import (
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

func eventSeqs(t *testing.T, page object) []int {
	t.Helper()
	var out []int
	for _, it := range list(t, page["items"]) {
		out = append(out, integer(t, it.(object)["seq"]))
	}
	return out
}

// eventsFixture submits two tasks over HTTP and schedules them, so the log
// holds intake, state, claim and admission events of both.
func eventsFixture(t *testing.T) (*fixture, contract.UUID, contract.UUID) {
	f := setup(t)
	e := f.engine(at(epoch))
	h := f.writes(e)
	a, b := submit(t, h, "events-a"), submit(t, h, "events-b")
	must(t, e.Schedule(t.Context()))
	return f, a, b
}

// TestEventsSinceTaskLimit pins AC-5: events in seq order, `since` exclusive,
// `task` filtering by the owning task, `limit` bounding a page, and
// `last_seq` naming the last item so a reader polls with it without a gap or a
// repeat. An empty page has a null `last_seq`.
func TestEventsSinceTaskLimit(t *testing.T) {
	f, a, _ := eventsFixture(t)
	h := f.reads(at(minute))
	dbSeqs := func(q string, args ...any) []int {
		var out []int
		for _, s := range rowsOf(t, f.peer, q, args...) {
			n, err := strconv.Atoi(s)
			must(t, err)
			out = append(out, n)
		}
		return out
	}
	all := dbSeqs("SELECT seq FROM events ORDER BY seq")
	if len(all) < 6 {
		t.Fatalf("fixture produced only %d events", len(all))
	}

	full := read(t, h, "/v1/events", schemaEvents)
	want(t, full["schema"], any("faro.api.v1.events_page"))
	want(t, encoded(t, eventSeqs(t, full)), encoded(t, all))
	want(t, integer(t, full["last_seq"]), all[len(all)-1])
	for i, it := range list(t, full["items"]) {
		stored := rowsOf(t, f.peer, "SELECT id||'|'||kind||'|'||COALESCE(task_id,'') FROM events WHERE seq=?", all[i])[0]
		o := it.(object)
		task, _ := o["task_id"].(string)
		want(t, o["id"].(string)+"|"+o["kind"].(string)+"|"+task, stored)
		payload := rowsOf(t, f.peer, "SELECT payload_json FROM events WHERE seq=?", all[i])[0]
		want(t, canon(t, []byte(encoded(t, o["payload"]))), canon(t, []byte(payload)))
	}

	after := read(t, h, "/v1/events?since="+strconv.Itoa(all[2]), schemaEvents)
	want(t, encoded(t, eventSeqs(t, after)), encoded(t, all[3:]))
	last := all[len(all)-1]
	end := read(t, h, "/v1/events?since="+strconv.Itoa(last), schemaEvents)
	want(t, encoded(t, end["items"]), "[]")
	want(t, end["last_seq"], nil)

	var polled []int
	cursor := 0
	for i := 0; ; i++ {
		if i > len(all) {
			t.Fatal("polling does not end")
		}
		page := read(t, h, "/v1/events?limit=2&since="+strconv.Itoa(cursor), schemaEvents)
		got := eventSeqs(t, page)
		if len(got) == 0 {
			break
		}
		want(t, len(got) <= 2, true)
		want(t, integer(t, page["last_seq"]), got[len(got)-1])
		polled = append(polled, got...)
		cursor = got[len(got)-1]
	}
	want(t, encoded(t, polled), encoded(t, all))

	own := dbSeqs("SELECT seq FROM events WHERE task_id=? ORDER BY seq", a)
	want(t, len(own) > 0 && len(own) < len(all), true)
	scoped := read(t, h, "/v1/events?task="+string(a), schemaEvents)
	want(t, encoded(t, eventSeqs(t, scoped)), encoded(t, own))
	scopedAfter := read(t, h, "/v1/events?limit=1&since="+strconv.Itoa(own[0])+"&task="+string(a), schemaEvents)
	want(t, encoded(t, eventSeqs(t, scopedAfter)), encoded(t, own[1:2]))
	// A task with no events is an empty page, not an error.
	none := read(t, h, "/v1/events?task="+id(999), schemaEvents)
	want(t, encoded(t, none["items"]), "[]")
}

// TestEventsPageLimits pins AC-5: the default and maximum limits both leave
// events for a subsequent page, which begins immediately after last_seq.
func TestEventsPageLimits(t *testing.T) {
	f := setup(t)
	imported := example[contract.EventRecord](t, "event.broker-event-imported").Payload
	tx, err := f.db.BeginTx(t.Context(), nil)
	must(t, err)
	defer func() { _ = tx.Rollback() }()
	payload := encoded(t, imported)
	for i := 0; i < 500; i++ {
		write(t, tx, "INSERT INTO events(id,ts,kind,actor_kind,actor_id,payload_json) VALUES(?,?,'broker.event_imported','system','faro',?)",
			id(5000+i), epoch, payload)
	}
	must(t, tx.Commit())
	h := f.reads(at(minute))
	for _, c := range []struct {
		name, query string
		limit       int
	}{
		{"default", "", 100},
		{"maximum", "&limit=500", 500},
		{"minimum", "&limit=1", 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			first := read(t, h, "/v1/events"+questionMark(strings.TrimPrefix(c.query, "&")), schemaEvents)
			got := eventSeqs(t, first)
			want(t, len(got), c.limit)
			for i, seq := range got {
				want(t, seq, i+1)
			}
			cursor := integer(t, first["last_seq"])
			want(t, cursor, c.limit)
			next := read(t, h, "/v1/events?since="+strconv.Itoa(cursor)+c.query, schemaEvents)
			got = eventSeqs(t, next)
			want(t, len(got), min(c.limit, 501-c.limit))
			for i, seq := range got {
				want(t, seq, cursor+i+1)
			}
			want(t, integer(t, next["last_seq"]), cursor+len(got))
		})
	}
	end := read(t, h, "/v1/events?since=9223372036854775807", schemaEvents)
	want(t, len(eventSeqs(t, end)), 0)
}

// TestEventsRejectsBadQueries pins AC-5: a malformed `since`, `task` or
// `limit`, a repeated or an unknown parameter fails closed.
// INV-3
func TestEventsRejectsBadQueries(t *testing.T) {
	h := setup(t).reads(at(minute))
	for _, q := range []string{
		"since=-1", "since=abc", "since=", "since=1&since=2", "since=9223372036854775808", "since=%ZZ",
		"task=not-a-task", "task=0193a1b2-0000-4000-8000-00000000000a", "task=", "limit=0", "limit=501", "limit=x",
		"before_seq=3", "state=queued",
	} {
		t.Run(q, func(t *testing.T) {
			refuse(t, h, "/v1/events?"+q, "Bearer "+token, http.StatusUnprocessableEntity, "schema_invalid")
		})
	}
}
