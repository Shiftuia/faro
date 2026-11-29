package step7_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/leases"
)

func (b *lab) confirmRelease(c *call, n int, key string) {
	t := b.t
	t.Helper()
	equal(t, c.req.Header.Get("Authorization"), "Bearer "+key)
	var request object
	must(t, json.Unmarshal([]byte(c.body), &request))
	equal(t, request["outcome"], any("abandoned"))
	receipt := wireFile(t, "receipt")
	receipt["lease_id"], receipt["outcome"], receipt["seq"] = id(n), "abandoned", 47
	c.json(t, http.StatusOK, "release-receipt", receipt)
}

func TestLateRelease404CannotFinishRestoredStop(t *testing.T) {
	scenario(t, func(t *testing.T, b *lab) {
		b.establish()
		cmd := b.prepare("release-across-reset")
		b.seedView(cmd, 50, "granted", 0, 8)
		stop := b.cancelTask(cmd)
		b.start()
		b.next(events)
		done := b.handle(stop)
		path := leasePath(50) + "/release"
		late := b.next(path)
		equal(t, late.req.Header.Get("Authorization"), "Bearer "+secret)

		// Complete the new baseline while the old release is still outstanding.
		must(t, b.engine.ResetHostresHistory(t.Context(), host, 0))
		baseline := b.nextWhere("rescan read of stopping lease", func(c *call) bool {
			wait := c.req.URL.Query().Get("wait_s")
			return c.req.URL.Path == leasePath(50) && (wait == "" || wait == "0")
		})
		baseline.json(t, http.StatusOK, "lease", b.view(cmd, 50, old, "granted", 2))
		b.next(events)
		equal(t, b.cursor(), "1/0/0")
		equal(t, b.projection(cmd), "granted/2")
		equal(t, b.state(cmd), "stopping/-")
		must(t, late.req.Context().Err())
		late.unknown(t)
		b.unresolved(done)

		var current *call
		b.waitFor("release of restored holding", func() bool {
			for _, c := range b.calls {
				if c.taken || c.req.Context().Err() != nil {
					continue
				}
				switch c.req.URL.Path {
				case leasePath(50):
					c.taken = true
					c.json(t, http.StatusOK, "lease", b.view(cmd, 50, old, "granted", 2))
				case path:
					c.taken = true
					current = c
					return true
				}
			}
			return false
		})
		b.unresolved(done)
		b.noLifecycle(cmd)
		b.confirmRelease(current, 50, secret)
		b.finished(done, "released")
	})
}

func (b *lab) activeAlert(kind contract.AlertKind, cmd contract.CommandRecord) int {
	b.t.Helper()
	return value[int](b.t, b.peer, "SELECT count(*) FROM alerts WHERE kind=? AND subject=? AND cleared_event_id IS NULL", kind, *cmd.StageRunID)
}

func TestRescanWaitsForAuthorizedBaselineRead(t *testing.T) {
	scenario(t, func(t *testing.T, b *lab) {
		b.establish()
		cmd := b.prepare("baseline-401")
		b.seedView(cmd, 50, "granted", 0, 9)
		must(t, b.engine.ResetHostresHistory(t.Context(), host, 0))
		b.guardBaseline = true
		b.start()

		read := b.next(leasePath(50))
		equal(t, read.req.Header.Get("Authorization"), "Bearer "+secret)
		read.json(t, http.StatusUnauthorized, "error", object{"code": "unauthorized", "message": "session missing after restore"})
		b.pump()
		equal(t, b.activeAlert(contract.AlertKindHostresContract, cmd), 1)
		equal(t, b.cursor(), "1/1/0")
		equal(t, b.projection(cmd), "granted/9")
		b.next(leasePath(50)).unknown(t)
		b.next(events)
		equal(t, b.cursor(), "1/0/0")
		equal(t, value[string](t, b.peer, "SELECT json_extract(lease_json,'$.state') FROM stage_runs WHERE id=?", *cmd.StageRunID), "unknown")
		equal(t, b.state(cmd), "stopping/-")
	})
}

func (b *lab) terminalHolding(cmd contract.CommandRecord) string {
	b.t.Helper()
	b.seedView(cmd, 50, "expired", 0, 9)
	exec(b.t, b.peer, "UPDATE stage_runs SET state='failed',failure_class='lease_lost',ended_at=? WHERE id=?", stamp, *cmd.StageRunID)
	b.status["leases"] = []object{b.view(cmd, 50, old, "granted", 2)}
	return value[string](b.t, b.peer, "SELECT lease_json FROM stage_runs WHERE id=?", *cmd.StageRunID)
}

func TestRescanWaitsForAbandonedRelease(t *testing.T) {
	for _, cause := range []string{"refused", "missing-secret"} {
		t.Run(cause, func(t *testing.T) {
			scenario(t, func(t *testing.T, b *lab) {
				b.establish()
				cmd := b.prepare("rescan-release-" + cause)
				terminal := b.terminalHolding(cmd)
				must(t, b.engine.ResetHostresHistory(t.Context(), host, 0))
				b.guardBaseline = true
				path := leasePath(50) + "/release"
				if cause == "missing-secret" {
					must(t, writeSessions(b, sessions{Current: session{fresh, nextSecret}}))
				}
				b.start()
				if cause == "refused" {
					b.next(path).json(t, http.StatusForbidden, "error", object{"code": "not_owner", "message": "owner could not be confirmed"})
					b.pump()
				} else {
					b.waitFor("missing-secret alert", func() bool { return b.activeAlert(contract.AlertKindHostresContract, cmd) == 1 })
					equal(t, b.count(path), 0)
				}
				equal(t, b.activeAlert(contract.AlertKindHostresContract, cmd), 1)
				equal(t, b.cursor(), "1/1/0")
				if cause == "missing-secret" {
					b.stop()
					equal(t, b.cursor(), "1/1/0")
					// Make the recorded owner's credential available on restart.
					must(t, writeSessions(b, sessions{Current: session{old, secret}}))
					b.start()
				}
				current := b.next(path)
				equal(t, b.cursor(), "1/1/0")
				b.confirmRelease(current, 50, secret)
				b.next(events)
				equal(t, b.cursor(), "1/0/0")
				equal(t, value[string](t, b.peer, "SELECT lease_json FROM stage_runs WHERE id=?", *cmd.StageRunID), terminal)
			})
		})
	}
}

// Split the port's lease lookup at the same boundary as the engine: identify
// the row by lease ID, then reread the run. The peer can commit in between.
type leaseLookupBoundary struct {
	leases.State
	found   chan contract.UUID
	proceed <-chan struct{}
}

func (s leaseLookupBoundary) HostresRunByLease(ctx context.Context, leaseID contract.UUID) (contract.HostresRun, bool, error) {
	run, found, err := s.State.HostresRunByLease(ctx, leaseID)
	if err != nil || !found || string(leaseID) != id(50) {
		return run, found, err
	}
	select {
	case s.found <- run.StageRunID:
	default:
	}
	select {
	case <-s.proceed:
		run, err = s.HostresRun(ctx, run.StageRunID)
		return run, err == nil, err
	case <-ctx.Done():
		return contract.HostresRun{}, false, ctx.Err()
	}
}

func TestRescanReleaseVerifiesExactOwnerAndLease(t *testing.T) {
	for _, changed := range []string{"session", "lease"} {
		t.Run(changed, func(t *testing.T) {
			scenario(t, func(t *testing.T, b *lab) {
				b.establish()
				cmd := b.prepare("replaced-" + changed)
				b.terminalHolding(cmd)
				must(t, b.engine.ResetHostresHistory(t.Context(), host, 0))
				found, proceed := make(chan contract.UUID, 1), make(chan struct{})
				b.startWithState(leaseLookupBoundary{State: b.engine, found: found, proceed: proceed})
				b.waitFor("restored holding lookup", func() bool {
					select {
					case run := <-found:
						equal(t, run, *cmd.StageRunID)
						return true
					default:
						return false
					}
				})
				sessionID, leaseID := old, id(50)
				if changed == "session" {
					sessionID = fresh
				} else {
					leaseID = id(51)
				}
				exec(t, b.peer, `UPDATE stage_runs SET hostres_session_id=?,hostres_lease_id=?,
 lease_json=json_set(lease_json,'$.session_id',?,'$.lease_id',?) WHERE id=?`, sessionID, leaseID, sessionID, leaseID, *cmd.StageRunID)
				close(proceed)
				b.pump()
				equal(t, b.count(leasePath(50)+"/release"), 0)
				equal(t, b.count(leasePath(51)+"/release"), 0)
			})
		})
	}
}
