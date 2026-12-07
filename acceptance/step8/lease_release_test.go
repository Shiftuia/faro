package step8_test

import (
	"context"
	"errors"
	"maps"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// failingPrepare makes every Prepare fail late, as a checkout that refused the
// repo did live: it waits until fail is closed and then refuses.
func (b *lab) failingPrepare(fail <-chan struct{}) {
	b.instructions = func(ctx context.Context, _ contract.Job) (string, error) {
		select {
		case <-fail:
		case <-ctx.Done():
			return "", ctx.Err()
		}
		return "", errors.New("repo faro tracks .faro-owner")
	}
}

// leaseState is the state hostres holds for lease, "" for a lease it never had.
func (s *wireServer) leaseState(lease string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if l := s.byLease[lease]; l != nil {
		return l.state
	}
	return ""
}

// onlyLease is the id of the one lease the fake handed out.
func (s *wireServer) onlyLease() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.byLease) != 1 {
		s.b.t.Fatalf("hostres holds %d leases, want 1", len(s.byLease))
	}
	for lease := range s.byLease {
		return lease
	}
	return ""
}

// orphan grants a lease in owner's session under a request Faro never sent, as
// one left behind by a run Faro no longer tracks.
func (s *wireServer) orphan(owner string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	from := s.byLease[owner]
	request := maps.Clone(from.request)
	request["request_id"] = string(id(900))
	request["holder_label"] = "faro task gone execute"
	l := &reservation{request: request, lease: string(id(200 + len(s.byLease))), session: from.session,
		state: "granted", granted: true, version: 1}
	s.byRequest[from.session+"/"+string(id(900))], s.byLease[l.lease] = l, l
	return l.lease
}

// The brief: every end path of a run, a failed Prepare included, gives its
// hostres lease back. Prepare fails with no unit and the run ends spawn_error,
// whether hostres had already answered the lease request with a grant or its
// reply was lost and the request was still unanswered when the run failed (the
// live leak: the lease stayed granted). Either way hostres sees exactly one
// release, Faro records the reservation settled, and nothing asks again.
func TestPrepareFailureReleasesTheHostresLease(t *testing.T) {
	for _, mode := range []string{"after-grant", "reply-lost"} {
		t.Run(mode, func(t *testing.T) {
			scenario(t, "hostres", func(b *lab) {
				t := b.t
				server := b.server
				fail := make(chan struct{})
				b.failingPrepare(fail)
				server.mu.Lock()
				server.loseReplies = mode == "reply-lost"
				server.mu.Unlock()

				j := b.start(b.intake("prepare-fails-"+mode), "execute")
				if mode == "after-grant" {
					b.until("granted lease", func() bool {
						c := b.capacity(j).Capacity
						return c != nil && c.Status == contract.BrokerStatusHeld
					})
				} else {
					b.waitLostSubmit(j)
					want(t, b.capacity(j).Capacity == nil, true)
				}
				lease := server.onlyLease()
				want(t, server.leaseState(lease), "granted")
				want(t, server.releaseCount(), 0)
				close(fail)
				server.mu.Lock()
				server.loseReplies = false
				server.mu.Unlock()

				b.terminal(j, "failed", "spawn_error")
				want(t, b.units.callCounts().starts, 0)
				want(t, b.countEvent(j, "stage_run.started"), 0)
				b.noPayload(j)
				b.until("hostres lease released", func() bool { return server.leaseState(lease) == "released" })
				b.settled(j, "released")
				c := b.capacity(j).Capacity
				want(t, c.Status, contract.BrokerStatusEnded)
				want(t, scalar[int](t, b.peer, "SELECT broker_pending FROM stage_runs WHERE id=?", j.StageRunID), 0)
				want(t, server.releaseCount(), 1)

				submits := len(server.submissions())
				for range 6 {
					advance(10 * time.Second)
					b.pump()
				}
				want(t, server.releaseCount(), 1)
				want(t, len(server.submissions()), submits)
				want(t, server.leaseState(lease), "released")
			})
		})
	}
}

// The brief: a reconcile at startup releases a lease no live run owns. While
// Faro is down, hostres holds a granted lease in Faro's session under a request
// no run of Faro's made. When Faro starts again and resumes the session, the
// heartbeat lists that lease and Faro releases it, once; the lease of a live
// run stays granted, whether that run's unit is running or its lease request
// is still unanswered because the reply was lost before the restart.
func TestStartupReleasesALeaseNoLiveRunOwns(t *testing.T) {
	for _, mode := range []string{"running", "request-unanswered"} {
		t.Run(mode, func(t *testing.T) {
			scenario(t, "hostres", func(b *lab) {
				t := b.t
				server := b.server
				if mode == "request-unanswered" {
					server.mu.Lock()
					server.loseReplies = true
					server.mu.Unlock()
				}
				j := b.start(b.intake("startup-orphan-"+mode), "execute")
				if mode == "running" {
					b.started(j, false, true, 1)
					b.invocation(j)
				} else {
					b.waitLostSubmit(j)
					want(t, b.state(j), "starting")
				}
				live := server.onlyLease()
				b.shutdown()

				orphan := server.orphan(live)
				server.mu.Lock()
				server.loseReplies = false
				server.mu.Unlock()
				want(t, server.leaseState(orphan), "granted")
				want(t, server.releaseCount(), 0)
				b.boot()
				if mode == "running" {
					b.redispatch(j.StageRunID)
				}

				b.until("orphan lease released", func() bool { return server.leaseState(orphan) == "released" })
				if mode == "request-unanswered" {
					b.until("the live run's reservation recovered", func() bool {
						c := b.capacity(j).Capacity
						return c != nil && c.Status == contract.BrokerStatusHeld
					})
				}
				for range 3 {
					advance(10 * time.Second)
					b.pump()
				}
				want(t, server.leaseState(orphan), "released")
				want(t, server.leaseState(live), "granted")
				want(t, server.releaseCount(), 1)
				if mode == "running" {
					want(t, b.state(j), "running")
					want(t, b.units.live(unitName(j)), true)
					b.finish(j)
					b.terminal(j, "succeeded", "")
					b.settled(j, "released")
					want(t, server.releaseCount(), 2)
				} else {
					want(t, b.state(j), "starting")
				}
			})
		})
	}
}
