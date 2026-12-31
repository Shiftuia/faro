package hostres

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/node"
	wire "github.com/Shiftuia/hostres/contractv1"
)

// roomState is what the reads of the host's status left behind; the owner token guards it.
type roomState struct {
	// host is the id the latest answer named, empty before the first; since is when the reads began to fail, zero
	// while they are answered.
	host  string
	since time.Time
	// answered says the alert of an earlier outage, this process's or a previous one's, is known closed.
	answered bool
}

// Room reads what a request made now would find free: the host's free capacity less every queued request's need.
// Without an answer (an outage, a recovering or halted broker) it is unknown.
func (m *Manager) Room(ctx context.Context) (broker.Room, error) {
	if m.isHalted() {
		return broker.Room{}, broker.ErrUnavailable
	}
	status, _, err := send[wire.Status](ctx, m, request{
		method: http.MethodGet, path: "/v1/status", reply: "status.schema.json",
	})
	if err == nil && status.Recovering {
		err = errors.New("hostres: hostres is recovering")
	}
	if err != nil {
		if ctx.Err() == nil {
			if alertErr := m.roomUnknown(ctx, err); alertErr != nil {
				return broker.Room{}, alertErr
			}
		}
		return broker.Room{}, fmt.Errorf("%w: %w", broker.ErrUnavailable, err)
	}
	if err := m.roomAnswered(ctx, string(status.HostID)); err != nil {
		return broker.Room{}, err
	}
	return room(status), nil
}

// room is what status leaves a new request of faro's class: nothing while the class is paused, and never less than
// nothing, whatever a lowered capacity or the queue adds up to.
func room(status *wire.Status) broker.Room {
	for _, s := range status.Switches {
		if s.Key == wire.SwitchKeyPauseWork && s.Value == 1 {
			return broker.Room{}
		}
	}
	cpu, mem := status.Capacity.CPU.FreeTokens, status.Capacity.Mem.FreeMiB
	for _, lease := range status.Leases {
		if lease.State == wire.LeaseStateQueued {
			cpu -= lease.Request.CPUTokens
			mem -= lease.Request.MemMiB
		}
	}
	return broker.Room{CPUTokens: max(cpu, 0), MemMiB: max(mem, 0)}
}

// roomUnknown counts an unanswered status read into the host's outage, which raises broker_unreachable about the
// host: no run stands for it, so a check that only waits for the host would otherwise be silent.
func (m *Manager) roomUnknown(ctx context.Context, cause error) error {
	release, err := m.own(ctx)
	if err != nil {
		return err
	}
	defer release()
	if m.room.since.IsZero() {
		m.room.since, m.room.answered = time.Now(), false
		report(ctx, "hostres_status_failed", cause)
	}
	subject := m.room.host
	if subject == "" {
		subject = string(node.Host)
	}
	return m.alertOutage(ctx, subject, m.room.since)
}

// roomAnswered ends the host's outage.
func (m *Manager) roomAnswered(ctx context.Context, host string) error {
	release, err := m.own(ctx)
	if err != nil {
		return err
	}
	defer release()
	m.room.host, m.room.since = host, time.Time{}
	if m.room.answered {
		return nil
	}
	for _, subject := range []string{host, string(node.Host)} {
		if err := m.state.ClearAlert(ctx, contract.AlertKindBrokerUnreachable, subject); err != nil {
			return err
		}
	}
	m.room.answered = true
	return nil
}
