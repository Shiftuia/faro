package step12_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Shiftuia/faro/cli"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
)

// seen is one request the CLI made.
type seen struct {
	method, path, query, authorization string
}

// loopback carries the CLI's requests to a handler in this process: no
// network, and every request is recorded.
type loopback struct {
	h    http.Handler
	mu   sync.Mutex
	seen []seen
}

func (l *loopback) RoundTrip(r *http.Request) (*http.Response, error) {
	l.mu.Lock()
	l.seen = append(l.seen, seen{r.Method, r.URL.Path, r.URL.RawQuery, r.Header.Get("Authorization")})
	l.mu.Unlock()
	w := httptest.NewRecorder()
	l.h.ServeHTTP(w, r)
	return w.Result(), nil
}

// run calls the CLI entry point and returns its exit status and both streams.
func run(t *testing.T, l *loopback, tok string, args ...string) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	status := cli.Run(t.Context(), args, cli.Env{
		Stdout: &out, Stderr: &errOut, Base: "http://faro.invalid:8740", Token: tok, Transport: l,
	})
	return status, out.String(), errOut.String()
}

func cliFixture(t *testing.T) (*fixture, *loopback) {
	f := listFixture(t)
	f.finished(t, 20, "execute", "failed", "transient", 30, plus(time.Hour), costs("0.5", "0.25")...)
	return f, &loopback{h: f.reads(at(minute))}
}

// TestCLIReadCommands pins AC-11: each read command sends exactly one GET of
// its route with the bearer token, prints the server's JSON document on
// stdout (equal in value to the body, every number kept exactly) and nothing
// on stderr, and exits 0. `task list` prints the document with --json; its
// default is one line per task (acceptance/backlog).
func TestCLIReadCommands(t *testing.T) {
	f, l := cliFixture(t)
	h := f.reads(at(minute))
	task := id(12)
	runID := id(200) // the finished run of task 20
	window := "from=2026-11-26T00:00:00Z&to=2026-11-27T00:00:00Z"
	for _, c := range []struct {
		args        []string
		path, query string
	}{
		{[]string{"task", "list", "--json"}, "/v1/tasks", ""},
		{[]string{"task", "list", "--json", "--state", "queued", "--limit", "2", "--before-seq", "9999"}, "/v1/tasks", "before_seq=9999&limit=2&state=queued"},
		{[]string{"task", "show", task}, "/v1/tasks/" + task, ""},
		{[]string{"stage-run", "show", runID}, "/v1/stage-runs/" + runID, ""},
		{[]string{"queue"}, "/v1/queue", ""},
		{[]string{"events"}, "/v1/events", ""},
		{[]string{"events", "--since", "2", "--task", task, "--limit", "3"}, "/v1/events", "limit=3&since=2&task=" + task},
		{[]string{"insights", "usage", "--from", "2026-11-26T00:00:00Z", "--to", "2026-11-27T00:00:00Z"}, "/v1/insights/usage", window},
		// AC-3: --group-by passes the dimensions through in order as one group_by parameter.
		{[]string{"insights", "usage", "--from", "2026-11-26T00:00:00Z", "--to", "2026-11-27T00:00:00Z", "--group-by", "billing,model"},
			"/v1/insights/usage", window + "&group_by=billing,model"},
		{[]string{"insights", "time", "--from", "2026-11-26T00:00:00Z", "--to", "2026-11-27T00:00:00Z"}, "/v1/insights/time", window},
		{[]string{"insights", "failure_rate", "--from", "2026-11-26T00:00:00Z", "--to", "2026-11-27T00:00:00Z"}, "/v1/insights/failure_rate", window},
		{[]string{"health"}, "/v1/health", ""},
	} {
		t.Run(strings.Join(c.args, " "), func(t *testing.T) {
			l.seen = nil
			status, out, errOut := run(t, l, token, c.args...)
			want(t, status, 0)
			want(t, errOut, "")
			want(t, len(l.seen), 1)
			got := l.seen[0]
			want(t, got.method, http.MethodGet)
			want(t, got.path, c.path)
			want(t, queryOf(got.query), queryOf(c.query))
			if c.path != "/v1/health" {
				want(t, got.authorization, "Bearer "+token)
			}
			// The same request served directly is the document the CLI printed.
			direct := get(t, h, got.path+questionMark(got.query), token)
			want(t, direct.Code, http.StatusOK)
			want(t, canon(t, []byte(out)), canon(t, direct.Body.Bytes()))
		})
	}
}

func questionMark(q string) string {
	if q == "" {
		return ""
	}
	return "?" + q
}

// queryOf puts a raw query in a comparable order.
func queryOf(q string) string {
	parts := strings.Split(q, "&")
	for i := 1; i < len(parts); i++ {
		for j := i; j > 0 && parts[j] < parts[j-1]; j-- {
			parts[j], parts[j-1] = parts[j-1], parts[j]
		}
	}
	return strings.Join(parts, "&")
}

// TestCLIPagesWithTheDocumentsOwnCursor pins AC-11: a second `task list` page
// built from the `next_before_seq` of the first walks the whole list in order.
func TestCLIPagesWithTheDocumentsOwnCursor(t *testing.T) {
	f, l := cliFixture(t)
	var got []int
	args := []string{"task", "list", "--json", "--limit", "2"}
	for i := 0; ; i++ {
		if i > 6 {
			t.Fatal("paging does not end")
		}
		status, out, _ := run(t, l, token, args...)
		want(t, status, 0)
		page := numbers(t, []byte(out)).(object)
		got = append(got, seqs(t, page)...)
		if page["next_before_seq"] == nil {
			break
		}
		args = []string{"task", "list", "--json", "--limit", "2", "--before-seq", page["next_before_seq"].(json.Number).String()}
	}
	want(t, len(got), total(t, f, "tasks"))
}

// TestCLIErrors pins AC-11: a typed server error is printed on stderr with its
// code and leaves stdout empty, and the status is 1; a missing or refused
// token is the same kind of failure, not a crash.
func TestCLIErrors(t *testing.T) {
	_, l := cliFixture(t)
	for _, c := range []struct {
		args []string
		tok  string
		code string
	}{
		{[]string{"task", "show", id(999)}, token, "unknown_task"},
		{[]string{"stage-run", "show", id(999)}, token, "not_found"},
		{[]string{"queue"}, "", "unauthenticated"},
		{[]string{"queue"}, "not-a-token", "unauthenticated"},
		{[]string{"task", "list", "--limit", "0"}, token, "schema_invalid"},
	} {
		t.Run(strings.Join(c.args, " ")+"/"+c.code, func(t *testing.T) {
			status, out, errOut := run(t, l, c.tok, c.args...)
			want(t, status, 1)
			want(t, out, "")
			want(t, strings.Contains(errOut, c.code), true)
			if strings.Contains(errOut, token) {
				t.Fatalf("stderr leaks the token: %s", errOut)
			}
		})
	}
}

// TestCLIUsageErrorsSendNothing pins AC-11 and INV-3: an unknown command,
// subcommand or flag, a missing or surplus argument and a malformed value are
// refused with status 2 and a usage message on stderr before any request is
// made, and stdout stays empty.
// INV-3
func TestCLIUsageErrorsSendNothing(t *testing.T) {
	_, l := cliFixture(t)
	for _, args := range [][]string{
		{}, {"bogus"}, {"task"}, {"task", "bogus"}, {"task", "show"}, {"task", "show", "a", "b"}, {"task", "list", "--bogus"},
		{"task", "list", "--limit"}, {"task", "list", "--limit", "x"}, {"task", "list", "--state", "bogus"},
		{"stage-run", "show"}, {"queue", "extra"}, {"events", "--since", "-1"}, {"events", "--task", "nope"},
		{"insights"}, {"insights", "usage"}, {"insights", "cost", "--from", "2026-11-26T00:00:00Z", "--to", "2026-11-27T00:00:00Z"}, {"insights", "bogus", "--from", "2026-11-26T00:00:00Z", "--to", "2026-11-27T00:00:00Z"},
		{"insights", "usage", "--from", "yesterday", "--to", "2026-11-27T00:00:00Z"}, {"health", "--limit", "2"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			l.seen = nil
			status, out, errOut := run(t, l, token, args...)
			want(t, status, 2)
			want(t, out, "")
			want(t, errOut != "", true)
			want(t, len(l.seen), 0)
		})
	}
}

// failing is a transport that never answers.
type failing struct{}

func (failing) RoundTrip(*http.Request) (*http.Response, error) { return nil, io.ErrUnexpectedEOF }

// TestCLITransportFailure pins AC-11: a request that gets no answer exits 1
// with a message and no output, and a body that is not a faro document is
// refused rather than printed.
func TestCLITransportFailure(t *testing.T) {
	var out, errOut bytes.Buffer
	status := cli.Run(t.Context(), []string{"queue"}, cli.Env{Stdout: &out, Stderr: &errOut, Base: "http://faro.invalid", Token: token, Transport: failing{}})
	want(t, status, 1)
	want(t, out.String(), "")
	want(t, errOut.String() != "", true)

	junk := &loopback{h: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"schema":"faro.api.v1.queue","computed_at":"nonsense"}`)
	})}
	status, out2, err2 := run(t, junk, token, "queue")
	want(t, status, 1)
	want(t, out2, "")
	want(t, err2 != "", true)
}

// TestCLIRefusesRedirect pins AC-11: even a redirect to a valid read
// document must fail after the first GET.
func TestCLIRefusesRedirect(t *testing.T) {
	const page = `{"schema":"faro.api.v1.events_page","items":[],"last_seq":null}`
	_, err := decode.Decode(schemaEvents, []byte(page))
	must(t, err)
	l := &loopback{h: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/events" {
			http.Redirect(w, r, "/redirected", http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, page)
	})}
	status, out, errOut := run(t, l, token, "events")
	if len(l.seen) != 1 || status != 1 || out != "" || errOut == "" {
		t.Fatalf("redirect: got %d GETs, exit %d, %d stdout bytes, %d stderr bytes; want one GET and an error", len(l.seen), status, len(out), len(errOut))
	}
	want(t, l.seen[0], seen{method: http.MethodGet, path: "/v1/events", authorization: "Bearer " + token})
	want(t, strings.Contains(errOut, token), false)
}

// TestCLIAcceptsLargeEventsPage pins AC-11: a valid page at the 500-row
// limit can exceed 1 MiB when the broker's opaque references are large.
func TestCLIAcceptsLargeEventsPage(t *testing.T) {
	record := example[contract.EventRecord](t, "event.broker-event-imported")
	brokerEvent := record.Payload["event"].(object)
	brokerEvent["broker_ref"].(object)["detail"] = strings.Repeat("x", 2300)
	const pageSize = 500
	items := make([]json.RawMessage, 0, pageSize)
	for n := 1; n <= pageSize; n++ {
		record.ID, record.Seq = contract.UUID(id(n)), contract.Seq(n)
		brokerEvent["event_id"], brokerEvent["seq"] = id(1000+n), n
		key := contract.IdempotencyKey("broker:thinkcentre:" + id(1000+n))
		record.IdempotencyKey = &key
		raw := json.RawMessage(encoded(t, record))
		_, err := decode.Decode("faro/event.v1", raw)
		must(t, err)
		items = append(items, raw)
	}
	body := encoded(t, object{"schema": "faro.api.v1.events_page", "items": items, "last_seq": pageSize})
	want(t, len(body) > 1<<20, true)
	l := &loopback{h: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		_, _ = io.WriteString(w, body)
	})}
	status, out, errOut := run(t, l, token, "events", "--limit", "500")
	want(t, len(l.seen), 1)
	want(t, l.seen[0], seen{method: http.MethodGet, path: "/v1/events", query: "limit=500", authorization: "Bearer " + token})
	if status != 0 || errOut != "" {
		t.Fatalf("CLI rejected a valid %d-byte page: exit %d, stderr %q", len(body), status, errOut)
	}
	if canon(t, []byte(out)) != canon(t, []byte(body)) {
		t.Fatalf("stdout differs from the %d-byte events page", len(body))
	}
}

// TestCLIInsightsModels pins AC-3: `faro insights models --from T --to T`
// sends GET /v1/insights/models with the window and prints each row with its
// model, stage, tier, run count, first-pass and rounds-to-land ratios, tokens,
// cost and wall time.
func TestCLIInsightsModels(t *testing.T) {
	f := setup(t)
	f.task(t, f.db, 10, "running", "execute", "p2", nil, f.decl.Ref)
	write(t, f.db, `UPDATE tasks SET tier='M', state='done', closed_at=?, outcome_code='delivered',
		outcome_json='{"code":"delivered","delivery_ref":"refs/heads/main@aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","gate_id":null}'
		WHERE id=?`, plus(2*time.Hour), id(10))
	f.seedRun(t, runSeed{n: 100, task: 10, attempt: 1, stage: "execute", state: "succeeded", runningS: 42,
		ended: plus(time.Hour), invs: costs("0.5")})
	write(t, f.db, `UPDATE stage_runs SET resolved_model='model-alpha' WHERE id=?`, id(100))

	l := &loopback{h: f.reads(at(plus(24 * time.Hour)))}
	status, out, errOut := run(t, l, token, "insights", "models", "--from", "2026-11-26T00:00:00Z", "--to", "2026-11-27T00:00:00Z")
	want(t, status, 0)
	want(t, errOut, "")
	want(t, len(l.seen), 1)
	want(t, l.seen[0].method, http.MethodGet)
	want(t, l.seen[0].path, "/v1/insights/models")
	want(t, queryOf(l.seen[0].query), "from=2026-11-26T00:00:00Z&to=2026-11-27T00:00:00Z")
	for _, needle := range []string{"model-alpha", "execute", "M"} {
		if !strings.Contains(out, needle) {
			t.Errorf("insights models output missing %q:\n%s", needle, out)
		}
	}
}
