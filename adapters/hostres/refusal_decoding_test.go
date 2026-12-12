package hostres

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
	wire "github.com/Shiftuia/hostres/contractv1"
)

// refusalFake answers every call under one scripted reply, serving health as
// the real broker does, and records what was asked.
type refusalFake struct {
	t      *testing.T
	mu     sync.Mutex
	status int
	body   string
	calls  []string
}

func (f *refusalFake) RoundTrip(r *http.Request) (*http.Response, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, r.Method+" "+r.URL.Path)
	status, body := f.status, f.body
	if r.URL.Path == "/v1/health" {
		raw, err := json.Marshal(fixture(f.t, "health"))
		if err != nil {
			return nil, err
		}
		status, body = http.StatusOK, string(raw)
	}
	header := http.Header{}
	header.Set(wire.VersionHeader, wire.WireVersion)
	return &http.Response{StatusCode: status, Header: header, Body: io.NopCloser(strings.NewReader(body))}, nil
}

func (f *refusalFake) asked(call string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.calls {
		if c == call {
			return true
		}
	}
	return false
}

// errorBody encodes a hostres error reply and checks it against the pinned schema,
// so the cases below differ from a real refusal only in what they name.
func errorBody(t *testing.T, fields map[string]any) string {
	t.Helper()
	raw, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := wire.Decode("error.schema.json", raw); err != nil {
		t.Fatalf("fixture is not a pinned error reply: %v", err)
	}
	return string(raw)
}

func refusalRun(t *testing.T) Run {
	t.Helper()
	run := intent(t, "run-refused", contract.StageRunStateStarting, "refused-request")
	hold := 60
	run.Job = &contract.Job{}
	run.stored = &wire.LeaseRequest{
		RequestID: "refused-request", Class: wire.ClassWork, CPUTokens: 1, MemMiB: 64, GPU: wire.GPUNone, MaxHoldS: &hold,
	}
	return run
}

// alertLog records the alerts a decision raised; every other call panics on the
// nil interface.
type alertLog struct {
	fakeState
	mu     sync.Mutex
	raised []contract.AlertKind
}

func (s *alertLog) RaiseAlert(_ context.Context, kind contract.AlertKind, _ string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.raised = append(s.raised, kind)
	return nil
}

// INV-20: a reply that does not decode as a hostres error is no answer. It must
// not read as a refusal that settles the intent, whatever status it carries.
func TestAnErrorReplyThatDoesNotDecodeIsNotARefusal(t *testing.T) {
	for _, tc := range []struct{ name, body string }{
		{"truncated-json", `{"code":`},
		{"missing-required-fields", `{"code":"lease_rejected"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp := &http.Response{
				StatusCode: http.StatusUnprocessableEntity, Header: http.Header{wire.VersionHeader: {wire.WireVersion}},
				Body: io.NopCloser(strings.NewReader(tc.body)),
			}
			err := replyError(resp)
			var r *refusal
			if err == nil || errors.As(err, &r) || definitive(err) {
				t.Fatalf("replyError = %v, want an undecoded failure that a retry may follow", err)
			}
		})
	}
}

// A truncated or incomplete 422 reaches the writer as a retry: no
// broker_contract alert is raised and the intent is left in place.
func TestSettleRetriesAnUndecodedRefusalAndRecordsADecodedOne(t *testing.T) {
	complete := errorBody(t, map[string]any{
		"code": "lease_rejected", "message": "request exceeds capacity",
		"lease_id": "0193a6f2-5555-7aaa-8bbb-ccccdddd0050", "lease_state": "rejected", "end_reason": "infeasible",
	})
	for _, tc := range []struct {
		name, body string
		alerts     int
	}{
		{"truncated-json", `{"code":`, 0},
		{"missing-required-fields", `{"code":"lease_rejected"}`, 0},
		{"decoded", complete, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := &refusalFake{t: t, status: http.StatusUnprocessableEntity, body: tc.body}
			state := &alertLog{}
			m := newTestManager(t, state, server)
			m.cfg.AlertAfterS = 3600
			run := refusalRun(t)
			gen, _, err := m.probe(t.Context(), run, true)
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
			defer cancel()
			o := &outage{m: m, run: run.StageRunID}
			outcome, settled := m.settle(ctx, o, gen, err)
			state.mu.Lock()
			raised := len(state.raised)
			state.mu.Unlock()
			if raised != tc.alerts {
				t.Fatalf("raised %d alerts, want %d", raised, tc.alerts)
			}
			if tc.alerts == 0 && (outcome != "" || !errors.Is(settled, context.DeadlineExceeded)) {
				t.Fatalf("settle = %q, %v, want the command to keep retrying", outcome, settled)
			}
			if tc.alerts == 1 && outcome != OutcomeRejected {
				t.Fatalf("settle = %q, %v, want %q", outcome, settled, OutcomeRejected)
			}
		})
	}
}

// INV-20: an ended session is concluded only from a decoded 410; anything else
// retries the same session and never looks the request up elsewhere.
func TestSubmitTombstoneRequiresDecodedStatus410(t *testing.T) {
	ended := errorBody(t, map[string]any{"code": "session_ended", "message": "ended", "session_end_reason": "ttl_elapsed"})
	for _, tc := range []struct {
		name   string
		status int
		body   string
		ended  bool
	}{
		{"wrong-status", http.StatusServiceUnavailable, ended, false},
		{"malformed-body", http.StatusGone, `{"code":"session_ended"}`, false},
		{"decoded-410", http.StatusGone, ended, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := &refusalFake{t: t, status: tc.status, body: tc.body}
			m := newTestManager(t, &fakeState{}, server)
			_, _, err := m.probe(t.Context(), refusalRun(t), true)
			if got := errors.Is(err, errSessionEnded); got != tc.ended {
				t.Fatalf("probe = %v, session ended = %v, want %v", err, got, tc.ended)
			}
			m.mu.Lock()
			dead := m.dead[testSession]
			m.mu.Unlock()
			if dead != tc.ended || server.asked("GET /v1/sessions/"+testSession+"/lease") {
				t.Fatalf("session recorded dead = %v, lookup asked = %v", dead, !tc.ended)
			}
		})
	}
}

// INV-20: absence is concluded only from a decoded 404 unknown_lease, and a
// request is never submitted again on any other answer.
func TestLookupAbsenceRequiresDecodedStatus404(t *testing.T) {
	unknown := errorBody(t, map[string]any{"code": "unknown_lease", "message": "no lease"})
	for _, tc := range []struct {
		name   string
		status int
		body   string
		absent bool
	}{
		{"wrong-status", http.StatusServiceUnavailable, unknown, false},
		{"malformed-body", http.StatusNotFound, `{"code":"unknown_lease"}`, false},
		{"decoded-404", http.StatusNotFound, unknown, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := &refusalFake{t: t, status: tc.status, body: tc.body}
			m := newTestManager(t, &fakeState{}, server)
			_, _, err := m.probe(t.Context(), refusalRun(t), false)
			if got := errors.Is(err, errAbsent); got != tc.absent {
				t.Fatalf("probe = %v, absent = %v, want %v", err, got, tc.absent)
			}
			if server.asked("POST /v1/leases") {
				t.Fatal("a lookup submitted the request again")
			}
		})
	}
}

// A release is read as a tombstone only from a decoded 410; any other answer is
// retried until the release is confirmed.
func TestReleaseTombstoneRequiresDecodedStatus410(t *testing.T) {
	expired := errorBody(t, map[string]any{
		"code": "lease_expired", "message": "expired",
		"lease_id": "0193a6f2-5555-7aaa-8bbb-ccccdddd0050", "lease_state": "expired", "end_reason": "session_expired",
	})
	for _, tc := range []struct {
		name      string
		status    int
		body      string
		tombstone bool
	}{
		{"wrong-status", http.StatusServiceUnavailable, expired, false},
		{"malformed-body", http.StatusGone, `{"code":"lease_expired"}`, false},
		{"decoded-410", http.StatusGone, expired, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := &refusalFake{t: t, status: tc.status, body: tc.body}
			m := newTestManager(t, &fakeState{}, server)
			err := m.release(t.Context(), testSession, "0193a6f2-5555-7aaa-8bbb-ccccdddd0050")
			if err == nil {
				t.Fatal("release succeeded on a refusal")
			}
			if endedOtherwise(err) != tc.tombstone || definitive(err) != tc.tombstone {
				t.Fatalf("release = %v, tombstone = %v, definitive = %v, want both %v", err, endedOtherwise(err), definitive(err), tc.tombstone)
			}
		})
	}
}
