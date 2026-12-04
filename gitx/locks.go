package gitx

import (
	"context"
	"sync"
)

// CloneLocks serializes git calls against one clone path at a time: the worker's own fetches,
// checkouts and pin removals and maintenance's GC share one registry, composed once in cmd/faro,
// so a prune never runs against a clone a fetch or checkout is still writing, and the reverse.
type CloneLocks struct {
	mu    sync.Mutex
	turns map[string]chan struct{}
}

// NewCloneLocks returns an empty registry: a clone's own turn is made on its first use.
func NewCloneLocks() *CloneLocks {
	return &CloneLocks{turns: map[string]chan struct{}{}}
}

// Lock blocks until clone's own turn is free or ctx ends, and returns the func that frees it.
func (l *CloneLocks) Lock(ctx context.Context, clone string) (unlock func(), err error) {
	l.mu.Lock()
	t, ok := l.turns[clone]
	if !ok {
		t = make(chan struct{}, 1)
		l.turns[clone] = t
	}
	l.mu.Unlock()
	select {
	case t <- struct{}{}:
		return func() { <-t }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
