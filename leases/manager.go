// Package leases is Faro's hostres.v1 client: the faro session and its secrets,
// submit reconciliation, the lease watcher, history reset and the event
// subscriber (docs/ARCHITECTURE.md §5).
package leases

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/hostres/contractv1"
)

const (
	// syncInterval bounds how late the supervisor sees another writer's change.
	syncInterval = time.Second
	// maxDelay caps the backoff of every retry; none of them gives up.
	maxDelay = 8 * time.Second
)

// errStale ends work that belongs to a history or a cursor that has moved on.
var errStale = errors.New("leases: the observed history moved on")

// Manager owns the sessions file and every conversation with one hostres broker.
type Manager struct {
	state     State
	cfg       contract.ConfigHostres
	transport http.RoundTripper
	base      string

	// host is written before ready can close and read only after it has.
	host  string
	ready chan struct{}
	// rotate holds at most one pending "the current session ended" signal.
	rotate chan struct{}

	// files serializes the writes of lease.json.
	files sync.Mutex

	// mu guards the fields below. It is never held across a call that can block.
	mu      sync.Mutex
	changed chan struct{}
	file    sessionsFile
	dead    map[contract.UUID]bool
	holds   map[contract.UUID]int
	waits   map[contract.UUID]contract.WaitKind
	// grants holds, per run, the last grant this process read and the engine kept.
	grants map[contract.UUID]grant
	// down is when a run's lease reads began to fail.
	down map[contract.UUID]time.Time
	// up marks a run whose latest lease read was answered and closed its alert.
	up map[contract.UUID]bool
}

// New binds a manager to the durable state and the transport that reaches the
// broker named by cfg. For a unix endpoint the transport dials its socket.
func New(state State, cfg contract.Config, transport http.RoundTripper) *Manager {
	base := "http://hostres"
	if endpoint := string(cfg.Hostres.Endpoint); strings.HasPrefix(endpoint, "http://") {
		base = strings.TrimSuffix(endpoint, "/")
	}
	return &Manager{
		state:     state,
		cfg:       cfg.Hostres,
		transport: transport,
		base:      base,
		ready:     make(chan struct{}),
		rotate:    make(chan struct{}, 1),
		changed:   make(chan struct{}),
		dead:      map[contract.UUID]bool{},
		holds:     map[contract.UUID]int{},
		waits:     map[contract.UUID]contract.WaitKind{},
		grants:    map[contract.UUID]grant{},
		down:      map[contract.UUID]time.Time{},
		up:        map[contract.UUID]bool{},
	}
}

// Run keeps the session alive, finishes a committed rescan, watches open leases
// and follows the event stream until ctx ends. A corrupt sessions file stops it
// before anything is sent. It is called once.
func (m *Manager) Run(ctx context.Context) error {
	if err := m.loadSessions(); err != nil {
		return err
	}
	health, err := m.awaitHealth(ctx)
	if err != nil {
		return err
	}
	m.host = string(health.HostID)
	if err := m.state.InitHostresCursor(ctx, m.host, contract.UUID(health.InstanceID)); err != nil {
		return fmt.Errorf("leases: initial cursor: %w", err)
	}
	var wg sync.WaitGroup
	defer wg.Wait()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	wg.Go(func() { m.keepSession(ctx) })
	select {
	case <-m.ready:
	case <-ctx.Done():
		return ctx.Err()
	}
	m.supervise(ctx, &wg)
	return ctx.Err()
}

func (m *Manager) awaitHealth(ctx context.Context) (*contractv1.Health, error) {
	var delay time.Duration
	for {
		health, _, err := send[contractv1.Health](ctx, m, request{
			method: http.MethodGet, path: "/v1/health", reply: "health.schema.json",
		})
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

// epoch is the work belonging to one (history_gen, rescan_needed) pair of the
// cursor: either its rescan, or its subscriber and lease pollers.
type epoch struct {
	gen    int
	rescan bool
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
	if current == nil || current.gen != cursor.HistoryGen || current.rescan != cursor.RescanNeeded {
		if current != nil {
			current.cancel()
		}
		next := &epoch{gen: cursor.HistoryGen, rescan: cursor.RescanNeeded, polls: map[contract.UUID]context.CancelFunc{}}
		next.ctx, next.cancel = context.WithCancel(ctx)
		if next.rescan {
			wg.Go(func() { m.rescan(next.ctx, next.gen) })
		} else {
			wg.Go(func() { m.subscribe(next.ctx, wg, next.gen) })
		}
		current = next
	}
	if current.rescan {
		return current, nil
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

func (m *Manager) cursor(ctx context.Context) (contract.HostresCursor, error) {
	cursor, found, err := m.state.HostresCursor(ctx, m.host)
	if err == nil && !found {
		err = errors.New("leases: no hostres cursor for host " + m.host)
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
// hostres_unavailable.
func (m *Manager) WaitKind(run contract.UUID) contract.WaitKind {
	m.mu.Lock()
	defer m.mu.Unlock()
	kind := m.waits[run]
	if _, down := m.down[run]; down && kind != "" {
		return contract.WaitKindHostresUnavailable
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

// report logs a failure that will be retried; ending ctx is not one.
func report(ctx context.Context, code string, err error) {
	if ctx.Err() == nil && !errors.Is(err, errStale) {
		slog.WarnContext(ctx, code, "error", err.Error())
	}
}
