package hostres

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/contract"
	wire "github.com/Shiftuia/hostres/contractv1"
)

const (
	testSession = "0193a5d0-0001-7000-8000-00000000fa20"
	testSecret  = "0193a5d0000170008000" + "00000000fa20"
)

// fakeState answers only what these cases read; any other call panics on the nil
// interface.
type fakeState struct {
	State
	runs []Run
}

func (s *fakeState) OpenHostresIntents(context.Context) ([]Run, error) { return s.runs, nil }
func (s *fakeState) HostresCursor(context.Context, string) (Cursor, bool, error) {
	return Cursor{HostID: "macbook"}, true, nil
}
func (s *fakeState) HostresRun(_ context.Context, id contract.UUID) (Run, error) {
	for _, run := range s.runs {
		if run.StageRunID == id {
			return run, nil
		}
	}
	panic("unknown run " + string(id))
}

// hostresFake is the part of hostres a session's leases exercise: it replies with
// the step7 fixtures, shaped to the lease asked about.
type hostresFake struct {
	t  *testing.T
	mu sync.Mutex
	// byRequest maps a request id to its lease id; state is each lease's state.
	byRequest map[string]string
	state     map[string]string
	released  []string
	submits   int
	heartbeat int
	// block, when set, holds every lease read until it closes or the call ends.
	block chan struct{}
}

func fixture(t *testing.T, name string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "acceptance", "step7", "testdata", name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func (h *hostresFake) lease(id, request string) map[string]any {
	v := fixture(h.t, "granted")
	v["lease_id"], v["session_id"], v["state"] = id, testSession, h.state[id]
	v["request"].(map[string]any)["request_id"] = request
	return v
}

func (h *hostresFake) reply(status int, schema string, v any) (*http.Response, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	if _, err := wire.Decode(schema+".schema.json", raw); err != nil {
		h.t.Errorf("fixture %s: %v", schema, err)
	}
	header := http.Header{}
	header.Set(wire.VersionHeader, wire.WireVersion)
	return &http.Response{StatusCode: status, Header: header, Body: io.NopCloser(strings.NewReader(string(raw)))}, nil
}

func (h *hostresFake) RoundTrip(r *http.Request) (*http.Response, error) {
	h.mu.Lock()
	block := h.block
	h.mu.Unlock()
	if block != nil && strings.HasPrefix(r.URL.Path, "/v1/leases/") {
		select {
		case <-block:
		case <-r.Context().Done():
			return nil, r.Context().Err()
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	switch {
	case r.URL.Path == "/v1/health":
		return h.reply(http.StatusOK, "health", fixture(h.t, "health"))
	case r.URL.Path == "/v1/leases":
		h.submits++
		h.t.Error("a lease was submitted")
	case len(parts) == 4 && parts[3] == "heartbeat":
		h.heartbeat++
		leases := []any{}
		for id, state := range h.state {
			leases = append(leases, map[string]any{"lease_id": id, "seq": 1, "state": state, "rev": 1})
		}
		return h.reply(http.StatusOK, "heartbeat-response", map[string]any{
			"session_id": testSession, "ttl_s": 15, "state": "active", "leases": leases,
			"expires_at": time.Now().Add(15 * time.Second).UTC().Format(time.RFC3339Nano),
		})
	case len(parts) == 4 && parts[3] == "lease":
		id, ok := h.byRequest[r.URL.Query().Get("request_id")]
		if !ok {
			return h.reply(http.StatusNotFound, "error", map[string]any{"code": "unknown_lease", "message": "never received"})
		}
		return h.reply(http.StatusOK, "lease", h.lease(id, r.URL.Query().Get("request_id")))
	case len(parts) == 4 && parts[3] == "release":
		h.released = append(h.released, parts[2])
		h.state[parts[2]] = "released"
		receipt := fixture(h.t, "receipt")
		receipt["lease_id"] = parts[2]
		return h.reply(http.StatusOK, "release-receipt", receipt)
	case len(parts) == 3 && parts[1] == "leases":
		for request, id := range h.byRequest {
			if id == parts[2] {
				return h.reply(http.StatusOK, "lease", h.lease(id, request))
			}
		}
	}
	h.t.Errorf("unexpected request %s %s", r.Method, r.URL)
	return nil, io.ErrUnexpectedEOF
}

func newTestManager(t *testing.T, state State, server http.RoundTripper) *Manager {
	t.Helper()
	cfg := contract.Config{Hostres: &contract.ConfigHostres{
		TimeoutS: 30, SessionsFile: contract.AbsPath(filepath.Join(t.TempDir(), "sessions.json")),
	}}
	m := New(state, cfg, server)
	m.host = "macbook"
	m.file.Current = session{ID: testSession, Secret: testSecret}
	return m
}

func newFake(t *testing.T, leases map[string]string) *hostresFake {
	h := &hostresFake{t: t, byRequest: map[string]string{}, state: map[string]string{}}
	for request, id := range leases {
		h.byRequest[request], h.state[id] = id, "granted"
	}
	return h
}

func briefs(t *testing.T, server *hostresFake) []wire.LeaseBrief {
	t.Helper()
	var listed []any
	for id, state := range server.state {
		listed = append(listed, map[string]any{"lease_id": id, "seq": 1, "state": state, "rev": 1})
	}
	raw, err := json.Marshal(listed)
	if err != nil {
		t.Fatal(err)
	}
	var out []wire.LeaseBrief
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func intent(t *testing.T, id string, state contract.StageRunState, request string) Run {
	t.Helper()
	ref, err := json.Marshal(reference{RequestID: request, SessionID: testSession})
	if err != nil {
		t.Fatal(err)
	}
	return Run{StageRunID: contract.UUID(id), State: state, SessionID: testSession, RequestID: request, ref: ref}
}

// A run that ended with a request unanswered holds a request id in the database
// for good, which the incident left behind: its grant belongs to nobody, while a
// live run's intent still keeps its own.
func TestStartupReleasesTheGrantOfAnEndedRunAndKeepsALiveRunsIntent(t *testing.T) {
	server := newFake(t, map[string]string{"live": "0193a6f2-5555-7aaa-8bbb-ccccdddd0001", "dead": "0193a6f2-5555-7aaa-8bbb-ccccdddd0002", "orphan": "0193a6f2-5555-7aaa-8bbb-ccccdddd0003"})
	state := &fakeState{runs: []Run{
		intent(t, "run-live", contract.StageRunStateStarting, "live"),
		intent(t, "run-dead", contract.StageRunStateFailed, "dead"),
	}}
	m := newTestManager(t, state, server)
	if err := m.reclaim(t.Context(), briefs(t, server)); err != nil {
		t.Fatal(err)
	}
	if len(server.released) != 2 || server.state["0193a6f2-5555-7aaa-8bbb-ccccdddd0002"] != "released" || server.state["0193a6f2-5555-7aaa-8bbb-ccccdddd0003"] != "released" ||
		server.state["0193a6f2-5555-7aaa-8bbb-ccccdddd0001"] != "granted" {
		t.Fatalf("released %v, states %v: want the ended run's and the orphan's leases only", server.released, server.state)
	}
}

// The capacity pass of an ended run whose request was never answered finds the
// request by lookup, gives back what it obtained, never submits it again, and
// answers that nothing is held, which is what lets the engine settle it.
func TestReleaseOfAnEndedRunsUnansweredRequestLooksItUpAndGivesItBack(t *testing.T) {
	for name, leases := range map[string]map[string]string{
		"granted":        {"dead": "0193a6f2-5555-7aaa-8bbb-ccccdddd0002"},
		"never received": {},
	} {
		t.Run(name, func(t *testing.T) {
			server := newFake(t, leases)
			run := intent(t, "run-dead", contract.StageRunStateFailed, "dead")
			m := newTestManager(t, &fakeState{runs: []Run{run}}, server)
			close(m.ready)
			observed, err := m.Release(t.Context(), run.StageRunID, run.ref)
			if err != nil {
				t.Fatal(err)
			}
			if observed.Status != contract.BrokerStatusEnded || !observed.Settled {
				t.Fatalf("answered %+v, want ended and settled", observed)
			}
			if want := len(leases); len(server.released) != want {
				t.Fatalf("released %v, want %d", server.released, want)
			}
		})
	}
}

// Reclaim runs beside the keeper: a lookup that takes longer than the session's
// TTL must not stop the heartbeats that keep a live run's capacity.
func TestHeartbeatsContinueWhileReclaimWaitsOnHostres(t *testing.T) {
	server := newFake(t, map[string]string{"orphan": "0193a6f2-5555-7aaa-8bbb-ccccdddd0003"})
	server.block = make(chan struct{})
	m := newTestManager(t, &fakeState{}, server)
	ctx, cancel := context.WithCancel(t.Context())
	var wg sync.WaitGroup
	wg.Go(func() { m.keepSession(ctx) })
	wg.Go(func() { m.reclaimer(ctx) })
	defer func() { cancel(); wg.Wait() }()

	deadline := time.After(15 * time.Second)
	for {
		server.mu.Lock()
		beats := server.heartbeat
		server.mu.Unlock()
		if beats >= 2 {
			break
		}
		select {
		case <-deadline:
			t.Fatalf("%d heartbeats while the lookup waited, want 2: the keeper waited for it", beats)
		case <-time.After(50 * time.Millisecond):
		}
	}
	close(server.block)
	deadline = time.After(10 * time.Second)
	for !m.reclaimed.Load() {
		select {
		case <-deadline:
			t.Fatal("the orphan was never given back")
		case <-time.After(50 * time.Millisecond):
		}
	}
	if len(server.released) != 1 {
		t.Fatalf("released %v, want the orphan once", server.released)
	}
}

var _ broker.Broker = (*Manager)(nil)
