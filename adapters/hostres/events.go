package hostres

import (
	"bufio"
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Shiftuia/faro/contract"
	wire "github.com/Shiftuia/hostres/contractv1"
)

// subscribe follows the event stream of history gen until ctx ends, resuming
// from the committed cursor after every break.
func (m *Manager) subscribe(ctx context.Context, wg *sync.WaitGroup, gen int) {
	var delay time.Duration
	for ctx.Err() == nil {
		consumed, err := m.stream(ctx, wg, gen)
		if err != nil {
			report(ctx, "hostres_events_failed", err)
		}
		if consumed {
			delay = 0
		}
		delay = nextDelay(delay)
		_ = pause(ctx, nil, delay)
	}
}

// stream reads one connection, committing each complete frame as it arrives.
func (m *Manager) stream(ctx context.Context, wg *sync.WaitGroup, gen int) (consumed bool, err error) {
	cursor, err := m.cursor(ctx)
	if err != nil {
		return false, err
	}
	if cursor.HistoryGen != gen {
		return false, errStale
	}
	query := url.Values{"since": {strconv.FormatInt(int64(cursor.Seq), 10)}}
	if cursor.Seq > 0 {
		query.Set("instance", string(cursor.InstanceID))
	}
	body, closeBody, err := m.openStream(ctx, request{method: http.MethodGet, path: "/v1/events", query: query})
	if answered(err, wire.ErrorCodeCursorUnknown) {
		m.rolledBack(gen)
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer closeBody()
	lines := bufio.NewScanner(body)
	lines.Buffer(nil, wire.DefaultMaxMessageBytes)
	var data []string
	for lines.Scan() {
		if value, ok := strings.CutPrefix(lines.Text(), "data:"); ok {
			data = append(data, strings.TrimPrefix(value, " "))
			continue
		}
		// A blank line ends a frame; ids and comments carry nothing new.
		if lines.Text() != "" || len(data) == 0 {
			continue
		}
		leaseID, err := m.consume(ctx, &cursor, []byte(strings.Join(data, "\n")))
		if err != nil {
			return consumed, err
		}
		data, consumed = nil, true
		if leaseID != "" {
			// The event only triggers a read of the lease.
			wg.Go(func() {
				if _, err := m.refresh(ctx, gen, leaseID, 0); err != nil {
					report(ctx, "hostres_trigger_failed", err)
				}
			})
		}
	}
	return consumed, lines.Err()
}

// relevant reports a warning or alert this pilot imports and notifies for
// (ADR 0031): one about a lease Faro currently owns, whatever its kind,
// resolved against every reference retained in the history generation being
// consumed, open or settled, independent of the open-run watcher and the
// session release scan; or admission-relevant host health that names no
// lease of its own, such as a writer stall or an enforcement_error whose unit
// does not itself name a lease's cgroup slice. An unleased GPU names no lease
// either, but is outside this CPU pilot (status, "Unleased GPU warnings are
// outside this CPU pilot"), so it is left to advance the cursor unimported.
func (m *Manager) relevant(ctx context.Context, gen int, event *wire.EventRecord) (bool, error) {
	var leaseID contract.UUID
	if event.LeaseID != nil {
		leaseID = contract.UUID(*event.LeaseID)
	}
	// enforcement_error's envelope carries no lease id of its own: a slice name
	// in its payload (grant.schema.json) may still identify one.
	if leaseID == "" && event.Kind == wire.KindEnforcementError {
		if unit, ok := event.Payload["unit"].(string); ok {
			leaseID = leaseOfSlice(unit)
		}
	}
	if leaseID != "" {
		_, found, err := m.state.HostresRunRetained(ctx, gen, leaseID)
		return found, err
	}
	switch event.Kind {
	case wire.KindEnforcementError, wire.KindWriterStall:
		return true, nil
	// Every lease-scoped kind is reached through the leaseID branch above, not
	// here, and a GPU warning is out of this CPU pilot's scope either way
	// (status, "Unleased GPU warnings are outside this CPU pilot").
	case wire.KindDaemonStarted, wire.KindGPUUnleasedCleared, wire.KindGPUUnleasedDetected, wire.KindHoldOverdue,
		wire.KindLeaseCancelled, wire.KindLeaseConfirmDenied, wire.KindLeaseDraining, wire.KindLeaseExpired,
		wire.KindLeaseGranted, wire.KindLeaseMemThrottled, wire.KindLeaseQueued, wire.KindLeaseRejected,
		wire.KindLeaseReleased, wire.KindLeaseRevoked, wire.KindLeaseTimedOut, wire.KindLeaseWaitChanged,
		wire.KindLeaseWaitLong, wire.KindLeaseZombie, wire.KindOrphanSlice, wire.KindReclaimDone,
		wire.KindSessionClosed, wire.KindSessionExpired, wire.KindSessionOpened, wire.KindSwitchChanged:
		return false, nil
	default:
		return false, nil
	}
}

// leaseOfSlice extracts the lease id hostres names in a cgroup slice name
// (grant.schema.json: "res-<class>-L<32 hex of lease_id>.slice"), or "" when
// unit does not have that shape: such a slice names no particular lease, so
// whatever it concerns is host-wide.
func leaseOfSlice(unit string) contract.UUID {
	name, ok := strings.CutSuffix(unit, ".slice")
	if !ok {
		return ""
	}
	i := strings.LastIndex(name, "-L")
	if i < 0 {
		return ""
	}
	hex := name[i+2:]
	if len(hex) != 32 {
		return ""
	}
	for _, c := range hex {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return ""
		}
	}
	return contract.UUID(hex[:8] + "-" + hex[8:12] + "-" + hex[12:16] + "-" + hex[16:20] + "-" + hex[20:])
}

// consume commits one event against cursor, moves cursor to it, and returns the
// lease it concerns, if any.
func (m *Manager) consume(
	ctx context.Context,
	cursor *Cursor,
	data []byte,
) (contract.UUID, error) {
	decoded, err := wire.DecodeLenient("event.schema.json", data)
	if err != nil {
		return "", err
	}
	event, ok := decoded.(*wire.EventRecord)
	if !ok || string(event.HostID) != cursor.HostID {
		return "", errors.New("hostres: unexpected hostres event")
	}
	instance, seq := contract.UUID(event.InstanceID), contract.Seq(event.Seq)
	var leaseID contract.UUID
	if event.LeaseID != nil {
		leaseID = contract.UUID(*event.LeaseID)
	}
	var imported *contract.BrokerEventRef
	severity := contract.BrokerEventRefSeverity(event.Severity)
	if severity == contract.BrokerEventRefSeverityWarning || severity == contract.BrokerEventRefSeverityAlert {
		relevant, err := m.relevant(ctx, cursor.HistoryGen, event)
		if err != nil {
			return "", err
		}
		if relevant {
			detail, err := eventDetail(event.Kind, leaseID)
			if err != nil {
				return "", err
			}
			imported = &contract.BrokerEventRef{
				HostID: cursor.HostID, InstanceID: instance, EventID: contract.UUID(event.EventID), Seq: seq,
				Severity: severity, BrokerRef: &detail,
			}
		}
	}
	advanced, err := m.state.AdvanceHostresCursor(ctx, *cursor, instance, seq, imported)
	if err != nil {
		return "", err
	}
	if !advanced {
		return "", errStale
	}
	cursor.InstanceID, cursor.Seq = instance, seq
	return leaseID, nil
}
