package step8_test

import (
	"slices"
	"sync"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"modernc.org/sqlite"
)

type commitProbe struct {
	batches [][]string
	mu      sync.Mutex
}

// Inspect writes on the engine connection, then check only successful commits.
// A split transaction can preserve the same final rows and event causation.
func (b *lab) watchCommits(j contract.Job) *commitProbe {
	t := b.t
	t.Helper()
	conn, err := b.db.Conn(t.Context())
	must(t, err)
	defer func() { must(t, conn.Close()) }()
	p := &commitProbe{}
	var changes []string
	must(t, conn.Raw(func(raw any) error {
		hooks := raw.(sqlite.HookRegisterer)
		hooks.RegisterPreUpdateHook(func(row sqlite.SQLitePreUpdateData) {
			if row.DatabaseName != "main" {
				return
			}
			// The driver fills the variadic slice itself with column values.
			switch row.TableName {
			case "events":
				values := make([]any, 5)
				if err := row.New(values...); err == nil && values[4] == string(j.TaskID) {
					changes = append(changes, values[3].(string))
				}
			case "outbox":
				values := make([]any, 8)
				if err := row.New(values...); err == nil && values[4] == string(j.StageRunID) {
					changes = append(changes, values[2].(string)+":"+values[7].(string))
				}
			}
		})
		hooks.RegisterCommitHook(func() int32 {
			if len(changes) != 0 {
				p.mu.Lock()
				p.batches = append(p.batches, changes)
				p.mu.Unlock()
				changes = nil
			}
			return 0
		})
		hooks.RegisterRollbackHook(func() { changes = nil })
		return nil
	}))
	return p
}

func (p *commitProbe) require(t *testing.T, expected ...string) {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, batch := range p.batches {
		all := true
		for _, change := range expected {
			all = all && slices.Contains(batch, change)
		}
		if all {
			return
		}
	}
	t.Fatalf("no one commit contains %v, observed %v", expected, p.batches)
}
