package step12_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Shiftuia/faro/cli"
	"github.com/Shiftuia/faro/contract"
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
// on stderr, and exits 0.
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
		{[]string{"task", "list"}, "/v1/tasks", ""},
		{[]string{"task", "list", "--state", "queued", "--limit", "2", "--before-seq", "9999"}, "/v1/tasks", "before_seq=9999&limit=2&state=queued"},
		{[]string{"task", "show", task}, "/v1/tasks/" + task, ""},
		{[]string{"stage-run", "show", runID}, "/v1/stage-runs/" + runID, ""},
		{[]string{"queue"}, "/v1/queue", ""},
		{[]string{"events"}, "/v1/events", ""},
		{[]string{"events", "--since", "2", "--task", task, "--limit", "3"}, "/v1/events", "limit=3&since=2&task=" + task},
		{[]string{"insights", "cost", "--from", "2026-11-26T00:00:00Z", "--to", "2026-11-27T00:00:00Z"}, "/v1/insights/cost", window},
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
	args := []string{"task", "list", "--limit", "2"}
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
		args = []string{"task", "list", "--limit", "2", "--before-seq", page["next_before_seq"].(json.Number).String()}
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
		{"insights"}, {"insights", "cost"}, {"insights", "bogus", "--from", "2026-11-26T00:00:00Z", "--to", "2026-11-27T00:00:00Z"},
		{"insights", "cost", "--from", "yesterday", "--to", "2026-11-27T00:00:00Z"}, {"health", "--limit", "2"},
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

var _ contract.UUID
