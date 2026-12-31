package step12_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/livewait"
	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/contract"
)

// stepClock is the engine's fake clock; the test moves it while Run reads it.
type stepClock struct{ ns atomic.Int64 }

func (c *stepClock) now() time.Time          { return time.Unix(0, c.ns.Load()).UTC() }
func (c *stepClock) set(after time.Duration) { c.ns.Store(instant(epoch).Add(after).UnixNano()) }

// undecidedBroker answers every request without a confirmed answer, the way
// the hostres adapter answers one that hostres keeps pending (its message is
// the adapter's own); with fail set it fails each request with fail instead.
type undecidedBroker struct {
	calls atomic.Int32
	fail  error
}

func (b *undecidedBroker) Request(_ context.Context, r broker.Request) (broker.Observation, error) {
	b.calls.Add(1)
	if b.fail != nil {
		return broker.Observation{}, b.fail
	}
	return broker.Observation{}, fmt.Errorf("%w: the request of run %s is unresolved", broker.ErrUnavailable, r.RunID)
}

func (b *undecidedBroker) Observe(_ context.Context, run contract.UUID, _ contract.BrokerRef) (broker.Observation, error) {
	return broker.Observation{}, errors.New("no reservation was ever reported for run " + string(run))
}

func (b *undecidedBroker) Release(ctx context.Context, run contract.UUID, ref contract.BrokerRef) (broker.Observation, error) {
	return b.Observe(ctx, run, ref)
}

func (b *undecidedBroker) Room(context.Context) (contract.CapacityRow, error) {
	return contract.CapacityRow{CPUTokens: 64, MemMiB: 1 << 20}, nil
}

// logBook records every slog record at any level, its attributes written out.
type logBook struct {
	mu      sync.Mutex
	entries []logEntry
}

type logEntry struct {
	level slog.Level
	text  string
}

type bookHandler struct {
	book  *logBook
	attrs string
}

func (h bookHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h bookHandler) Handle(_ context.Context, r slog.Record) error {
	text := r.Message + h.attrs
	r.Attrs(func(a slog.Attr) bool {
		text += " " + a.String()
		return true
	})
	h.book.mu.Lock()
	defer h.book.mu.Unlock()
	h.book.entries = append(h.book.entries, logEntry{level: r.Level, text: text})
	return nil
}

func (h bookHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	for _, a := range attrs {
		h.attrs += " " + a.String()
	}
	return h
}

func (h bookHandler) WithGroup(name string) slog.Handler {
	h.attrs += " " + name + ":"
	return h
}

// captureLogs routes the default logger into a book until the test ends. No
// test of this package runs in parallel, so nothing else logs meanwhile.
func captureLogs(t *testing.T) *logBook {
	t.Helper()
	book := &logBook{}
	before := slog.Default()
	slog.SetDefault(slog.New(bookHandler{book: book}))
	t.Cleanup(func() { slog.SetDefault(before) })
	return book
}

func (b *logBook) atLeast(level slog.Level) []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []string
	for _, e := range b.entries {
		if e.level >= level {
			out = append(out, e.level.String()+" "+e.text)
		}
	}
	return out
}

// brokerFixture is a store whose configuration has the broker port wired.
func brokerFixture(t *testing.T) *fixture {
	t.Helper()
	cfg := brokerConfig(t, example[contract.Config](t, "config.example"), "fake")
	return setupWithDeclarations(t, cfg, shipped.WorkTypes(t))
}

// pendingStart brings one task's start to broker b under the fake clock,
// with Run driving the capacity pass as faro serve does, and returns the
// task, its run and a wait for n further whole passes.
func pendingStart(t *testing.T, f *fixture, b *undecidedBroker, clock *stepClock) (task, run contract.UUID, passes func(n int32)) {
	t.Helper()
	e := f.brokerEngine(clock.now, b)
	task = submit(t, f.writes(e), "quiet-pending")
	must(t, e.Schedule(t.Context()))
	run, cmd, _ := claimedJob(t, f, task)
	n, err := e.ClaimCommandAttempt(t.Context(), string(cmd), 0, epoch)
	must(t, err)
	want(t, n, int64(1))

	ctx, stop := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- e.Run(ctx) }()
	t.Cleanup(func() {
		stop()
		if err := livewait.Recv(t, done, "the engine to stop", nil); !errors.Is(err, context.Canceled) {
			t.Errorf("the engine stopped with %v, want its context's end", err)
		}
	})
	// A pass's log lines are written before the next pass asks again, so
	// after n+1 more requests n whole passes have run under the clock set.
	passes = func(n int32) {
		target := b.calls.Load() + n + 1
		livewait.Until(t, fmt.Sprintf("%d capacity passes", n), func() bool { return b.calls.Load() >= target })
	}
	return task, run, passes
}

// TestPendingRequestWarnsOnceAfterThreshold pins the quiet capacity pass: a
// request the broker keeps unresolved is normal waiting, so no pass logs it
// at INFO or above for at least a minute; once the same request has stayed
// unresolved past the generous threshold, one WARN names its run, and later
// passes add none. The run's wait keeps naming the broker throughout.
func TestPendingRequestWarnsOnceAfterThreshold(t *testing.T) {
	clock := &stepClock{}
	clock.set(0)
	b := &undecidedBroker{}
	f := brokerFixture(t)
	logs := captureLogs(t)
	task, run, passes := pendingStart(t, f, b, clock)

	passes(1)
	clock.set(time.Minute)
	passes(2)
	if loud := logs.atLeast(slog.LevelInfo); len(loud) > 0 {
		t.Fatalf("a pending request was logged within its first minute:\n%s", strings.Join(loud, "\n"))
	}
	now := byID(t, page(t, f.screen(clock.now), "/ui/", http.StatusOK), "now")
	row := visible(laneWith(t, now, `href="tasks/`+string(task)+`"`))
	if !strings.Contains(row, "no answer from host broker") && !strings.Contains(row, "waiting for host capacity") {
		t.Errorf("the pending run's wait does not name the broker: %s", row)
	}

	clock.set(15 * time.Minute)
	passes(2)
	warned := logs.atLeast(slog.LevelWarn)
	if len(warned) != 1 || !strings.Contains(warned[0], string(run)) {
		t.Fatalf("after 15 minutes unresolved, want one WARN naming run %s, got:\n%s", run, strings.Join(warned, "\n"))
	}
	clock.set(20 * time.Minute)
	passes(2)
	if again := logs.atLeast(slog.LevelWarn); len(again) != 1 {
		t.Fatalf("the same unresolved request warned again:\n%s", strings.Join(again, "\n"))
	}
}

// TestFailingCapacityPassStillWarns pins the other side: an answer that is
// not "no confirmed answer yet" is a failure, and its pass warns at once.
func TestFailingCapacityPassStillWarns(t *testing.T) {
	clock := &stepClock{}
	clock.set(0)
	b := &undecidedBroker{fail: errors.New("hostres: the reply does not decode")}
	f := brokerFixture(t)
	logs := captureLogs(t)
	_, _, passes := pendingStart(t, f, b, clock)

	passes(1)
	if warned := logs.atLeast(slog.LevelWarn); len(warned) == 0 {
		t.Fatal("a capacity pass failed without a WARN")
	}
}
