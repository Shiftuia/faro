package step7_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptrace"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/contract"
)

func TestSlotsDaemon(t *testing.T) {
	binary := buildSlotsDaemon(t)
	t.Run("SubmitObserveRelease", func(t *testing.T) {
		d := newSlotsDaemon(t, binary)
		d.start(t)
		testSlotsLifecycle(t, newSlotsHarness(t, d))
	})
	t.Run("LostSubmitLookup", func(t *testing.T) {
		d := newSlotsDaemon(t, binary)
		d.start(t)
		testSlotsLookup(t, newSlotsHarness(t, d))
	})
	t.Run("L-8", func(t *testing.T) {
		d := newSlotsDaemon(t, binary)
		d.start(t)
		testSlotsWatcher(t, newSlotsHarness(t, d))
	})
	t.Run("ZeroCPUTokensDoesNotBlock", func(t *testing.T) {
		d := newSlotsDaemon(t, binary)
		d.start(t)
		testSlotsZeroCPUTokens(t, newSlotsHarness(t, d))
	})
}

// AC-3. Observe a real queued lease grant after capacity becomes available,
// hand it to the worker fixture, and settle a release through the port.
func testSlotsLifecycle(t *testing.T, s *slotsHarness) {
	s.switchCPU(t, 1)
	blocker := s.prepare(t, "slots-blocker")
	s.pass(t)
	s.pass(t)
	held := s.capacity(t, blocker)
	equal(t, held.Status, contract.BrokerStatusHeld)
	s.reportStarted(t, blocker)

	cmd := s.prepare(t, "slots-lifecycle")
	s.pass(t)
	s.pass(t)
	waiting := s.capacity(t, cmd)
	equal(t, waiting.Status, contract.BrokerStatusWaiting)
	leaseID := s.lease(t, cmd)
	stopBlocker := s.cancel(t, blocker)
	s.pass(t)
	equal(t, s.capacity(t, blocker).Status, contract.BrokerStatusHeld)
	equal(t, s.capacity(t, cmd).Status, contract.BrokerStatusWaiting)
	s.reportQuiesced(t, stopBlocker)
	s.pass(t)

	slotsWait(t, "queued lease grant", func() bool {
		s.pass(t)
		return s.capacity(t, cmd).Status == contract.BrokerStatusHeld
	})
	grant := s.capacity(t, cmd)
	equal(t, grant.Version > waiting.Version, true)
	equal(t, s.lease(t, cmd), leaseID)
	s.reportStarted(t, cmd)
	stop := s.cancel(t, cmd)
	s.pass(t)
	equal(t, s.capacity(t, cmd).Status, contract.BrokerStatusHeld)
	s.reportQuiesced(t, stop)
	s.pass(t)
	released := s.capacity(t, cmd)
	equal(t, released.Status, contract.BrokerStatusEnded)
	equal(t, released.Settled, true)
	equal(t, released.Version > grant.Version, true)
	equal(t, s.lease(t, cmd), leaseID)
	equal(t, s.remoteLease(t, leaseID).State, "released")
}

func (s *slotsHarness) capacity(t *testing.T, cmd contract.CommandRecord) *broker.Observation {
	t.Helper()
	run, err := s.engine.BrokerRun(t.Context(), *cmd.StageRunID)
	must(t, err)
	if run.Capacity == nil {
		t.Fatalf("run %s has no capacity observation", run.ID)
	}
	return run.Capacity
}

func (s *slotsHarness) remoteLease(t *testing.T, leaseID string) slotsLease {
	t.Helper()
	return slotsHTTP[slotsLease](t, s.daemon.client, http.MethodGet, submit+"/"+leaseID,
		s.sessions(t).Current.Secret, "", http.StatusOK)
}

// AC-3. Lose a committed submit reply, end its real session, and recover the
// original reservation with a lookup using that session's credentials.
func testSlotsLookup(t *testing.T, s *slotsHarness) {
	old := s.sessions(t).Current
	dropped := make(chan slotsLease, 1)
	lookup := make(chan slotsLease, 1)
	var posts, creations atomic.Int32
	cmd := s.prepare(t, "slots-lost-submit")
	s.intercept(func(req *http.Request) (*http.Response, error) {
		resp, err := s.daemon.client.RoundTrip(req)
		if err != nil {
			return nil, err
		}
		switch {
		case req.Method == http.MethodPost && req.URL.Path == submit:
			posts.Add(1)
			if resp.StatusCode == http.StatusCreated {
				creations.Add(1)
				got, err := slotsBuffer(resp)
				_ = resp.Body.Close()
				if err != nil {
					return nil, err
				}
				dropped <- got
				return nil, io.ErrUnexpectedEOF
			}
		case req.URL.Path == "/v1/sessions/"+old.ID+"/lease":
			if req.URL.Query().Get("request_id") != string(cmd.ID) ||
				req.Header.Get("Authorization") != "Bearer "+old.Secret {
				t.Error("lookup did not use the original request and session credentials")
			}
			if resp.StatusCode == http.StatusOK {
				got, err := slotsBuffer(resp)
				if err != nil {
					_ = resp.Body.Close()
					return nil, err
				}
				lookup <- got
			}
		}
		return resp, nil
	})
	s.pass(t)
	s.pass(t)
	original := slotsReceive(t, "committed submit reply", dropped)
	equal(t, original.State, "granted")
	equal(t, value[int](t, s.peer, "SELECT broker_status IS NULL FROM stage_runs WHERE id=?", *cmd.StageRunID), 1)

	slotsHTTP[object](t, s.daemon.client, http.MethodPost, "/v1/sessions/"+old.ID+"/close",
		old.Secret, `{"outcome":"success"}`, http.StatusOK)
	s.pass(t) // The old session's real 410 tells Faro to rotate immediately.
	s.waitSession(t, old.ID)
	s.pass(t)
	ended := slotsReceive(t, "lookup of the original lease", lookup)
	equal(t, ended.ID, original.ID)
	equal(t, ended.State, "released")
	equal(t, ended.Rev > original.Rev, true)
	equal(t, s.lease(t, cmd), original.ID)
	observed := s.capacity(t, cmd)
	equal(t, observed.Status, contract.BrokerStatusLost)
	equal(t, observed.Settled, true)
	equal(t, observed.Version, ended.Rev)
	equal(t, posts.Load(), int32(2))
	equal(t, creations.Load(), int32(1))
}

// L-8. The real SSE transition races a long poll through the Unix socket. The
// poll's terminal reply is held, so a read the event triggered applies the loss;
// the watcher then stops polling the terminal lease, so the held reply is cut
// off and the checks see Faro's final state. Reply orders, read failures and
// their alerts are in TestSSEFetchesLeaseView.
func testSlotsWatcher(t *testing.T, s *slotsHarness) {
	cmd := s.prepare(t, "slots-watcher")
	pollSent := make(chan string, 1)
	pollCtx := make(chan context.Context, 1)
	pollReply, eventReply := make(chan slotsLease, 1), make(chan slotsLease, 1)
	pollDone := make(chan struct{})
	sendPoll := slotsGate(t)
	var firstPoll atomic.Bool
	s.intercept(func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodGet || !strings.HasPrefix(req.URL.Path, submit+"/") {
			return s.daemon.client.RoundTrip(req)
		}
		isPoll := req.URL.Query().Get("wait_s") != ""
		first := isPoll && firstPoll.CompareAndSwap(false, true)
		if first {
			pollCtx <- req.Context()
			req = req.WithContext(httptrace.WithClientTrace(req.Context(), &httptrace.ClientTrace{
				WroteRequest: func(info httptrace.WroteRequestInfo) {
					if info.Err == nil {
						select {
						case pollSent <- req.URL.Query().Get("since_rev"):
						default:
						}
					}
				},
			}))
			defer close(pollDone)
		}
		resp, err := s.daemon.client.RoundTrip(req)
		if err != nil || resp.StatusCode != http.StatusOK {
			return resp, err
		}
		got, err := slotsBuffer(resp)
		if err != nil {
			_ = resp.Body.Close()
			return nil, err
		}
		switch {
		case first:
			pollReply <- got
			<-sendPoll
		case !isPoll && got.State == "released":
			select {
			case eventReply <- got:
			default:
			}
		}
		return resp, nil
	})
	s.pass(t)
	s.pass(t)
	grant := s.capacity(t, cmd)
	equal(t, slotsReceive(t, "long poll sent on the Unix socket", pollSent), strconv.Itoa(grant.Version))
	owner := s.sessions(t).Current
	slotsHTTP[object](t, s.daemon.client, http.MethodPost, "/v1/sessions/"+owner.ID+"/close",
		owner.Secret, `{"outcome":"success"}`, http.StatusOK)
	terminal := s.remoteLease(t, s.lease(t, cmd))
	equal(t, terminal.State, "released")
	equal(t, terminal.Rev > grant.Version, true)
	equal(t, slotsReceive(t, "real terminal long-poll reply", pollReply), terminal)
	equal(t, slotsReceive(t, "event-triggered GET while the poll is outstanding", eventReply), terminal)
	slotsWait(t, "lease loss applied to the starting run", func() bool {
		return s.capacity(t, cmd).Version == terminal.Rev
	})
	held := slotsReceive(t, "held long poll's context", pollCtx)
	slotsReceive(t, "watcher stops polling the terminal lease", held.Done())
	close(sendPoll)
	slotsReceive(t, "held poll reply returned", pollDone)
	got := s.capacity(t, cmd)
	equal(t, got.Status, contract.BrokerStatusLost)
	equal(t, got.Settled, true)
	equal(t, got.Version, terminal.Rev)
	equal(t, value[string](t, s.peer, "SELECT state||'/'||stop_cause FROM stage_runs WHERE id=?", *cmd.StageRunID),
		"stopping/capacity_lost")
	equal(t, value[int](t, s.peer, `SELECT count(*) FROM outbox WHERE stage_run_id=? AND kind='stop_job'`, *cmd.StageRunID), 1)
	equal(t, value[int](t, s.peer, `SELECT count(*) FROM events WHERE stage_run_id=? AND kind='stage_run.capacity_observed'
		AND json_extract(payload_json,'$.capacity.version')=?`, *cmd.StageRunID, terminal.Rev), 1)
}

func slotsGate(t *testing.T) chan struct{} {
	t.Helper()
	ch := make(chan struct{})
	// The scenario may stop early while an adapter goroutine has a reply held.
	t.Cleanup(func() {
		select {
		case <-ch:
		default:
			close(ch)
		}
	})
	return ch
}

// AC-1, AC-2: against the pinned hostres daemon with 1 CPU token, a 0-token lease is requested as 0,
// granted with threads = 1 and HOSTRES_CPU = "0" even while the sole CPU token is held, and while
// still held does not block a waiting 1-token request from being granted once the first 1-token
// lease releases.
func testSlotsZeroCPUTokens(t *testing.T, s *slotsHarness) {
	s.switchCPU(t, 1)

	// Hold the host's only CPU token.
	one1 := s.prepare(t, "slots-one-token-1")
	s.pass(t)
	s.pass(t)
	equal(t, s.capacity(t, one1).Status, contract.BrokerStatusHeld)
	s.reportStarted(t, one1)

	// A 0-token remote-check host share is requested as 0 and granted while the 1 CPU token is held.
	zero := s.prepare(t, "slots-zero-host-share")
	zero.Payload["job"].(object)["capacity"].(object)["host"] = object{"cpu_tokens": 0, "mem_mib": 512}
	exec(t, s.peer, "UPDATE outbox SET payload_json=? WHERE id=?", encode(t, zero.Payload), zero.ID)
	s.pass(t)
	s.pass(t)
	equal(t, s.capacity(t, zero).Status, contract.BrokerStatusHeld)
	rawLease := slotsHTTP[object](t, s.daemon.client, http.MethodGet, submit+"/"+s.lease(t, zero),
		s.sessions(t).Current.Secret, "", http.StatusOK)
	req := rawLease["request"].(object)
	grant := rawLease["grant"].(object)
	env := grant["env"].(object)
	equal(t, req["cpu_tokens"], any(float64(0)))
	equal(t, req["mem_mib"], any(float64(512)))
	equal(t, grant["threads"], any(float64(1)))
	equal(t, env["HOSTRES_CPU"], any("0"))
	equal(t, env["OMP_NUM_THREADS"], any("1"))
	s.reportStarted(t, zero)

	// A second 1-token request waits behind one1, confirming the 1-token CPU cap is active.
	one2 := s.prepare(t, "slots-one-token-2")
	s.pass(t)
	s.pass(t)
	equal(t, s.capacity(t, one2).Status, contract.BrokerStatusWaiting)

	// Releasing one1 while zero stays held lets one2 be granted: zero does not block on tokens.
	s.reportQuiesced(t, s.cancel(t, one1))
	s.pass(t)
	slotsWait(t, "1-token grant while 0-token lease stays held", func() bool {
		s.pass(t)
		return s.capacity(t, one2).Status == contract.BrokerStatusHeld
	})
	equal(t, s.capacity(t, zero).Status, contract.BrokerStatusHeld)
}
