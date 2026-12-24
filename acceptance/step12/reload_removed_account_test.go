package step12_test

import (
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/brokertest"
	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/mcp"
	"github.com/Shiftuia/faro/core/pricing"
	"github.com/Shiftuia/faro/engine"
	"github.com/Shiftuia/faro/worktype"
)

// spareRouting is the fixture with a second subscription account after the first, both one run at a time: the
// first task's run is admitted on primary-account.
func spareRouting(t *testing.T) *fixture {
	t.Helper()
	cfg := brokerConfig(t, example[contract.Config](t, "config.example"), "fake")
	spare := cfg.Routing.Accounts[0]
	spare.ID = "spare-account"
	cfg.Routing.Accounts = append(cfg.Routing.Accounts, spare)
	return setupWithDeclarations(t, cfg, map[string][]byte{"research.json": shipped.WorkType(t, "research")})
}

// reloadBodies are the fixture's declarations as a reload hands them to the engine.
func reloadBodies(t *testing.T) []engine.WorkTypeBody {
	t.Helper()
	files := shipped.WithSchemas(t, map[string][]byte{"research.json": shipped.WorkType(t, "research")})
	decls, err := worktype.Load(files)
	must(t, err)
	bodies := make([]engine.WorkTypeBody, 0, len(decls))
	for _, d := range decls {
		bodies = append(bodies, engine.WorkTypeBody{Ref: d.Ref, JSON: files[string(d.Ref.Name)+".json"], Schemas: d.Schemas})
	}
	return bodies
}

// withoutPrimary is cfg after the owner removed or disabled primary-account; spareCLI is the CLI of the account
// left (the routing table names subscription alone, so codex leaves no route).
func withoutPrimary(cfg contract.Config, how string, spareCLI contract.CLI) contract.Config {
	primary, spare := cfg.Routing.Accounts[0], cfg.Routing.Accounts[1]
	spare.CLI = spareCLI
	cfg.Routing.Accounts = []contract.Account{spare}
	if how == "disabled" {
		primary.Enabled = false
		cfg.Routing.Accounts = []contract.Account{primary, spare}
	}
	return cfg
}

// Task 20274 AC-2: the owner removes or disables the account a running run holds and reloads; the reload is
// applied and the run keeps its account. When that run then fails, the daemon keeps scheduling (endRun's
// Schedule) and a restart on the reloaded configuration starts: a session-loss end retries fresh on the account
// left, a transient end and a limit end with no other route open the failure gate on the run, and in no case does
// a retry pinned to the gone account wait in the database.
func TestRunOnARemovedAccountFailsWithoutStoppingTheDaemonOrARestart(t *testing.T) {
	for _, how := range []string{"removed", "disabled"} {
		for _, c := range []struct {
			name     string
			spareCLI contract.CLI
			failure  object
			retried  bool
		}{
			{"lost", contract.CLISubscription, object{"class": "lost", "error_code": nil, "http_status": nil, "resets_at": nil}, true},
			{"transient", contract.CLISubscription, object{"class": "transient", "error_code": nil, "http_status": nil, "resets_at": nil}, false},
			{"limit", contract.CLICodex, object{"resets_at": gateTime}, false},
		} {
			t.Run(how+"/"+c.name, func(t *testing.T) {
				f := spareRouting(t)
				now := instant(epoch)
				e := f.brokerEngine(func() time.Time { return now }, brokertest.NewFake("held"))
				task := submit(t, f.writes(e), "removed-account-"+c.name)
				must(t, e.Schedule(t.Context()))
				run1, cmd1, session1 := claimedJob(t, f, task)
				if _, _, route := admittedJob(t, f, run1); route != "subscription/primary-account" {
					t.Fatalf("attempt 1 routed %s, want primary-account", route)
				}

				next := withoutPrimary(f.cfg, how, c.spareCLI)
				_, err := e.Reload(t.Context(), next, pricing.Catalog{}, mcp.Registry{}, commitSHA(), reloadBodies(t))
				must(t, err)
				now = instant(minute)
				endRun(t, f, e, task, run1, cmd1, session1, c.failure)

				want(t, scalar[string](t, f.peer, "SELECT state FROM stage_runs WHERE id=?", run1), "failed")
				if c.retried {
					run2, state2, route2, resumed2 := attempt(t, f, task, 2)
					if route2 != "subscription/spare-account" || state2 != "starting" || resumed2.Valid {
						t.Fatalf("attempt 2 %s (%s) routed %q resumed from %v, want spare-account starting now, fresh",
							run2, state2, route2, resumed2)
					}
					want(t, scalar[int](t, f.peer, "SELECT count(*) FROM gates WHERE task_id=?", task), 0)
				} else {
					want(t, scalar[int](t, f.peer, "SELECT count(*) FROM stage_runs WHERE task_id=?", task), 1)
					want(t, scalar[int](t, f.peer,
						"SELECT count(*) FROM gates WHERE task_id=? AND stage_run_id=? AND kind='failure' AND state='open'", task, run1), 1)
				}
				want(t, scalar[int](t, f.peer,
					"SELECT count(*) FROM stage_runs WHERE task_id=? AND state='waiting' AND account_id='primary-account'", task), 0)

				restarted := engine.NewWithBroker(f.db, next, suiteRoles(), func() time.Time { return now }, nil, brokertest.NewFake("held"))
				must(t, restarted.Startup(t.Context()))
				must(t, restarted.Schedule(t.Context()))
			})
		}
	}
}

// Task 20274 AC-2: a restart while the run is still in flight on the removed or disabled account starts: the run
// keeps its account as it did across the reload, and its end, whatever it is, takes the ladder above.
func TestRestartWhileARunHoldsARemovedAccountStarts(t *testing.T) {
	for _, how := range []string{"removed", "disabled"} {
		t.Run(how, func(t *testing.T) {
			f := spareRouting(t)
			now := instant(epoch)
			e := f.brokerEngine(func() time.Time { return now }, brokertest.NewFake("held"))
			task := submit(t, f.writes(e), "restart-removed-account")
			must(t, e.Schedule(t.Context()))
			run1, cmd1, session1 := claimedJob(t, f, task)
			_, err := e.ClaimCommandAttempt(t.Context(), string(cmd1), 0, epoch)
			must(t, err)
			must(t, e.ReconcileCapacity(t.Context()))
			must(t, e.Submit(t.Context(), startedReport(t, f, task, run1, cmd1, session1)))

			next := withoutPrimary(f.cfg, how, contract.CLISubscription)
			_, err = e.Reload(t.Context(), next, pricing.Catalog{}, mcp.Registry{}, commitSHA(), reloadBodies(t))
			must(t, err)

			restarted := engine.NewWithBroker(f.db, next, suiteRoles(), func() time.Time { return now }, nil, brokertest.NewFake("held"))
			must(t, restarted.Startup(t.Context()))
			must(t, restarted.Schedule(t.Context()))
			want(t, scalar[string](t, f.peer, "SELECT coalesce(account_id, '') FROM stage_runs WHERE id=?", run1), "primary-account")
		})
	}
}
