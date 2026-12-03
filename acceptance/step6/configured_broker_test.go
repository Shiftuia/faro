package step6_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/config"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/dispatch"
	"github.com/Shiftuia/faro/engine"
)

func loadBrokerSelection(t *testing.T, selection string) contract.Config {
	t.Helper()
	declarations, err := filepath.Abs("../../config/work-types")
	must(t, err)
	base := string(file(t, "../step5/testdata/config.toml"))
	start := strings.Index(base, "[hostres]\n")
	end := strings.Index(base, "[limits]\n")
	if start < 0 || end <= start {
		t.Fatal("config fixture is missing its broker settings section")
	}
	client := fmt.Sprintf(`clients = [{name = "operator", actor = {kind = "human", id = "reviewer"}, may = ["read", "submit", "control"], token_sha256 = %q}]`, digest(token))
	const deliveryRepo = `[[repos]]
id = "second-brain"
path = "/faro/vault"
remote = "/faro/vault-remote"
main_branch = "main"

[agent_skills]`
	tokenFile := filepath.Join(t.TempDir(), "spare.token")
	must(t, os.WriteFile(tokenFile, []byte("CLAUDE_CODE_OAUTH_TOKEN=step6-fixture-token\n"), 0600))
	raw := strings.NewReplacer(
		"WORK_TYPES_DIR", declarations, "SKILLS_DIR", t.TempDir(), "TOKEN_FILE", tokenFile,
		`broker = "hostres"`, "broker = "+fmt.Sprintf("%q", selection),
		"clients = []", client, `id = "primary"`, `id = "hostres"`,
		"[agent_skills]", deliveryRepo,
	).Replace(base[:start] + base[end:])
	path := filepath.Join(t.TempDir(), "faro.toml")
	must(t, os.WriteFile(path, []byte(raw), 0600))
	cfg, err := config.Load(path)
	must(t, err)
	want(t, string(cfg.Broker), selection)
	return cfg
}

// AC-3. Config loading, engine construction and Run own broker selection and
// reconciliation. The test only supplies the dispatcher and worker reports.
func TestConfiguredBrokerRunsLifecycle(t *testing.T) {
	for _, selection := range []string{"none", "fake"} {
		t.Run(selection, func(t *testing.T) {
			cfg := loadBrokerSelection(t, selection)
			f := setupWithDeclarations(t, cfg, shipped.WorkTypes(t))
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				clock := func() time.Time { return instant(epoch).Add(time.Since(start)) }
				e := engine.New(f.db, f.cfg, commitSHA(), clock, nil)
				must(t, e.Startup(t.Context()))
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				done := make(chan error, 1)
				go func() { done <- e.Run(ctx) }()
				h := f.handler(e)
				task := contract.UUID(request(t, h, "/v1/tasks", token, intake(t, "configured-broker"), 201, "")["task_id"].(string))
				await := func(desc string, ready func() bool) {
					t.Helper()
					for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); advance(time.Second) {
						synctest.Wait()
						select {
						case err := <-done:
							t.Fatalf("Run returned %v while waiting for %s", err, desc)
						default:
						}
						if ready() {
							return
						}
					}
					t.Fatalf("Run did not reach %s with broker %q", desc, selection)
				}
				claim := func(stage string) (run, cmd contract.UUID) {
					t.Helper()
					await(stage+" admission", func() bool {
						return scalar[int](t, f.peer, `SELECT count(*) FROM stage_runs r JOIN outbox o ON o.stage_run_id=r.id
							WHERE r.task_id=? AND r.stage=? AND r.state='starting' AND o.kind='start_job' AND o.state='pending'`, task, stage) == 1
					})
					due := clock().Format("2006-01-02T15:04:05.000000000Z")
					must(t, dispatch.Once(t.Context(), f.peer, due, 1, e.ClaimCommandAttempt, func(c contract.CommandRecord, attempt int64) error {
						want(t, c.Kind, contract.CommandKindStartJob)
						want(t, *c.TaskID, task)
						want(t, attempt, int64(1))
						run, cmd = *c.StageRunID, c.ID
						want(t, scalar[string](t, f.peer, "SELECT stage FROM stage_runs WHERE id=?", run), stage)
						return nil
					}))
					if cmd == "" {
						t.Fatalf("%s start was never dispatched", stage)
					}
					await(stage+" capacity hold", func() bool { return capacity(t, f, run) == "held" })
					return run, cmd
				}

				run, cmd := claim("execute")
				local, err := broker.NewNone().Request(t.Context(), broker.Request{RunID: run, RequestID: cmd, Capacity: contract.JobCapacity{Key: "agent", CPUTokens: 1, MemMiB: 3072}})
				must(t, err)
				ref := scalar[string](t, f.peer, "SELECT broker_ref FROM stage_runs WHERE id=?", run)
				// A selector that always wires the unlimited broker cannot pass both cases.
				want(t, ref == string(local.Ref), selection == "none")
				session := scalar[string](t, f.peer, "SELECT json_extract(payload_json,'$.job.spec.agent.session.session_id') FROM outbox WHERE id=?", cmd)
				startReport := startedReport(t, f, task, run, cmd)
				startReport.Ts = contract.Timestamp(clock().Format(time.RFC3339Nano))
				startReport.Payload["session_id"] = session
				must(t, e.Submit(t.Context(), startReport))
				want(t, scalar[string](t, f.peer, "SELECT state FROM stage_runs WHERE id=?", run), "running")
				advance(time.Minute)
				end := endedReport(t, task, run, cmd, session, "done")
				end.Ts = contract.Timestamp(clock().Format(time.RFC3339Nano))
				invocation := end.Payload["invocations"].([]any)[0].(object)
				invocation["started_at"], invocation["ended_at"] = startReport.Ts, end.Ts
				must(t, e.Submit(t.Context(), end))
				await("execute capacity release", func() bool { return capacity(t, f, run) == "ended" })

				delivery, deliveryCmd := claim("deliver")
				end = example[contract.EventRecord](t, "event.stage-run-ended-succeeded")
				end.ID = contract.UUID(id(555))
				end.TaskID, end.StageRunID, end.CausationID = &task, &delivery, &deliveryCmd
				end.Ts = contract.Timestamp(clock().Format(time.RFC3339Nano))
				end.Payload["result"] = object{"schema": "faro/delivery.v2", "body": example[object](t, "delivery.delivered"), "routing_key": "delivered", "tree_sha": nil}
				end.Payload["invocations"], end.Payload["transcript"], end.Payload["running_s"] = []object{}, nil, 0
				must(t, e.Submit(t.Context(), end))
				await("delivery capacity release", func() bool { return capacity(t, f, delivery) == "ended" })
				want(t, scalar[string](t, f.peer, "SELECT state||'/'||outcome_code FROM tasks WHERE id=?", task), "done/delivered")
				cancel()
				if err := <-done; !errors.Is(err, context.Canceled) {
					t.Fatalf("Run returned %v after cancellation", err)
				}
			})
		})
	}
}
