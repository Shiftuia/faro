package step5_test

import (
	"database/sql"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/store"
)

func disabledAccount(t *testing.T) string {
	t.Helper()
	return `
[[routing.accounts]]
id = "retired"
cli = "subscription"
token_file = "` + writeTokenFile(t, "retired") + `"
max_concurrent = 1
enabled = false
`
}

func startupConfig(t *testing.T) contract.Config {
	t.Helper()
	cfg, err := load(t, toml(t, t.TempDir())+disabledAccount(t))
	check(t, err)
	return cfg
}

func requireConflicts(t *testing.T, err error, ids ...int) {
	t.Helper()
	if err == nil {
		t.Fatal("startup accepted conflicting rows")
	}
	for _, n := range ids {
		if !strings.Contains(err.Error(), id(n)) {
			t.Errorf("startup error %q omits %s", err, id(n))
		}
	}
}

// INV-10
func TestStartupReferencesInReadTx(t *testing.T) {
	cfg := startupConfig(t)
	reader, writer := database(t)
	research, gone := contract.Key("research"), contract.Key("removed")
	primary := contract.TaskRepo{RepoID: "primary", Kind: "primary"}
	extra := contract.TaskRepo{RepoID: "removed-extra", Kind: "extra"}
	writeTx(t, writer, func(tx *sql.Tx) {
		seedWorkType(t, tx)
		task(t, tx, 10, "queued", &research, primary)
		task(t, tx, 11, "running", nil)
		run(t, tx, 20, 11, "waiting", nil, nil) // first attempt, no pin
		task(t, tx, 12, "cancelled", &gone, primary, extra)
		run(t, tx, 21, 12, "failed", "retired", at)
		task(t, tx, 13, "done", &gone, primary, extra)
		task(t, tx, 14, "blocked", &research, primary)
		run(t, tx, 22, 14, "failed", "removed-account", at) // history alone is harmless
	})
	check(t, store.ReadTx(t.Context(), reader, func(snapshot *sql.Tx) error {
		check(t, store.CheckStartup(t.Context(), snapshot, cfg)) // establishes the snapshot
		writeTx(t, writer, func(tx *sql.Tx) {
			task(t, tx, 30, "queued", &gone, primary) // a role is agent-skills', judged when its stage is prepared
			task(t, tx, 31, "blocked", &research, primary, extra)
			task(t, tx, 32, "running", &research, primary)
			run(t, tx, 40, 32, "starting", "retired", nil) // past admission keeps a dropped account
			task(t, tx, 33, "running", &research, primary)
			run(t, tx, 41, 33, "stopping", "removed-account", nil)
			task(t, tx, 34, "running", &research, primary)
			run(t, tx, 42, 34, "waiting", "retired", nil) // a waiting run pinned to a dropped account
			task(t, tx, 35, "running", &research, primary)
			run(t, tx, 43, 35, "waiting", "removed-account", nil)
		})
		return store.CheckStartup(t.Context(), snapshot, cfg)
	}))
	err := store.ReadTx(t.Context(), reader, func(tx *sql.Tx) error {
		return store.CheckStartup(t.Context(), tx, cfg)
	})
	requireConflicts(t, err, 31, 34, 42, 35, 43)
	for _, n := range []int{10, 11, 12, 13, 14, 20, 21, 22, 30, 32, 33, 40, 41} {
		if strings.Contains(err.Error(), id(n)) {
			t.Errorf("startup error %q includes unrelated %s", err, id(n))
		}
	}
}

func TestStartupRetryPins(t *testing.T) {
	for _, mode := range []string{"backoff", "resume", "after gate retry"} {
		for _, account := range []string{"retired", "removed-account", "spare"} {
			t.Run(mode+"/"+account, func(t *testing.T) {
				cfg := startupConfig(t)
				reader, writer := database(t)
				writeTx(t, writer, func(tx *sql.Tx) {
					seedWorkType(t, tx)
					task(t, tx, 10, "running", nil)
					run(t, tx, 20, 10, "failed", account, at)
					run(t, tx, 21, 10, "waiting", nil, nil) // route lives on predecessor until admission
					switch mode {
					case "backoff":
						exec(t, tx, "UPDATE stage_runs SET retry_after=? WHERE id=?", half, id(21))
					case "resume":
						exec(t, tx, "UPDATE stage_runs SET failure_class='lost', session_id='resume-me' WHERE id=?", id(20))
						exec(t, tx, "UPDATE stage_runs SET resumed_from=? WHERE id=?", id(20), id(21))
					case "after gate retry":
						exec(t, tx, "UPDATE stage_runs SET failure_class='invalid_output' WHERE id=?", id(20))
						gate(t, tx, 30, 10, "failure", "open", nil)
						exec(t, tx, `UPDATE gates SET state='resolved', stage_run_id=?, answer_option='retry',
							answer_actor_kind='human', answer_actor_id='maintainer', closed_at=? WHERE id=?`, id(20), at, id(30))
					}
				})
				err := store.ReadTx(t.Context(), reader, func(tx *sql.Tx) error {
					return store.CheckStartup(t.Context(), tx, cfg)
				})
				if account == "spare" || mode == "after gate retry" {
					check(t, err)
				} else {
					requireConflicts(t, err, 10, 21)
				}
			})
		}
	}
	for _, predecessor := range []string{"missing", "without account"} {
		t.Run("corrupt backoff/"+predecessor, func(t *testing.T) {
			cfg := startupConfig(t)
			reader, writer := database(t)
			writeTx(t, writer, func(tx *sql.Tx) {
				seedWorkType(t, tx)
				task(t, tx, 10, "running", nil)
				if predecessor == "without account" {
					run(t, tx, 20, 10, "failed", nil, at)
				}
				run(t, tx, 21, 10, "waiting", nil, nil)
				exec(t, tx, "UPDATE stage_runs SET attempt=2, retry_after=? WHERE id=?", half, id(21))
			})
			err := store.ReadTx(t.Context(), reader, func(tx *sql.Tx) error {
				return store.CheckStartup(t.Context(), tx, cfg)
			})
			requireConflicts(t, err, 10, 21)
		})
	}
}

func TestStartupDeliveryRetryBackoff(t *testing.T) {
	cfg := startupConfig(t)
	reader, writer := database(t)
	const retry = "2026-11-26T00:01:00.000000000Z"
	writeTx(t, writer, func(tx *sql.Tx) {
		seedWorkType(t, tx)
		task(t, tx, 10, "running", nil)
		exec(t, tx, "UPDATE tasks SET current_stage='deliver' WHERE id=?", id(10))
		exec(t, tx, `INSERT INTO stage_runs(id,task_id,stage,kind,attempt,state,created_seq,created_at,
			started_at,ended_at,failure_class,retry_after)
			VALUES(?,?,'deliver','deliver',1,'failed',20,?,?,?,'transient',NULL),
			      (?,?,'deliver','deliver',2,'waiting',21,?,NULL,NULL,NULL,?)`,
			id(20), id(10), at, at, at, id(21), id(10), at, retry)
	})
	if err := store.ReadTx(t.Context(), reader, func(tx *sql.Tx) error {
		return store.CheckStartup(t.Context(), tx, cfg)
	}); err != nil {
		t.Fatalf("startup rejected an account-free delivery retry in backoff: %v", err)
	}
}

func TestStartupRequiresReposArray(t *testing.T) {
	cfg := startupConfig(t)
	reader, writer := database(t)
	seedWorkType(t, writer)
	task(t, writer, 10, "queued", nil) // Valid spec with repos: [].
	checkStartup := func(t *testing.T) error {
		t.Helper()
		return store.ReadTx(t.Context(), reader, func(tx *sql.Tx) error {
			return store.CheckStartup(t.Context(), tx, cfg)
		})
	}
	check(t, checkStartup(t))

	for _, v := range []struct{ name, spec string }{
		{"missing", `{}`},
		{"null", `{"repos":null}`},
	} {
		t.Run(v.name, func(t *testing.T) {
			exec(t, writer, "UPDATE tasks SET spec_json=? WHERE id=?", v.spec, id(10))
			requireConflicts(t, checkStartup(t), 10)
		})
	}
}
