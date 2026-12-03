package epoch2_test

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/store"
)

const ts = "2026-12-03T12:00:00.000000000Z"

func uuid(n int) string { return fmt.Sprintf("0193a1b2-0000-7000-8000-%012x", n) }

// an open column accepts exactly the registered values: the schema itself refuses an unregistered event
// kind, alert kind, failure class, outcome code, CLI, effort or routing key (one registered for another result
// schema included), and the closed task state machine no longer has escalated.
func TestReferenceKeysRefuseUnregisteredValues(t *testing.T) {
	w, err := store.OpenWriter(t.Context(), filepath.Join(t.TempDir(), "faro.db"))
	must(t, err)
	t.Cleanup(func() { _ = w.Close() })
	must(t, store.MigrateUp(t.Context(), w))
	shipped.SeedVocabulary(t, w)
	exec := func(q string, args ...any) error {
		_, err := w.ExecContext(t.Context(), q, args...)
		return err
	}
	must(t, exec(`INSERT INTO events (id, ts, kind, actor_kind, actor_id, payload_json)
		VALUES (?, ?, 'config.applied', 'system', 'engine', '{}')`, uuid(1), ts))
	must(t, exec(`INSERT INTO work_types (sha256, name, version, declaration_json, applied_event_id)
		VALUES (?, 'research', 1, '{}', ?)`, strings.Repeat("a", 64), uuid(1)))
	task := func(n int, state, outcome string) error {
		closed, code, outcomeJSON := any(nil), any(nil), any(nil)
		if outcome != "" {
			closed, code, outcomeJSON = ts, outcome, `{"code":"`+outcome+`"}`
		}
		return exec(`INSERT INTO tasks (id, seq, source_kind, source_id, idempotency_key, submit_sha256, spec_json, title,
			work_type_sha256, priority_class, tier, state, outcome_code, outcome_json, enqueued_at, enqueue_seq,
			created_at, updated_at, closed_at)
			VALUES (?, ?, 'human', 'owner', ?, ?, '{}', 'title', ?, 'p2', 'S', ?, ?, ?, ?, ?, ?, ?, ?)`,
			uuid(n), n, uuid(n), strings.Repeat("b", 64), strings.Repeat("a", 64), state, code, outcomeJSON, ts, n, ts, ts, closed)
	}
	failed := func(n int, kind, class, cli, effort string) error {
		account := any(nil)
		if cli != "" {
			account = "main"
		}
		return exec(`INSERT INTO stage_runs (id, task_id, stage, kind, attempt, state, created_seq, failure_class,
			resolved_cli, account_id, resolved_effort, created_at, ended_at)
			VALUES (?, ?, 'execute', ?, ?, 'failed', ?, ?, nullif(?, ''), ?, nullif(?, ''), ?, ?)`,
			uuid(n), uuid(10), kind, n, n, class, cli, account, effort, ts, ts)
	}
	succeeded := func(n int, schema, key string) error {
		return exec(`INSERT INTO stage_runs (id, task_id, stage, kind, attempt, state, created_seq, result_schema,
			result_json, routing_key, created_at, ended_at)
			VALUES (?, ?, 'execute', 'execute', ?, 'succeeded', ?, ?, '{}', ?, ?, ?)`,
			uuid(n), uuid(10), n, n, schema, key, ts, ts)
	}
	must(t, task(10, "running", ""))
	must(t, failed(20, "execute", "limit", "subscription", "high"))
	must(t, succeeded(31, "faro/result.research.v1", "done"))
	must(t, task(11, "done", "delivered"))
	must(t, exec(`INSERT INTO alerts (id, kind, subject, severity, raised_event_id) VALUES (?, 'broker_contract', 'host', 'alert', ?)`, uuid(40), uuid(1)))

	for name, write := range map[string]func() error{
		"event kind": func() error {
			return exec(`INSERT INTO events (id, ts, kind, actor_kind, actor_id, payload_json)
				VALUES (?, ?, 'zz.unregistered', 'system', 'engine', '{}')`, uuid(2), ts)
		},
		"alert kind": func() error {
			return exec(`INSERT INTO alerts (id, kind, subject, severity, raised_event_id)
				VALUES (?, 'broker_history_reset', 'host', 'alert', ?)`, uuid(41), uuid(1))
		},
		"stage kind":                    func() error { return failed(21, "review", "limit", "", "") },
		"failure class":                 func() error { return failed(22, "execute", "zz_unregistered", "", "") },
		"cli":                           func() error { return failed(23, "execute", "limit", "zz-cli", "high") },
		"effort":                        func() error { return failed(24, "execute", "limit", "subscription", "ultra") },
		"result schema":                 func() error { return succeeded(32, "faro/result.zz.v1", "done") },
		"routing key of another schema": func() error { return succeeded(33, "faro/result.research.v1", "delivered") },
		"outcome code":                  func() error { return task(12, "done", "zz_outcome") },
		"escalated state":               func() error { return task(13, "escalated", "cancelled") },
		"escalated outcome":             func() error { return task(14, "cancelled", "escalated") },
	} {
		t.Run(name, func(t *testing.T) {
			if err := write(); err == nil {
				t.Error("an unregistered value was stored")
			}
		})
	}
}
