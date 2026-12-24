package engine

import (
	"errors"
	"sync"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/mcp"
	"github.com/Shiftuia/faro/core/pricing"
)

// Task 20274 AC-4: every value a reload replaces is read through the engine's one configuration holder. Reloads
// run here beside dispatch (Schedule, which admits the waiting run and writes its start job) and beside the reads
// the handlers make (Config, and the queue evaluated under it); `go test -race` reports any read of a live value
// that bypasses the holder. Each goroutine runs a fixed number of rounds, so nothing depends on timing.
func TestReloadConcurrentWithDispatchAndReadsIsRaceFree(t *testing.T) {
	const rounds = 40
	one, two := reloadConfig(t, reloadAccount), reloadConfig(t, reloadAccount, "spare")
	e := reloadEngine(t, one, ptr(false))
	ctx := t.Context()
	errs := make(chan error, 3*rounds)
	var wg sync.WaitGroup
	wg.Go(func() {
		for i := range rounds {
			next := one
			if i%2 == 0 {
				next = two
			}
			if _, err := e.Reload(ctx, next, pricing.Catalog{}, mcp.Registry{}, reloadRev, nil); err != nil {
				errs <- err
			}
		}
	})
	wg.Go(func() {
		for range rounds {
			if err := e.Schedule(ctx); err != nil {
				errs <- err
			}
		}
	})
	wg.Go(func() {
		for range rounds {
			cfg := e.Config()
			if len(cfg.Routing.Accounts) == 0 {
				errs <- errors.New("a reader saw a configuration without accounts")
			}
			if _, err := Queue(ctx, e.db, cfg, contract.Timestamp(historyTS), Live{}); err != nil {
				errs <- err
			}
		}
	})
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	if got := len(e.Config().Routing.Accounts); got != 1 {
		t.Errorf("after the last reload %d accounts are in force, want the one it applied", got)
	}
}
