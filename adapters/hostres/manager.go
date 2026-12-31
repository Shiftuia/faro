// Package hostres is faro's adapter for the hostres broker: it implements the
// broker port, and keeps the faro session and its secrets, submit
// reconciliation, the lease watcher, the fail-closed halt on a detected broker
// history regression (INV-21) and the event subscriber. Everything
// hostres-specific about a run is kept in the run's broker reference.
package hostres

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Shiftuia/faro/config"
	"github.com/Shiftuia/faro/contract"
	wire "github.com/Shiftuia/hostres/contractv1"
)

const (
	// syncInterval bounds how late the supervisor sees another writer's change.
	syncInterval = time.Second
	// maxDelay caps the backoff of every retry; none of them gives up.
	maxDelay = 8 * time.Second
)

// A tier wall budget is sent as the longest hold of a request, so hostres must
// take at least what faro's config allows.
const _ = uint(wire.MaxHoldSeconds - config.MaxWallBudgetS)

// errStale ends work that belongs to a history or a cursor that has moved on.
var errStale = errors.New("hostres: the observed history moved on")

// errHalted ends work attempted after a detected broker history regression.
var errHalted = errors.New("hostres: halted after a broker history regression")

// Manager owns the sessions file and every conversation with one hostres broker.
type Manager struct {
	state State
	cfg   contract.ConfigHostres
	// configured is false when the config selects no hostres settings.
	configured bool
	transport  http.RoundTripper
	base       string
	// executable and executableErr are the broker launcher's own argv[0],
	// resolved once here at construction (ADR 0031): the absolute path of the
	// binary the service manager starts under `hostres exec`, since it does
	// not share this process's PATH. Launch returns executableErr, before any
	// lease work, rather than hand out a grant no unit could ever start
	// (INV-3).
	executable    string
	executableErr error

	// host, and instance (the broker instance the cursor held when Run started,
	// the source of a lease projection that names none), are written before the
	// session keeper starts and only read afterwards.
	host     string
	instance contract.UUID
	ready    chan struct{}
	// rotate holds at most one pending "the current session ended" signal.
	rotate chan struct{}
	// listed hands the reclaimer the leases a heartbeat listed, until reclaimed.
	listed    chan []wire.LeaseBrief
	reclaimed atomic.Bool
	// halted closes once a detected broker history regression stops every
	// further exchange with hostres for the rest of this Run.
	halted chan struct{}
	// owner holds one token while a change about a run or the host's alerts is made (see own).
	owner chan struct{}
	// room is what the status reads left, guarded by owner.
	room roomState

	// mu guards the fields below. It is never held across a call that can block.
	mu      sync.Mutex
	changed chan struct{}
	file    sessionsFile
	dead    map[contract.UUID]bool
	holds   map[contract.UUID]int
	waits   map[contract.UUID]contract.WaitKind
	// admitted cancels, per outstanding hold, the context its requests are sent
	// under; admissions numbers the holds.
	admitted   map[uint64]context.CancelCauseFunc
	admissions uint64
	// grants holds, per run, the last grant this process read and the engine kept.
	grants map[contract.UUID]grant
	// pulls keeps, per run, the outage of the calls made through the broker port,
	// which each make one step.
	pulls map[contract.UUID]*outage
	// answered counts, per run, the broker's answers about it; see mark.
	answered map[contract.UUID]int
	// sent counts, per run, the lease reads refresh has sent; see send.
	sent map[contract.UUID]int
	// newestRead is, per run, the highest sent count among its answered lease
	// reads (L-8): a failed read is stale only against an answer to a
	// read sent after it, so a slower older read's late answer must not hide it.
	newestRead map[contract.UUID]int
	// down is when a run's lease reads began to fail.
	down map[contract.UUID]time.Time
	// up marks a run whose latest lease read was answered and closed its alert.
	up map[contract.UUID]bool
}

// New binds a manager to the durable state and the transport that reaches the
// broker named by cfg. For a unix endpoint the transport dials its socket.
func New(state State, cfg contract.Config, transport http.RoundTripper) *Manager {
	var settings contract.ConfigHostres
	if cfg.Hostres != nil {
		settings = *cfg.Hostres
	}
	base := "http://hostres"
	if endpoint := string(settings.Endpoint); strings.HasPrefix(endpoint, "http://") {
		base = strings.TrimSuffix(endpoint, "/")
	}
	executable, executableErr := ResolveExecutable(cfg)
	return &Manager{
		state:         state,
		cfg:           settings,
		configured:    cfg.Hostres != nil,
		transport:     transport,
		base:          base,
		executable:    executable,
		executableErr: executableErr,
		ready:         make(chan struct{}),
		rotate:        make(chan struct{}, 1),
		listed:        make(chan []wire.LeaseBrief, 1),
		halted:        make(chan struct{}),
		changed:       make(chan struct{}),
		dead:          map[contract.UUID]bool{},
		holds:         map[contract.UUID]int{},
		admitted:      map[uint64]context.CancelCauseFunc{},
		waits:         map[contract.UUID]contract.WaitKind{},
		owner:         make(chan struct{}, 1),
		grants:        map[contract.UUID]grant{},
		pulls:         map[contract.UUID]*outage{},
		answered:      map[contract.UUID]int{},
		sent:          map[contract.UUID]int{},
		newestRead:    map[contract.UUID]int{},
		down:          map[contract.UUID]time.Time{},
		up:            map[contract.UUID]bool{},
	}
}

// Run keeps the session alive, watches open leases and follows the event stream
// until ctx ends. A detected broker history regression (INV-21) halts every
// further exchange with hostres for the rest of this Run. A corrupt sessions
// file stops it before anything is sent. It is called once.
func (m *Manager) Run(ctx context.Context) error {
	if !m.configured {
		return errors.New("hostres: the config has no hostres settings")
	}
	if _, err := m.sessionTTL(); err != nil {
		return err
	}
	if err := m.loadSessions(); err != nil {
		return err
	}
	health, err := m.awaitHealth(ctx)
	if err != nil {
		return err
	}
	m.host = string(health.HostID)
	// The metrics head is read only to seed a cursor this host has none of yet:
	// an existing one is never reconsidered, and its own restart never depends
	// on this call succeeding.
	var head contract.Seq
	if _, found, err := m.state.HostresCursor(ctx, m.host); err != nil {
		return err
	} else if !found {
		if head, err = m.awaitHead(ctx); err != nil {
			return err
		}
	}
	if err := m.state.InitHostresCursor(ctx, m.host, contract.UUID(health.InstanceID), head); err != nil {
		return fmt.Errorf("hostres: initial cursor: %w", err)
	}
	cursor, err := m.cursor(ctx)
	if err != nil {
		return err
	}
	m.instance = cursor.InstanceID
	if err := m.adopt(cursor.HistoryGen); err != nil {
		return err
	}
	var wg sync.WaitGroup
	defer wg.Wait()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	wg.Go(func() { m.keepSession(ctx) })
	wg.Go(func() { m.reclaimer(ctx) })
	select {
	case <-m.ready:
	case <-ctx.Done():
		return ctx.Err()
	}
	m.supervise(ctx, &wg)
	return ctx.Err()
}

func (m *Manager) awaitHealth(ctx context.Context) (*wire.Health, error) {
	var delay time.Duration
	for {
		health, err := m.health(ctx)
		if err == nil {
			return health, nil
		}
		report(ctx, "hostres_health_failed", err)
		delay = nextDelay(delay)
		if err := pause(ctx, nil, delay); err != nil {
			return nil, err
		}
	}
}

// health asks hostres about itself. One of another contract major than the pin
// is no answer, so nothing is opened or submitted against it.
func (m *Manager) health(ctx context.Context) (*wire.Health, error) {
	health, _, err := send[wire.Health](ctx, m, request{
		method: http.MethodGet, path: "/v1/health", reply: "health.schema.json",
	})
	if err != nil {
		return nil, err
	}
	if major := health.ContractVersion.Major; major != wire.ContractMajor {
		return nil, fmt.Errorf("hostres: hostres has contract content major %d, not %d", major, wire.ContractMajor)
	}
	return health, nil
}

// awaitHead is the broker's own current event sequence head (ADR 0031): a
// cursor seeded here starts exactly after it, so a frame at or before it,
// however relevant, is history from before this deployment and is never
// imported or notified.
func (m *Manager) awaitHead(ctx context.Context) (contract.Seq, error) {
	var delay time.Duration
	for {
		metrics, err := m.metrics(ctx)
		if err == nil {
			if metrics.LastEventSeq == nil {
				return 0, nil
			}
			return contract.Seq(*metrics.LastEventSeq), nil
		}
		report(ctx, "hostres_metrics_failed", err)
		delay = nextDelay(delay)
		if err := pause(ctx, nil, delay); err != nil {
			return 0, err
		}
	}
}

// metrics asks hostres for its own counters, read here only for the current
// event sequence head.
func (m *Manager) metrics(ctx context.Context) (*wire.Metrics, error) {
	metrics, _, err := send[wire.Metrics](ctx, m, request{
		method: http.MethodGet, path: "/v1/metrics", reply: "metrics.schema.json",
	})
	return metrics, err
}

// sessionTTL is the lifetime faro asks for a session, within hostres's bounds.
func (m *Manager) sessionTTL() (int, error) {
	ttl := m.cfg.SessionTtlS
	if ttl == 0 {
		ttl = wire.DefaultTTLSeconds
	}
	if ttl < wire.MinTTLSeconds || ttl > wire.MaxTTLSeconds {
		return 0, fmt.Errorf("hostres: session_ttl_s %d is outside %d to %d", ttl, wire.MinTTLSeconds, wire.MaxTTLSeconds)
	}
	return ttl, nil
}

// epoch is the work belonging to one history generation: its subscriber and lease
// pollers.
type epoch struct {
	gen    int
	ctx    context.Context
	cancel context.CancelFunc
	polls  map[contract.UUID]context.CancelFunc
}

func (m *Manager) supervise(ctx context.Context, wg *sync.WaitGroup) {
	var current *epoch
	for {
		changed := m.changes()
		if err := m.retire(ctx); err != nil {
			report(ctx, "hostres_retire_failed", err)
		}
		next, err := m.follows(ctx, wg, current)
		if err != nil {
			report(ctx, "hostres_sync_failed", err)
		}
		current = next
		if pause(ctx, changed, syncInterval) != nil {
			return
		}
	}
}

// follows makes the running work match the durable cursor and open leases.
func (m *Manager) follows(ctx context.Context, wg *sync.WaitGroup, current *epoch) (*epoch, error) {
	cursor, err := m.cursor(ctx)
	if err != nil {
		return current, err
	}
	if current == nil || current.gen != cursor.HistoryGen {
		if current != nil {
			current.cancel()
		}
		next := &epoch{gen: cursor.HistoryGen, polls: map[contract.UUID]context.CancelFunc{}}
		next.ctx, next.cancel = context.WithCancel(ctx)
		wg.Go(func() { m.subscribe(next.ctx, wg, next.gen) })
		current = next
	}
	return current, m.watch(wg, current)
}

// watch keeps exactly one poller per open lease.
func (m *Manager) watch(wg *sync.WaitGroup, current *epoch) error {
	runs, err := m.state.OpenHostresRuns(current.ctx)
	if err != nil {
		return err
	}
	open := map[contract.UUID]bool{}
	for _, run := range runs {
		leaseID := run.LeaseID
		open[leaseID] = true
		if current.polls[leaseID] != nil {
			continue
		}
		ctx, cancel := context.WithCancel(current.ctx)
		current.polls[leaseID] = cancel
		wg.Go(func() { m.poll(ctx, current.gen, leaseID) })
	}
	for leaseID, cancel := range current.polls {
		if !open[leaseID] {
			cancel()
			delete(current.polls, leaseID)
		}
	}
	return nil
}

func (m *Manager) cursor(ctx context.Context) (Cursor, error) {
	cursor, found, err := m.state.HostresCursor(ctx, m.host)
	if err == nil && !found {
		err = errors.New("hostres: no hostres cursor for host " + m.host)
	}
	return cursor, err
}

// changes returns a channel closed at the next change this manager makes.
func (m *Manager) changes() <-chan struct{} {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.changed
}

func (m *Manager) notify() {
	m.mu.Lock()
	defer m.mu.Unlock()
	close(m.changed)
	m.changed = make(chan struct{})
}

// WaitKind is the broker wait of a run whose command is being handled, empty when
// there is none. While the run's lease cannot be read, that wait is
// broker_unavailable.
func (m *Manager) WaitKind(run contract.UUID) contract.WaitKind {
	m.mu.Lock()
	defer m.mu.Unlock()
	kind := m.waits[run]
	if _, down := m.down[run]; down && kind != "" {
		return contract.WaitKindBrokerUnavailable
	}
	return kind
}

func (m *Manager) setWait(run contract.UUID, kind contract.WaitKind) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if kind == "" {
		delete(m.waits, run)
		return
	}
	m.waits[run] = kind
}

// isHalted reports whether a detected broker history regression has stopped
// every further exchange with hostres for the rest of this Run.
func (m *Manager) isHalted() bool {
	select {
	case <-m.halted:
		return true
	default:
		return false
	}
}

// halt raises one broker_contract alert about the host and stops every further
// exchange with hostres for the rest of this Run (INV-21): nothing more is
// settled, released, replaced, handed off, submitted or opened, and the engine
// sees broker.ErrUnavailable from every port call. It also ends what is
// already on the wire: it closes halted and cancels every admitted context
// with cause errHalted, both under the lock hold itself checks, so no request
// can be admitted between the two. A repeat call changes nothing.
func (m *Manager) halt(ctx context.Context) error {
	if m.isHalted() {
		return nil
	}
	if err := m.state.RaiseAlert(ctx, contract.AlertKindBrokerContract, m.host); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	select {
	case <-m.halted:
		return nil
	default:
		close(m.halted)
	}
	for _, cancel := range m.admitted {
		cancel(errHalted)
	}
	return nil
}

// pause sleeps for d, or until changed closes; it fails only when ctx ends.
func pause(ctx context.Context, changed <-chan struct{}, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-changed:
	case <-timer.C:
	}
	return ctx.Err()
}

func nextDelay(previous time.Duration) time.Duration {
	return min(max(2*previous, time.Second), maxDelay)
}

// report logs a failure that will be retried; ending ctx, and a halt already
// reported through its own alert, are not failures.
func report(ctx context.Context, code string, err error) {
	if ctx.Err() == nil && !errors.Is(err, errStale) && !errors.Is(err, errHalted) {
		slog.WarnContext(ctx, code, "error", err.Error())
	}
}
