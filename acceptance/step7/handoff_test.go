package step7_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	leases "github.com/Shiftuia/faro/adapters/hostres"
	"github.com/Shiftuia/faro/contract"
)

const grantedSlice = "res-faro-L0193a1b2000070008000000000000032.slice"

func (b *lab) useCgroups() {
	b.health["mode"], b.status["mode"] = "cgroup", "cgroup"
}

func (b *lab) cgroupGrant(cmd contract.CommandRecord, rev int, slice string) object {
	v := b.view(cmd, 50, old, "granted", rev)
	g := v["grant"].(object)
	mem := v["request"].(object)["mem_mib"]
	g["mode"], g["slice"], g["cpu_weight"] = "cgroup", slice, 100
	g["mem_high_mib"], g["mem_max_mib"] = mem, mem
	g["env"].(object)["HOSTRES_SLICE"] = slice
	return v
}

func TestRecoveryFencesStoredGrant(t *testing.T) {
	for _, boundary := range []string{"first-heartbeat", "retiring-session"} {
		t.Run(boundary, func(t *testing.T) {
			scenario(t, func(t *testing.T, b *lab) {
				b.useCgroups()
				b.start()
				b.next(events)
				cmd := b.prepare("recover-" + boundary)
				original := b.handleWithSlice(cmd, grantedSlice)
				b.next(submit).json(t, http.StatusCreated, "lease", b.cgroupGrant(cmd, 2, grantedSlice))
				b.finished(original, "granted")
				b.stop()

				time.Sleep(301 * time.Second)
				b.ended = true
				b.holdHeartbeat = boundary == "first-heartbeat"
				must(t, b.engine.Startup(t.Context()))
				b.start()
				switch boundary {
				case "first-heartbeat":
					b.next("/v1/sessions/" + old + "/heartbeat")
				case "retiring-session":
					b.next(events)
					equal(t, b.sessions(t).Current.ID, fresh)
					// Hold the broker's answer about the old recorded lease.
					b.poll(50)
				}
				claimed := b.claim(t, contract.CommandKindStartJob)
				equal(t, claimed.ID, cmd.ID)
				done := b.handleWithSlice(claimed, grantedSlice)
				b.pump()
				select {
				case r := <-done:
					if r.outcome == "granted" {
						t.Fatalf("recovery handed off the stored grant at %s: %+v", boundary, r)
					}
				default:
				}
				b.noLifecycle(cmd)
				equal(t, b.count(submit), 1)
			})
		})
	}
}

type alertBoundary struct {
	leases.State
	beforeRaise func(context.Context, contract.AlertKind, string) error
}

func (s alertBoundary) RaiseAlert(ctx context.Context, kind contract.AlertKind, subject string) error {
	if s.beforeRaise != nil {
		if err := s.beforeRaise(ctx, kind, subject); err != nil {
			return err
		}
	}
	return s.State.RaiseAlert(ctx, kind, subject)
}
