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
			// The event only triggers a read of the lease (L-8).
			wg.Go(func() {
				if _, err := m.refresh(ctx, gen, leaseID, 0); err != nil {
					report(ctx, "hostres_trigger_failed", err)
				}
			})
		}
	}
	return consumed, lines.Err()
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
		imported = &contract.BrokerEventRef{
			HostID: cursor.HostID, InstanceID: instance, EventID: contract.UUID(event.EventID), Seq: seq,
			Kind: string(event.Kind), Severity: severity,
		}
		if leaseID != "" {
			about, err := eventSubject(leaseID)
			if err != nil {
				return "", err
			}
			imported.BrokerRef = &about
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
