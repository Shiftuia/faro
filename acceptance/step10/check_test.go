package step10_test

// The check stage end to end (E5, check-stage): once an rw-main implement run records its output, the writer admits
// the check stage, Prepare clones that output fresh, and one toolchain container with no model socket and no secret
// runs the repo contract's check. Its exit routes passed or failed, a failed check to a failure gate carrying the
// output's tail; a check that never ran is a failure class, not a verdict.
//
// `check_test.go` (E5, `check-stage`) runs an active copy of `dev.repo-lite` cut to `implement` and `check` (`passed`
// ends `checked`, `failed` opens a failure gate) through two dispatch rounds: the implement run harvests
// `notes/change.txt`, then the check run. It assumes `worker.Dependencies.Sandbox`, a port `*podman.Runtime`
// implements, set by reflection in `containerWorker`; a check job of kind `check` with workspace kind `rw-main`,
// `repos[0].checkout` the input output, `dev` (Prepare's toolchain, argv) and `spec.check` (image, env, `timeout_s`,
// `output_bytes`); the result `faro/result.check.v1` (`contract.CheckResult`); the gate context's `source: check` and
// `log_tail`; and `<run dir>/check.log`. The fake Podman runs an `exec` holding the contract argv's first word as the
// check: it writes `check-stderr`, then `check-stdout`, and exits `check-exit`, or with `check-hang` runs until its
// container is removed or it is killed. A test edits the check's start job in flight to drop its images or checkout.

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/adapters/gitleaks"
	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/dispatch"
	"github.com/Shiftuia/faro/engine"
	"github.com/Shiftuia/faro/store"
	"github.com/Shiftuia/faro/worker"
)

// checkDeclaration is the shipped dev.repo-lite reduced to implement and check, active: implement's done enters the
// check, passed ends checked and failed opens a failure gate. A non-empty image replaces the check stage's
// repo-toolchain with that [images.<key>] row.
func checkDeclaration(t *testing.T, image contract.Key) []byte {
	t.Helper()
	var d map[string]any
	must(t, json.Unmarshal(shipped.WorkType(t, "dev.repo-lite"), &d))
	d["name"], d["status"] = devProbe, "active"
	delete(d, "gaps")
	d["stages"] = d["stages"].([]any)[:2]
	if image != "" {
		d["stages"].([]any)[1].(map[string]any)["check"].(map[string]any)["image"] = string(image)
	}
	to := func(stage, gate, end any) map[string]any {
		return map[string]any{"stage": stage, "gate": gate, "end": end}
	}
	d["edges"] = []any{
		map[string]any{"from": "implement", "on": "done", "to": to("check", nil, nil)},
		map[string]any{"from": "implement", "on": "blocked", "to": to(nil, "decision", nil)},
		map[string]any{"from": "check", "on": "passed", "to": to(nil, nil, "checked")},
		map[string]any{"from": "check", "on": "failed", "to": to(nil, "failure", nil)},
	}
	raw, err := json.Marshal(d)
	must(t, err)
	return raw
}

// checkRepo is a fixture repo whose main branch's contract names toolchain build and the check checkArgv, then the
// extra lines of its [dev.check] table.
func checkRepo(t *testing.T, extra string) contract.ConfigReposElem {
	t.Helper()
	return devRepo(t, map[string]string{
		"faro-contract.toml": devContract(devTable("build", `["docs/"]`, "1024") + extra),
		"docs/guide.md":      "guide\n",
		"src/main.go":        "package main\n",
	}, nil)
}

// checkFixture is checkRepo with extra and the run fixture whose fake Podman PATH reaches the host's git, made in
// that order: the fixture's PATH holds nothing else.
func checkFixture(t *testing.T, extra string) (runFixture, contract.ConfigReposElem) {
	t.Helper()
	gitPath := lookGit(t)
	repo := checkRepo(t, extra)
	f := preparedRun(t)
	withGit(t, f, gitPath)
	return f, repo
}

// checkFlow is one task of the implement-then-check declaration through the writer, the dispatcher and the
// container worker on the fake Podman. The agent's turn adds notes/change.txt.
type checkFlow struct {
	repo contract.ConfigReposElem
	// startJob, when set, edits every start job's payload before the worker handles it.
	startJob func(job map[string]any)
	// beforeCheck runs with the fake Podman and the check run's published job before its payload.
	beforeCheck func(t *testing.T, fake fakePodman, job contract.Job)
	// execMayFail keeps a check payload's own error instead of failing the test.
	execMayFail bool
	// config, when set, edits the config after the fixture's own settings, before the writer starts.
	config func(cfg *contract.Config)
	// checkImage, when set, is the check stage's own image key instead of repo-toolchain.
	checkImage contract.Key
}

type checkOutcome struct {
	detail           contract.TaskDetail
	implement, check *contract.Job
	// db is the writer's database, open until the test ends.
	db *sql.DB
}

func runCheckFlow(t *testing.T, f runFixture, flow checkFlow) checkOutcome {
	t.Helper()
	requireSandbox(t)
	ctx := withTimeout(t)
	db := migratedResearchDB(t)
	cfg := example[contract.Config](t, "config.example")
	configureRunRoots(&cfg, f)
	withDev(t, &cfg, flow.repo, 4096)
	cfg.Capacity["check"] = contract.CapacityRow{CPUTokens: 1, MemMiB: 4096}
	if flow.config != nil {
		flow.config(&cfg)
	}
	rev := contract.GitSHA(strings.Repeat("a", 40))
	local := broker.NewNone()
	writer := engine.NewWithBroker(db, cfg, suiteRoles(), fixtureClock, nil, local)
	reply := submitDeclared(t, writer, checkDeclaration(t, flow.checkImage), flow.repo.ID, nil)

	out := checkOutcome{db: db}
	units := &quietUnit{}
	deps := worker.Dependencies{
		State: writer, Systemd: units, Launcher: local.(broker.Launcher), Process: forbiddenHostProcess{},
		Now: fixtureClock, Build: contract.FaroBuild{Version: "v0.0.0-test", Commit: rev}, Executable: "/fixture/faro", Checkout: pinnedCheckout, Repos: shipped.Remotes(cfg),
		Instructions:  func(context.Context, contract.Job) (string, error) { return "Fixture role", nil },
		SecretScanner: gitleaks.New(string(cfg.Harvest.Gitleaks)),
	}
	w := containerWorker(f.settings, deps)
	units.start = func(ctx context.Context, spec worker.UnitSpec) {
		var job contract.Job
		must(t, json.Unmarshal(read(t, filepath.Join(spec.Launch.Argv[len(spec.Launch.Argv)-1], "job.json")), &job))
		f.fake.put(t, "running", runName(job.StageRunID))
		if job.Kind != contract.StageKindCheck {
			out.implement = &job
			f.fake.put(t, "turn-false", string(devTurn(t, job, nil)))
			f.fake.put(t, "turn-true", string(devTurn(t, job, nil)))
			addNote(t, string(job.Paths.Workspace))
			must(t, w.Exec(ctx, string(job.Paths.RunDir)))
			return
		}
		out.check = &job
		if flow.beforeCheck != nil {
			flow.beforeCheck(t, f.fake, job)
		}
		if err := w.Exec(ctx, string(job.Paths.RunDir)); err != nil && !flow.execMayFail {
			t.Fatal(err)
		}
	}
	stamp, err := store.CanonicalTS(fixtureClock().Format(time.RFC3339Nano))
	must(t, err)
	handled := map[contract.UUID]bool{}
	// Round one runs implement; once its end is recorded, the writer admits the check for round two.
	for range 4 {
		started := 0
		must(t, dispatch.Once(ctx, db, stamp, 20, writer.ClaimCommandAttempt, func(cmd contract.CommandRecord, attempt int64) error {
			if cmd.Kind != contract.CommandKindStartJob || handled[cmd.ID] {
				return nil
			}
			handled[cmd.ID] = true
			started++
			if flow.startJob != nil {
				flow.startJob(cmd.Payload["job"].(map[string]any))
			}
			if err := writer.ReconcileCapacity(ctx); err != nil {
				return err
			}
			return w.Handle(ctx, cmd, attempt)
		}))
		if started == 0 {
			break
		}
		must(t, writer.Schedule(ctx))
	}
	detail, found, err := engine.TaskDetail(ctx, db, cfg, contract.Timestamp(stamp), reply.TaskID)
	must(t, err)
	if !found {
		t.Fatal("the checked task is missing")
	}
	out.detail = detail
	return out
}

// stageRun is the task's first run of stage.
func stageRun(t *testing.T, detail contract.TaskDetail, stage contract.Key) contract.StageRunRecord {
	t.Helper()
	for _, r := range detail.StageRuns {
		if r.Stage == stage {
			return r
		}
	}
	t.Fatalf("no %s run among %q", stage, ended(detail.StageRuns))
	return contract.StageRunRecord{}
}

// checkVerdict requires run to have succeeded with a stored check result routed by its status, and returns it.
func checkVerdict(t *testing.T, run contract.StageRunRecord, status contract.CheckStatus) contract.CheckResult {
	t.Helper()
	if run.State != contract.StageRunStateSucceeded || run.Result == nil {
		t.Fatalf("check run %s(%s) with result %v, want a succeeded run with a result", run.State, optional(run.FailureClass), run.Result)
	}
	if run.ResultSchema == nil || *run.ResultSchema != contract.OutputContractFaroResultCheckV1 {
		t.Fatalf("result schema %v, want faro/result.check.v1", run.ResultSchema)
	}
	raw, err := json.Marshal(*run.Result)
	must(t, err)
	var result contract.CheckResult
	must(t, json.Unmarshal(raw, &result))
	if result.Status != status || run.RoutingKey == nil || string(*run.RoutingKey) != string(status) {
		t.Fatalf("status %s routed %v, want %s both", result.Status, run.RoutingKey, status)
	}
	return result
}

// checkContainer is the create argv of run's container and every exec into it, normalized.
func checkContainer(t *testing.T, f runFixture, run contract.UUID) (create []string, execs [][]string) {
	t.Helper()
	for _, call := range f.fake.calls(t) {
		args := normalizeArgs(call)
		switch {
		case (args[0] == "create" || args[0] == "run") && option(args, "--name") == runName(run):
			if create != nil {
				t.Fatalf("two containers created for run %s", run)
			}
			create = args
		case args[0] == "exec" && slices.ContainsFunc(args, func(a string) bool { return matchesFakeContainer(runName(run), a) }):
			execs = append(execs, args)
		}
	}
	return create, execs
}

func TestCheckRunOnTheImplementOutputRoutesPassed(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := checkFixture(t, `env = [{name = "GOFLAGS", value = "-count=1 -trimpath"}, {name = "EMPTY", value = ""}]`+"\n")
		stdout := "ok  \tfixture/pkg\t0.012s\n"
		f.fake.put(t, "check-stdout", stdout)
		out := runCheckFlow(t, f, checkFlow{repo: repo, beforeCheck: func(t *testing.T, _ fakePodman, job contract.Job) {
			if len(job.Repos) != 1 || job.Repos[0].Checkout == nil {
				t.Fatalf("check job repos %+v, want one with its checkout commit", job.Repos)
			}
			ws := string(job.Paths.Workspace)
			checkIndependentCheckout(t, job, string(job.Repos[0].Checkout.Commit))
			equal(t, "the agent's work in the check's tree", string(read(t, filepath.Join(ws, "notes", "change.txt"))), "the agent's work\n")
		}})
		implement := stageRun(t, out.detail, "implement")
		if implement.State != contract.StageRunStateSucceeded || implement.Output == nil {
			t.Fatalf("implement %s(%s) with output %v, want a succeeded run with an output", implement.State,
				optional(implement.FailureClass), implement.Output)
		}
		commit := implement.Output.Commit
		result := checkVerdict(t, stageRun(t, out.detail, "check"), contract.CheckStatusPassed)
		equal(t, "commit", result.Commit, commit)
		equal(t, "image", result.Image, toolchainImage)
		if !slices.Equal(result.Argv, checkArgv) {
			t.Errorf("argv %q, want the contract's %q", result.Argv, checkArgv)
		}
		if result.ExitCode == nil || *result.ExitCode != 0 || result.Signal != nil || result.TimedOut {
			t.Errorf("exit %v, signal %v, timed out %v, want exit 0 alone", result.ExitCode, result.Signal, result.TimedOut)
		}
		equal(t, "output bytes", result.OutputBytes, len(stdout))
		equal(t, "truncated", result.Truncated, false)
		equal(t, "log tail", result.LogTail, stdout)
		if o := out.detail.Task.Outcome; o == nil || o.Code != "checked" || len(out.detail.Gates) != 0 {
			t.Fatalf("outcome %+v and gates %+v, want the passed edge's end checked and no gate", o, out.detail.Gates)
		}

		job := out.check
		equal(t, "kind", job.Kind, contract.StageKindCheck)
		equal(t, "capacity", job.Capacity.Key, contract.Key("check"))
		equal(t, "checkout commit", job.Repos[0].Checkout.Commit, commit)
		equal(t, "checkout run", job.Repos[0].Checkout.FromRun, implement.ID)
		if job.Spec.Check == nil || job.Dev == nil {
			t.Fatalf("published check job spec %+v, dev %+v, want both", job.Spec, job.Dev)
		}
		c := job.Spec.Check
		equal(t, "published image", c.Image, toolchainImage)
		if !slices.Equal(job.Dev.CheckArgv, checkArgv) {
			t.Errorf("published argv %q, want %q", job.Dev.CheckArgv, checkArgv)
		}
		wantEnv := []contract.CheckSpecEnvElem{{Name: "GOFLAGS", Value: "-count=1 -trimpath"}, {Name: "EMPTY", Value: ""}}
		if !slices.Equal(c.Env, wantEnv) {
			t.Errorf("published env %+v, want %+v", c.Env, wantEnv)
		}
		if c.TimeoutS == nil || *c.TimeoutS != 1800 || c.OutputBytes == nil || *c.OutputBytes != 16777216 {
			t.Errorf("published timeout %v and output cap %v, want the defaults 1800 and 16777216", c.TimeoutS, c.OutputBytes)
		}
	})
}

func TestCheckFailureOpensAFailureGateWithTheLogTail(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := checkFixture(t, "")
		stdout := "go vet ./...\nFAIL\tfixture/pkg\t0.020s\nlast failing line\n"
		f.fake.put(t, "check-stdout", stdout)
		f.fake.put(t, "check-exit", "3")
		out := runCheckFlow(t, f, checkFlow{repo: repo})
		run := stageRun(t, out.detail, "check")
		result := checkVerdict(t, run, contract.CheckStatusFailed)
		if result.ExitCode == nil || *result.ExitCode != 3 || result.TimedOut {
			t.Errorf("exit %v, timed out %v, want exit 3", result.ExitCode, result.TimedOut)
		}
		equal(t, "log tail", result.LogTail, stdout)

		if len(out.detail.Gates) != 1 {
			t.Fatalf("gates %+v, want one failure gate", out.detail.Gates)
		}
		gate := out.detail.Gates[0]
		equal(t, "gate kind", gate.Kind, contract.GateKindFailure)
		equal(t, "gate state", gate.State, contract.GateStateOpen)
		if gate.StageRunID == nil || *gate.StageRunID != run.ID {
			t.Errorf("gate run %v, want the check run %s", gate.StageRunID, run.ID)
		}
		equal(t, "context source", gate.Context.Source, contract.ContextSourceCheck)
		if gate.Context.LogTail == nil || *gate.Context.LogTail != result.LogTail {
			t.Errorf("gate log tail %v, want the result's %q", gate.Context.LogTail, result.LogTail)
		}
		if !strings.Contains(gate.Question, "last failing line") {
			t.Errorf("question %q does not hold the tail's last line", gate.Question)
		}
		equal(t, "task state", out.detail.Task.State, contract.TaskStateBlocked)
	})
}

func TestCheckTimeoutIsAFailedVerdict(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := checkFixture(t, "timeout_s = 1\n")
		f.fake.put(t, "check-stdout", "=== RUN   TestForever\n")
		f.fake.put(t, "check-hang", "")
		out := runCheckFlow(t, f, checkFlow{repo: repo})
		result := checkVerdict(t, stageRun(t, out.detail, "check"), contract.CheckStatusFailed)
		if !result.TimedOut || result.ExitCode != nil {
			t.Errorf("timed out %v with exit %v, want a timeout and no exit code", result.TimedOut, result.ExitCode)
		}
		equal(t, "log tail", result.LogTail, "=== RUN   TestForever\n")
		if len(out.detail.Gates) != 1 || out.detail.Gates[0].Kind != contract.GateKindFailure {
			t.Fatalf("gates %+v, want one failure gate", out.detail.Gates)
		}
		if _, err := os.Stat(filepath.Join(f.fake.root, "running")); !os.IsNotExist(err) {
			t.Errorf("the check's container is still running: %v", err)
		}
	})
}

func TestCheckThatCannotStartIsAFailureNotAVerdict(t *testing.T) {
	t.Parallel()
	onCheckJob := func(edit func(job map[string]any)) func(map[string]any) {
		return func(job map[string]any) {
			if job["kind"] == "check" {
				edit(job)
			}
		}
	}
	for _, tc := range []struct {
		name    string
		flow    checkFlow
		class   contract.FailureClass
		created bool
	}{
		{name: "toolchain missing", class: contract.FailureClassToolchainMissing,
			flow: checkFlow{startJob: onCheckJob(func(job map[string]any) {
				job["dev"].(map[string]any)["images"] = map[string]any{}
			})}},
		{name: "container cannot start", class: contract.FailureClassSpawnError, created: true,
			flow: checkFlow{beforeCheck: func(t *testing.T, fake fakePodman, _ contract.Job) {
				fake.put(t, "refuse-start", "")
			}}},
		{name: "no checkout commit", class: contract.FailureClassProtocolError,
			flow: checkFlow{startJob: onCheckJob(func(job map[string]any) {
				job["repos"].([]any)[0].(map[string]any)["checkout"] = nil
			})}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			withAdapter(t, func(t *testing.T) {
				f, repo := checkFixture(t, "")
				flow := tc.flow
				flow.repo, flow.execMayFail = repo, true
				out := runCheckFlow(t, f, flow)
				run := stageRun(t, out.detail, "check")
				if run.State != contract.StageRunStateFailed || run.FailureClass == nil || *run.FailureClass != tc.class {
					t.Fatalf("check run %s(%s), want failed(%s)", run.State, optional(run.FailureClass), tc.class)
				}
				if run.Result != nil || run.RoutingKey != nil {
					t.Errorf("a check that never ran stored result %v routed %v", run.Result, run.RoutingKey)
				}
				if create, execs := checkContainer(t, f, run.ID); (create != nil) != tc.created || len(execs) != 0 {
					t.Errorf("check container created %v with %d commands, want created %v and none", create != nil, len(execs), tc.created)
				}
			})
		})
	}
}

func TestCheckContainerHoldsNoModelSocketOrSecret(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		const token = "check-fixture-token-value"
		f, repo := checkFixture(t, `env = [{name = "GOFLAGS", value = "-count=1 -trimpath"}, {name = "GOCACHE", value = "/scratch/go-build"}]`+"\n")
		f.settings.environ = environWith(map[string]string{"CLAUDE_CODE_OAUTH_TOKEN": token, "FARO_FIXTURE_SECRET": token})
		out := runCheckFlow(t, f, checkFlow{repo: repo})
		run := stageRun(t, out.detail, "check")
		checkVerdict(t, run, contract.CheckStatusPassed)
		create, execs := checkContainer(t, f, run.ID)
		if create == nil || len(execs) != 1 {
			t.Fatalf("check container %q with %d commands, want one container and one command", create, len(execs))
		}
		exec := execs[0]
		ws := string(out.check.Paths.Workspace)

		mounts := bindMounts(create)
		if ro, ok := mounts[ws]; !ok || ro || len(mounts) != 2 || !mounts[objectStore(out.check.Repos[0])] {
			t.Errorf("bind mounts %v, want a writable checkout and its read-only object store", mounts)
		}
		var scratch bool
		for _, v := range values(create, "--tmpfs") {
			scratch = scratch || strings.HasPrefix(v, "/scratch:")
		}
		if !scratch || !hasOption(create, "--pull", "never") || !slices.Contains(create, toolchainImage) || option(create, "--entrypoint") == "" {
			t.Errorf("container %q, want /scratch, --pull=never, the toolchain image and Faro's own entrypoint", create)
		}
		allowed := map[string]bool{"TMPDIR": true, "GOFLAGS": true, "GOCACHE": true}
		for name := range genericThreadVars(fixtureCPUTokens) {
			allowed[name] = true
		}
		for _, args := range [][]string{create, exec} {
			for _, arg := range args {
				if strings.Contains(arg, token) || strings.Contains(arg, "CLAUDE_") || strings.Contains(arg, "ANTHROPIC_") ||
					strings.Contains(arg, "FARO_") || strings.Contains(arg, "PROXY") || strings.HasPrefix(arg, "--env-") {
					t.Errorf("argument %q reaches the check: %q", arg, args)
				}
			}
			for _, kv := range values(args, "--env") {
				name, _, literal := strings.Cut(kv, "=")
				if !literal || !allowed[name] {
					t.Errorf("--env %q, want only TMPDIR, the thread budget and the contract's names, each given a value", kv)
				}
			}
		}
		for _, kv := range []string{"GOFLAGS=-count=1 -trimpath", "GOCACHE=/scratch/go-build"} {
			if !hasOption(exec, "--env", kv) {
				t.Errorf("the check command lacks %s: %q", kv, exec)
			}
		}
		equal(t, "workdir", option(exec, "--workdir"), ws)
		if !slices.Equal(exec[len(exec)-len(checkArgv):], checkArgv) {
			t.Errorf("exec %q does not end with the argv %q", exec, checkArgv)
		}
	})
}

func TestCheckOutputIsCappedAndItsTailSanitised(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := checkFixture(t, "output_bytes = 4096\n")
		stderr := "stderr-first-line\n"
		lastLine := "last line é ✓\n"
		stdout := strings.Repeat("0123456789abcdef\n", 3000) +
			"\x1b[31mred\x1b[0m\r\n" + "bad \xff\xfe bytes\n" + "nul \x00 c1 \xc2\x85 tab\there\n" + lastLine
		f.fake.put(t, "check-stderr", stderr)
		f.fake.put(t, "check-stdout", stdout)
		out := runCheckFlow(t, f, checkFlow{repo: repo})
		result := checkVerdict(t, stageRun(t, out.detail, "check"), contract.CheckStatusPassed)
		equal(t, "output bytes", result.OutputBytes, len(stderr)+len(stdout))
		equal(t, "truncated", result.Truncated, true)

		log := filepath.Join(string(out.check.Paths.RunDir), "check.log")
		info, err := os.Stat(log)
		must(t, err)
		equal(t, "check.log size", info.Size(), int64(4096))
		equal(t, "check.log mode", info.Mode().Perm(), os.FileMode(0o600))
		if !strings.Contains(string(read(t, log)), stderr) {
			t.Errorf("check.log lacks the stderr line written first")
		}

		tail := result.LogTail
		if !utf8.ValidString(tail) || len(tail) > 16384 || !strings.HasSuffix(tail, lastLine) {
			t.Fatalf("tail of %d bytes (valid %v) ending %q, want valid UTF-8 of at most 16384 bytes ending with the last line",
				len(tail), utf8.ValidString(tail), tail[max(0, len(tail)-40):])
		}
		// The tail reaches far past the stored 4096 bytes: the output is read whole.
		if len(tail) < 16000 {
			t.Errorf("tail holds %d bytes, want close to 16384 of an output of %d", len(tail), result.OutputBytes)
		}
		for _, r := range tail {
			if (r < 0x20 && r != '\t' && r != '\n') || (r >= 0x7f && r <= 0x9f) {
				t.Fatalf("tail holds control %U", r)
			}
		}
		for _, want := range []string{"�[31mred�[0m�\n", "bad �", "� bytes\n", "nul � c1 � tab\there\n"} {
			if !strings.Contains(tail, want) {
				t.Errorf("tail lacks %q", want)
			}
		}
	})
}

// Every container gets Podman's default rootless network, as the owner's own agents have: neither an implement
// run's nor its check run's container chooses a network, mounts a socket or carries a proxy variable, and the
// agent's turns name no proxy, since the CLI reaches the model API directly.
func TestAgentAndCheckContainersUseTheDefaultNetwork(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := checkFixture(t, "")
		out := runCheckFlow(t, f, checkFlow{repo: repo})
		checkVerdict(t, stageRun(t, out.detail, "check"), contract.CheckStatusPassed)
		for _, run := range []contract.StageRunRecord{stageRun(t, out.detail, "implement"), stageRun(t, out.detail, "check")} {
			create, execs := checkContainer(t, f, run.ID)
			if create == nil || len(execs) == 0 {
				t.Fatalf("%s: container %q, execs %d", run.Stage, create, len(execs))
			}
			checkDefaultNetwork(t, create)
			for src := range bindMounts(create) {
				if strings.HasSuffix(src, ".sock") {
					t.Errorf("%s mounts the socket %s", run.Stage, src)
				}
			}
			for _, args := range append(execs, create) {
				for _, env := range values(args, "--env") {
					if name, _, _ := strings.Cut(env, "="); strings.Contains(strings.ToUpper(name), "PROXY") {
						t.Errorf("%s %s sets %q", run.Stage, args[0], env)
					}
				}
			}
		}
	})
}
