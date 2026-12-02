package step7_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/livewait"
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
	for _, order := range []string{"duplicate", "older", "failed-read"} {
		t.Run("L-8/"+order, func(t *testing.T) {
			d := newSlotsDaemon(t, binary)
			d.start(t)
			testSlotsWatcher(t, newSlotsHarness(t, d), order)
		})
	}
	t.Run("R-9", func(t *testing.T) {
		testSlotsReset(t, newSlotsDaemon(t, binary))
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

// L-8. The real SSE transition races a long poll through the Unix socket.
// Both paths read the lease from hostres. Hold their replies independently.
func testSlotsWatcher(t *testing.T, s *slotsHarness, order string) {
	cmd := s.prepare(t, "slots-watcher")
	pollSent := make(chan string, 1)
	oldReply, eventReply := make(chan slotsLease, 1), make(chan slotsLease, 1)
	pollDone := make(chan struct{})
	sendPoll, sendEvent := slotsGate(t), slotsGate(t)
	var firstPoll, firstEvent atomic.Bool
	s.intercept(func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodGet || !strings.HasPrefix(req.URL.Path, submit+"/") {
			return s.daemon.client.RoundTrip(req)
		}
		isPoll := req.URL.Query().Get("wait_s") != ""
		first := isPoll && firstPoll.CompareAndSwap(false, true)
		if first {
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
			oldReply <- got
			<-sendPoll
		case !isPoll && got.State == "released" && firstEvent.CompareAndSwap(false, true):
			eventReply <- got
			<-sendEvent
			if order == "failed-read" {
				_ = resp.Body.Close()
				return nil, io.ErrUnexpectedEOF
			}
		}
		return resp, nil
	})
	s.pass(t)
	s.pass(t)
	grant := s.capacity(t, cmd)
	path := submit + "/" + s.lease(t, cmd)
	equal(t, slotsReceive(t, "long poll sent on the Unix socket", pollSent), strconv.Itoa(grant.Version))
	if order == "older" {
		confirmed := slotsHTTP[slotsLease](t, s.daemon.client, http.MethodPost, path+"/confirm", "", "", http.StatusOK)
		old := slotsReceive(t, "pre-revocation poll reply", oldReply)
		equal(t, old.Rev, confirmed.Rev)
		equal(t, old.State, "granted")
	}
	ref := func() string {
		return value[string](t, s.peer, "SELECT broker_ref FROM stage_runs WHERE id=?", *cmd.StageRunID)
	}
	beforeLoss := ref()
	beforeRev := s.capacity(t, cmd).Version
	owner := s.sessions(t).Current
	slotsHTTP[object](t, s.daemon.client, http.MethodPost, "/v1/sessions/"+owner.ID+"/close",
		owner.Secret, `{"outcome":"success"}`, http.StatusOK)
	terminal := s.remoteLease(t, s.lease(t, cmd))
	equal(t, terminal.State, "released")
	equal(t, terminal.Rev > beforeRev, true)
	if order != "older" {
		equal(t, slotsReceive(t, "real terminal long-poll reply", oldReply), terminal)
	}
	equal(t, slotsReceive(t, "event-triggered GET while the poll is outstanding", eventReply), terminal)
	equal(t, ref(), beforeLoss)
	close(sendEvent)
	if order == "failed-read" {
		slotsWait(t, "failed event read recorded by Faro", func() bool {
			return value[int](t, s.peer, "SELECT count(*) FROM alerts WHERE kind='broker_unreachable' AND subject=? AND cleared_event_id IS NULL",
				*cmd.StageRunID) == 1
		})
		equal(t, ref(), beforeLoss)
		close(sendPoll)
	}
	slotsWait(t, "lease loss applied to the starting run", func() bool {
		return s.capacity(t, cmd).Version == terminal.Rev
	})
	if order != "failed-read" {
		close(sendPoll)
	}
	slotsReceive(t, "older poll delivered", pollDone)
	got := s.capacity(t, cmd)
	equal(t, got.Status, contract.BrokerStatusLost)
	equal(t, got.Settled, true)
	equal(t, got.Version, terminal.Rev)
	equal(t, value[string](t, s.peer, "SELECT state||'/'||stop_cause FROM stage_runs WHERE id=?", *cmd.StageRunID),
		"stopping/capacity_lost")
	equal(t, value[int](t, s.peer, `SELECT count(*) FROM outbox WHERE stage_run_id=? AND kind='stop_job'`, *cmd.StageRunID), 1)
	equal(t, value[int](t, s.peer, `SELECT count(*) FROM events WHERE stage_run_id=? AND kind='stage_run.capacity_observed'
		AND json_extract(payload_json,'$.capacity.version')=?`, *cmd.StageRunID, terminal.Rev), 1)
	equal(t, s.historyGen(t), 0)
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

func (s *slotsHarness) historyGen(t *testing.T) int {
	t.Helper()
	return value[int](t, s.peer, "SELECT history_gen FROM broker_cursor WHERE host_id=?", host)
}

// R-9. Replace the real broker's DB while a grant reply is in flight.
// The lost cursor must reset the held lease, queued lease and submit intent.
func testSlotsReset(t *testing.T, d *slotsDaemon) {
	oldInstance, stop := d.start(t)
	s := newSlotsHarness(t, d)
	old := s.sessions(t).Current
	s.switchCPU(t, 2)
	held := s.prepare(t, "slots-reset-held")
	// Drive startup through transient unavailability until the grant is committed.
	var passErr error
	if !awaitSlots(t, func(ctx context.Context) bool {
		passErr = s.engine.ReconcileCapacity(ctx)
		if ctx.Err() != nil {
			return false
		}
		if passErr != nil && !errors.Is(passErr, broker.ErrUnavailable) {
			t.Fatal(passErr)
		}
		return value[int](t, s.peer, "SELECT count(*) FROM stage_runs WHERE id=? AND broker_status=?",
			*held.StageRunID, contract.BrokerStatusHeld) == 1
	}) {
		t.Fatalf("timed out waiting for the first held lease, last capacity pass: %v", passErr)
	}
	s.reportStarted(t, held)

	pending := s.prepare(t, "slots-reset-unanswered")
	s.pass(t)
	releaseGrant := slotsGate(t)
	oldGrant := make(chan slotsLease, 1)
	cursorRejected, replayed := make(chan string, 1), make(chan string, 1)
	var holdGrant, restarting, resetComplete atomic.Bool
	s.intercept(func(req *http.Request) (*http.Response, error) {
		usesOld := req.Header.Get("Authorization") == "Bearer "+old.Secret
		if resetComplete.Load() && usesOld {
			t.Error("adapter sent a request with abandoned credentials after reset")
		}
		resp, err := d.client.RoundTrip(req)
		if err != nil {
			return nil, err
		}
		switch {
		case req.Method == http.MethodPost && req.URL.Path == submit && resp.StatusCode == http.StatusCreated &&
			holdGrant.CompareAndSwap(false, true):
			got, err := slotsBuffer(resp)
			if err != nil {
				_ = resp.Body.Close()
				return nil, err
			}
			oldGrant <- got
			<-releaseGrant
		case restarting.Load() && usesOld && resp.StatusCode >= 400:
			// The same empty DB can also be detected by a lease read. Isolate
			// cursor rollback so the test proves the subscriber drove the reset.
			_ = resp.Body.Close()
			return nil, io.ErrUnexpectedEOF
		case restarting.Load() && req.URL.Path == events:
			since := req.URL.Query().Get("since")
			if resp.StatusCode == http.StatusGone {
				var gone struct{ Code string }
				raw, err := io.ReadAll(resp.Body)
				err = errors.Join(err, resp.Body.Close(), json.Unmarshal(raw, &gone))
				if err != nil || gone.Code != "cursor_unknown" {
					return nil, fmt.Errorf("expected cursor_unknown from the fresh slots daemon: %v", err)
				}
				resp.Body = io.NopCloser(bytes.NewReader(raw))
				select {
				case cursorRejected <- since:
				default:
				}
			} else if resp.StatusCode == http.StatusOK && since == "0" {
				select {
				case replayed <- since:
				default:
				}
			}
		}
		return resp, nil
	})
	passCtx, cancel := context.WithTimeout(t.Context(), livewait.Bound(t))
	defer cancel()
	late := make(chan error, 1)
	go func() { late <- s.engine.ReconcileCapacity(passCtx) }()
	grant := slotsReceive(t, "old daemon's withheld grant", oldGrant)
	equal(t, grant.State, "granted")

	queued := s.prepare(t, "slots-reset-queued")
	request := broker.Request{RunID: *queued.StageRunID, RequestID: queued.ID, Profile: contract.ResourceClassLight}
	_, err := s.port.Request(t.Context(), request)
	equal(t, errors.Is(err, broker.ErrUnavailable), true)
	waiting, err := s.port.Request(t.Context(), request)
	must(t, err)
	equal(t, waiting.Status, contract.BrokerStatusWaiting)
	equal(t, value[int](t, s.peer, "SELECT broker_status IS NULL AND broker_pending=1 FROM stage_runs WHERE id=?", *pending.StageRunID), 1)
	slotsWait(t, "a committed cursor in the old daemon", func() bool {
		return value[int](t, s.peer, "SELECT seq FROM broker_cursor WHERE host_id=?", host) > 1
	})
	s.auditResetCommits(t, 3)

	restarting.Store(true)
	stop()
	newInstance, _ := d.start(t)
	equal(t, newInstance != oldInstance, true)
	equal(t, slotsReceive(t, "old cursor rejected by fresh daemon", cursorRejected) != "0", true)
	freshSession := s.waitSession(t, old.ID)
	resetComplete.Store(true)
	equal(t, slotsReceive(t, "new event stream from sequence zero", replayed), "0")
	slotsWait(t, "new instance's events committed", func() bool {
		return value[int](t, s.peer, "SELECT count(*) FROM broker_cursor WHERE host_id=? AND instance_id=? AND seq>0", host, newInstance) == 1
	})
	equal(t, s.historyGen(t), 1)
	for _, cmd := range []contract.CommandRecord{held, queued} {
		lost := s.capacity(t, cmd)
		equal(t, lost.Status, contract.BrokerStatusLost)
		equal(t, lost.Settled, true)
		equal(t, value[string](t, s.peer, "SELECT state||'/'||stop_cause FROM stage_runs WHERE id=?", *cmd.StageRunID),
			"stopping/capacity_lost")
	}
	equal(t, s.state(t, pending), "failed/capacity_lost")
	close(releaseGrant)
	if err := slotsReceive(t, "late submit pass", late); err != nil && !errors.Is(err, broker.ErrUnavailable) {
		t.Fatal(err)
	}
	equal(t, s.state(t, pending), "failed/capacity_lost")
	equal(t, value[int](t, s.peer, "SELECT broker_ref IS NULL AND broker_pending=0 FROM stage_runs WHERE id=?", *pending.StageRunID), 1)
	_, err = os.Stat(filepath.Join(runDir(pending), "lease.json"))
	equal(t, errors.Is(err, os.ErrNotExist), true)

	stops := s.claimResetCommands(t, contract.CommandKindStopJob)
	equal(t, len(stops), 2)
	for _, cmd := range stops {
		s.reportCapacityLost(t, cmd)
	}
	must(t, s.engine.Schedule(t.Context()))
	retries := s.claimResetCommands(t, contract.CommandKindStartJob)
	equal(t, len(retries), 3)
	for _, cmd := range []contract.CommandRecord{held, queued, pending} {
		equal(t, s.state(t, cmd), "failed/capacity_lost")
		equal(t, value[int](t, s.peer, "SELECT count(*) FROM stage_runs WHERE task_id=?", *cmd.TaskID), 2)
	}
	_, err = s.port.Request(t.Context(), broker.Request{RunID: *retries[0].StageRunID, RequestID: retries[0].ID, Profile: contract.ResourceClassLight})
	equal(t, errors.Is(err, broker.ErrUnavailable), true)
	retry, err := s.port.Request(t.Context(), broker.Request{RunID: *retries[0].StageRunID, RequestID: retries[0].ID, Profile: contract.ResourceClassLight})
	must(t, err)
	equal(t, retry.Status, contract.BrokerStatusHeld)
	view := slotsHTTP[slotsLease](t, d.client, http.MethodGet, "/v1/sessions/"+freshSession.ID+"/lease?request_id="+string(retries[0].ID),
		freshSession.Secret, "", http.StatusOK)
	equal(t, view.ID, s.lease(t, retries[0]))
	equal(t, view.ID != grant.ID && view.ID != s.lease(t, held) && view.ID != s.lease(t, queued), true)
	equal(t, s.historyGen(t), 1)
	equal(t, value[int](t, s.peer, "SELECT count(*) FROM alerts WHERE kind='broker_history_reset'"), 1)
}
