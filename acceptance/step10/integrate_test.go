package step10_test

// Integrate through the writer, the dispatcher and the container worker on local Git (task 2260): once a task's
// checked change is delivered as its branch in the repo's live_path (the owner's own clone, main checked out), the
// integrate run fetches the main of the repo's declared remote, squashes the change onto it as one commit, pushes the
// commit to the remote's main fast-forward only and then moves the live_path's main fast-forward to it, its work tree
// following, and deletes the task's branch (task 2922). The job names that remote: the unit payload that runs the
// landing reads no config (task 3157). One integrate run per repo at a time, while other stages of other tasks run in
// parallel. Since task 48775 integrate runs no container and no check: the check stage archives the task's OpenSpec
// change before its own check, so the checked tree is the landing tree; integrate lands only when its squashed tree is
// exactly the tree the passed check checked (its result names that check as checked_by), and otherwise (main moved)
// ends unchecked with the merged commit, which the merged_check stage checks before integrate runs again. A conflict
// lands nothing and returns the task to implement; a red merged check returns it to implement with that check's
// verdict; a repo contract with [dev] integrate = "none" ends the task checked as before, its branch kept.
//
// Integrate (task 2260, `integrate_test.go`) runs `landingFlow` over `landingDeclaration` (dev.repo-lite's implement
// and check, the shipped dev.repo's deliver and integrate) with the `local-branch` Deliverer and no other new worker
// dependency. The repo's `live_path` is the owner's clone of origin with `main` checked out: integrate fetches main
// from it, lands there and deletes the task's branch there, never touching origin. The fake Podman runs an exec
// holding `openspec` as `openspec archive <id> -y` on its workdir; its check honours `check-writes` (an artifact path)
// and `check-moves-main` (a repo whose main takes one commit while the check runs). Expected: one squash commit on the
// fetched head (message title, summary, `faro task #<seq>`; Faro's author), main moved only fast-forward by its
// reflog, the owner's checkout on main and clean, no `faro/*` branch left; a moved main starts over (`attempts` 2, two
// check execs); a conflict creates no container; a red merged check keeps its commit in Faro's clone; a returned
// implement's input is the integrate result whole and the re-delivered change lands; `integrate = "none"` ends
// `skipped` with no container, the branch kept.

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/adapters/gitleaks"
	"github.com/Shiftuia/faro/adapters/localbranch"
	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/dispatch"
	"github.com/Shiftuia/faro/engine"
	"github.com/Shiftuia/faro/worker"
	"github.com/Shiftuia/faro/worktype"
)

// mainsLine and tasksLine are the two edits of src/main.go that conflict.
const (
	mainsLine = "package main\n\n// main's line\n"
	tasksLine = "package main\n\n// the task's line\n"
)

// landingDeclaration is dev.repo-lite's implement (its input_from adding integrate and merged_check) and check, then
// dev.repo's deliver, integrate and merged_check stages as v8's fixture carries them (v15's landing), active and named
// devProbe: a passed check delivers, a delivery integrates, landed ends landed, skipped ends checked, conflict goes back
// to implement once, unchecked goes to the merged check at most three times, a passed merged check goes back to
// integrate and a failed one to implement once, each bound then a failure gate; a failed check or a rejected delivery
// opens a failure gate.
func landingDeclaration(t *testing.T) []byte {
	t.Helper()
	var lite, dev map[string]any
	must(t, json.Unmarshal(shipped.WorkType(t, "dev.repo-lite"), &lite))
	must(t, json.Unmarshal(shipped.Released(t, "dev.repo", 8), &dev))
	find := func(d map[string]any, id string) map[string]any {
		for _, s := range d["stages"].([]any) {
			if m := s.(map[string]any); m["id"] == id {
				return m
			}
		}
		t.Fatalf("shipped %v has no stage %s", d["name"], id)
		return nil
	}
	impl := find(lite, "implement")
	impl["input_from"] = []any{"implement", "check", "integrate", "merged_check"}
	to := func(stage, gate, end any) map[string]any {
		return map[string]any{"stage": stage, "gate": gate, "end": end}
	}
	once := func(from, on string) map[string]any {
		return map[string]any{"from": from, "on": on, "to": to("implement", nil, nil),
			"max_traversals": 1, "exhausted": map[string]any{"gate": "failure", "end": nil}}
	}
	lite["name"], lite["status"] = devProbe, "active"
	delete(lite, "gaps")
	lite["stages"] = []any{impl, find(lite, "check"), find(dev, "deliver"), find(dev, "integrate"), find(dev, "merged_check")}
	lite["edges"] = []any{
		map[string]any{"from": "implement", "on": "done", "to": to("check", nil, nil)},
		map[string]any{"from": "implement", "on": "blocked", "to": to(nil, "decision", nil)},
		map[string]any{"from": "check", "on": "passed", "to": to("deliver", nil, nil)},
		map[string]any{"from": "check", "on": "failed", "to": to(nil, "failure", nil)},
		map[string]any{"from": "deliver", "on": "delivered", "to": to("integrate", nil, nil)},
		map[string]any{"from": "deliver", "on": "rejected", "to": to(nil, "failure", nil)},
		map[string]any{"from": "integrate", "on": "landed", "to": to(nil, nil, "landed")},
		map[string]any{"from": "integrate", "on": "skipped", "to": to(nil, nil, "checked")},
		once("integrate", "conflict"),
		map[string]any{"from": "integrate", "on": "unchecked", "to": to("merged_check", nil, nil),
			"max_traversals": 3, "exhausted": map[string]any{"gate": "failure", "end": nil}},
		map[string]any{"from": "merged_check", "on": "passed", "to": to("integrate", nil, nil)},
		once("merged_check", "failed"),
	}
	lite["terminal_outcomes"] = []any{"checked", "landed"}
	raw, err := json.Marshal(lite)
	must(t, err)
	return raw
}

// landingRepo is a fixture repo whose declared remote is a bare repository (logging every move of its refs) whose main
// holds the [dev] contract (dev, then the check table), a guide, a program and one OpenSpec capability, and whose
// live_path is the owner's clone of that remote with main checked out.
func landingRepo(t *testing.T, dev string) contract.ConfigReposElem {
	t.Helper()
	repo := devRepo(t, map[string]string{
		"faro-contract.toml":             devContract(dev),
		"docs/guide.md":                  "guide\n",
		"src/main.go":                    "package main\n",
		"openspec/specs/widgets/spec.md": "# widgets\n\nOld.\n",
	}, nil)
	root := filepath.Dir(string(repo.Path))
	git(t, root, "clone", "-q", "--bare", "-c", "core.logAllRefUpdates=always", repo.Remote, "remote.git")
	repo.Remote = filepath.Join(root, "remote.git")
	git(t, root, "clone", "-q", repo.Remote, "live")
	live := contract.AbsPath(filepath.Join(root, "live"))
	repo.LivePath = &live
	return repo
}

// laptopClone is a second clone of the repo's remote, the owner's other machine, made on first use.
func laptopClone(t *testing.T, repo contract.ConfigReposElem) string {
	t.Helper()
	root := filepath.Dir(string(repo.Path))
	laptop := filepath.Join(root, "laptop")
	if _, err := os.Stat(laptop); os.IsNotExist(err) {
		git(t, root, "clone", "-q", repo.Remote, "laptop")
	}
	return laptop
}

// laptopPush commits files on the remote's current main from the laptop clone and pushes it there, as the owner does
// from another machine; the live_path does not see it. It returns the pushed commit.
func laptopPush(t *testing.T, repo contract.ConfigReposElem, files map[string]string, message string) string {
	t.Helper()
	laptop := laptopClone(t, repo)
	git(t, laptop, "fetch", "-q", "origin")
	git(t, laptop, "reset", "-q", "--hard", "origin/main")
	commitFiles(t, laptop, files, message)
	git(t, laptop, "push", "-q", "origin", "HEAD:refs/heads/main")
	return git(t, laptop, "rev-parse", "HEAD")
}

// integrating is the fixture [dev] table with no integrate key; optingOut declares integrate = "none".
func integrating() string { return devTable("build", `["docs/"]`, "1024") }

func optingOut() string {
	return strings.Replace(integrating(), "\n\n[dev.check]", "\nintegrate = \"none\"\n\n[dev.check]", 1)
}

// landingFixture is landingRepo and the run fixture whose fake Podman PATH reaches the host's git.
func landingFixture(t *testing.T, dev string) (runFixture, contract.ConfigReposElem) {
	t.Helper()
	gitPath := lookGit(t)
	repo := landingRepo(t, dev)
	f := preparedRun(t)
	withGit(t, f, gitPath)
	return f, repo
}

// landingTask is one task of the flow: its title, the base_branch its spec names (main when nil) and its implement runs
// in order, each one's work and result members over a done result's.
type landingTask struct {
	title string
	base  *contract.Key
	steps []agentStep
}

// landingFlow runs its tasks, all submitted on repo before the first dispatch, through the writer, the dispatcher
// and the container worker with the local-branch Deliverer, on declaration (landingDeclaration when nil). A check run
// of the check stage exits 0; merged check run n (the merged_check stage, in the order their units start) exits
// mergedExits[n], 0 past them, after beforeMergedCheck; integrate run n runs no container, after beforeIntegrate.
// beforeRun and afterRun, when set, see every run's job just before and just after the worker executes it. testAuthor
// configures the role a declaration's write_tests stage names, as the dev role.
type landingFlow struct {
	repo                contract.ConfigReposElem
	declaration         []byte
	testAuthor          bool
	tasks               []landingTask
	mergedExits         []string
	beforeIntegrate     func(t *testing.T, fake fakePodman, n int, job contract.Job)
	beforeMergedCheck   func(t *testing.T, fake fakePodman, n int, job contract.Job)
	beforeRun, afterRun func(t *testing.T, job contract.Job)
	// waitOutBackoff moves the flow's clock past the earliest waiting retry whenever a round starts nothing, so the
	// ladder's backoff retries run; without it the clock stays at fixtureClock.
	waitOutBackoff bool
}

type landingOutcome struct {
	// details are the tasks' details in flow.tasks order.
	details []contract.TaskDetail
	// jobs are the published jobs by run.
	jobs map[contract.UUID]contract.Job
	// units are the units the worker submitted, by run.
	units map[contract.UUID]worker.UnitSpec
	// alongside holds, by integrate run, the other integrate runs admitted or running as its unit starts.
	alongside map[contract.UUID][]contract.UUID
	// parallel is true once an implement run's unit started while another task's implement run was admitted.
	parallel bool
	// writer, db and cfg are the flow's own, for what a test does after it (an owner's cancel, a GC sweep).
	writer *engine.Engine
	db     *sql.DB
	cfg    contract.Config
}

// activeRun is a run the writer admitted that has not ended.
func activeRun(r contract.StageRunRecord) bool {
	return r.State == contract.StageRunStateStarting || r.State == contract.StageRunStateRunning ||
		r.State == contract.StageRunStateStopping
}

func runLandingFlow(t *testing.T, f runFixture, flow landingFlow) landingOutcome {
	t.Helper()
	requireSandbox(t)
	ctx := withTimeout(t)
	db := migratedResearchDB(t)
	cfg := example[contract.Config](t, "config.example")
	configureRunRoots(&cfg, f)
	withDev(t, &cfg, flow.repo, 4096)
	cfg.Capacity["check"] = contract.CapacityRow{CPUTokens: 1, MemMiB: 4096}
	rev := contract.GitSHA(strings.Repeat("a", 40))
	local := broker.NewNone()
	clock := newFlowClock()
	writer := engine.NewWithBroker(db, cfg, suiteRoles(), clock.Now, nil, local)

	raw := flow.declaration
	if raw == nil {
		raw = landingDeclaration(t)
	}
	decls, err := worktype.Load(declaredSchemas(t, raw))
	must(t, err)
	must(t, writer.ApplyConfig(ctx, rev, []engine.WorkTypeBody{{Ref: decls[0].Ref, JSON: raw, Schemas: decls[0].Schemas}}))
	var ids []contract.UUID
	steps := map[contract.UUID][]agentStep{}
	for _, task := range flow.tasks {
		id := submitLanding(t, writer, flow.repo.ID, task.title, task.base)
		ids = append(ids, id)
		steps[id] = slices.Clone(task.steps)
	}
	detail := func(id contract.UUID) contract.TaskDetail {
		d, found, err := engine.TaskDetail(ctx, db, cfg, contract.Timestamp(clock.stamp(t)), id)
		must(t, err)
		if !found {
			t.Fatalf("task %s is missing", id)
		}
		return d
	}

	out := landingOutcome{jobs: map[contract.UUID]contract.Job{}, units: map[contract.UUID]worker.UnitSpec{}, alongside: map[contract.UUID][]contract.UUID{},
		writer: writer, db: db, cfg: cfg}
	units := &quietUnit{}
	deps := worker.Dependencies{
		State: writer, Systemd: units, Launcher: local.(broker.Launcher), Process: forbiddenHostProcess{},
		Now: clock.Now, Build: contract.FaroBuild{Version: "v0.0.0-test", Commit: rev}, Executable: "/fixture/faro", Checkout: pinnedCheckout, Repos: shipped.Remotes(cfg),
		Instructions:   func(context.Context, contract.Job) (string, error) { return "Fixture role", nil },
		SensitivePaths: sensitive, SecretScanner: gitleaks.New(string(cfg.Harvest.Gitleaks)),
		Deliverers: map[contract.Key]worker.Deliverer{"local-branch": localbranch.New(localbranch.Settings{GitTimeout: time.Minute})},
	}
	w := containerWorker(f.settings, deps)
	// Every run's unit executes on a worker with only what `faro worker exec` has (task 3157: the payload reads no
	// config, so the daemon's repo registry and its ports never reach it): what a run needs comes in its job.
	payloadDeps := deps
	payloadDeps.State, payloadDeps.Systemd, payloadDeps.Launcher = nil, nil, nil
	payloadDeps.Repos, payloadDeps.Clones, payloadDeps.GitCredentialHelper = nil, nil, ""
	payload := containerWorker(f.settings, payloadDeps)
	integrations, mergedChecks := 0, 0
	units.start = func(ctx context.Context, spec worker.UnitSpec) {
		var job contract.Job
		must(t, json.Unmarshal(read(t, filepath.Join(spec.Launch.Argv[len(spec.Launch.Argv)-1], "job.json")), &job))
		out.jobs[job.StageRunID], out.units[job.StageRunID] = job, spec
		f.fake.put(t, "running", runName(job.StageRunID))
		for _, id := range ids {
			for _, r := range detail(id).StageRuns {
				if r.ID == job.StageRunID || !activeRun(r) || r.Stage != job.Stage {
					continue
				}
				switch {
				case job.Kind == contract.StageKindIntegrate:
					out.alongside[job.StageRunID] = append(out.alongside[job.StageRunID], r.ID)
				case job.Stage == "implement" && id != job.TaskID:
					out.parallel = true
				}
			}
		}
		switch job.Kind {
		case contract.StageKindExecute:
			queue := steps[job.TaskID]
			if len(queue) == 0 {
				t.Fatalf("an unscripted %s run of task %s", job.Stage, job.TaskID)
			}
			step := queue[0]
			steps[job.TaskID] = queue[1:]
			f.fake.put(t, "turn-false", string(devTurn(t, job, step.result)))
			f.fake.put(t, "turn-true", string(devTurn(t, job, step.result)))
			step.edit(t, string(job.Paths.Workspace))
		case contract.StageKindDeliver:
		case contract.StageKindCheck:
			exit := "0"
			if job.Stage == "merged_check" {
				if mergedChecks < len(flow.mergedExits) {
					exit = flow.mergedExits[mergedChecks]
				}
				f.fake.put(t, "check-exit", exit)
				if flow.beforeMergedCheck != nil {
					flow.beforeMergedCheck(t, f.fake, mergedChecks, job)
				}
				mergedChecks++
				break
			}
			f.fake.put(t, "check-exit", exit)
		case contract.StageKindIntegrate:
			if flow.beforeIntegrate != nil {
				flow.beforeIntegrate(t, f.fake, integrations, job)
			}
			integrations++
		case contract.StageKindHuman:
			t.Fatalf("unexpected human stage job %s for task %s", job.StageRunID, job.TaskID)
		}
		if flow.beforeRun != nil {
			flow.beforeRun(t, job)
		}
		must(t, payload.Exec(ctx, string(job.Paths.RunDir)))
		if flow.afterRun != nil {
			flow.afterRun(t, job)
		}
	}
	handled := map[contract.UUID]bool{}
	for range 40 {
		started := 0
		must(t, dispatch.Once(ctx, db, clock.stamp(t), 20, writer.ClaimCommandAttempt, func(cmd contract.CommandRecord, attempt int64) error {
			if cmd.Kind != contract.CommandKindStartJob || handled[cmd.ID] {
				return nil
			}
			handled[cmd.ID] = true
			started++
			if err := writer.ReconcileCapacity(ctx); err != nil {
				return err
			}
			return w.Handle(ctx, cmd, attempt)
		}))
		must(t, writer.Schedule(ctx))
		if started == 0 {
			if !flow.waitOutBackoff || !clock.waitOutRetry(t, db) {
				break
			}
			must(t, writer.Schedule(ctx))
		}
	}
	for _, id := range ids {
		if len(steps[id]) != 0 {
			t.Errorf("task %s left %d scripted implement runs unrun\nruns %q", id, len(steps[id]), ended(detail(id).StageRuns))
		}
		out.details = append(out.details, detail(id))
	}
	return out
}

// declaredSchemas is raw, a declaration named devProbe, keyed as the loader takes it with the shipped result schemas
// its agent stages name.
func declaredSchemas(t *testing.T, raw []byte) map[string][]byte {
	t.Helper()
	var decl struct {
		Stages []struct {
			Agent *struct {
				ResultSchema string `json:"result_schema"`
			} `json:"agent"`
		} `json:"stages"`
	}
	must(t, json.Unmarshal(raw, &decl))
	all := shipped.AllSchemas(t)
	files := map[string][]byte{devProbe + ".json": raw}
	for _, s := range decl.Stages {
		if s.Agent != nil {
			file := "schemas/" + strings.TrimPrefix(s.Agent.ResultSchema, "faro/") + ".json"
			if raw, ok := all[file]; ok {
				files[file] = raw
			} else {
				files[file] = shipped.ResultSchemaFile(t, file)
			}
		}
	}
	return files
}

// submitLanding submits a task of the applied landing declaration titled title on repo (from base when not nil) and
// schedules it.
func submitLanding(t *testing.T, writer *engine.Engine, repo contract.Key, title string, base *contract.Key) contract.UUID {
	t.Helper()
	ctx := t.Context()
	spec := example[contract.TaskSpec](t, "task-spec.research")
	spec.WorkType, spec.Role, spec.Options, spec.Title = devProbe, nil, nil, title
	spec.IdempotencyKey = contract.IdempotencyKey("landing-" + strings.ReplaceAll(title, " ", "-"))
	spec.Repos = []contract.TaskRepo{{RepoID: repo, Kind: contract.RepoKindPrimary, BaseBranch: base}}
	reply, err := writer.CreateTask(ctx, contract.Actor{Kind: "human", ID: "reviewer"}, spec, contract.SHA256(strings.Repeat("b", 64)))
	must(t, err)
	must(t, writer.Schedule(ctx))
	return reply.TaskID
}

// integrateOutcome requires run to be a succeeded integrate run storing a faro/result.integrate.v5 result routed by
// its status, and returns that result.
func integrateOutcome(t *testing.T, run contract.StageRunRecord, status contract.IntegrateStatus) contract.IntegrateResult {
	t.Helper()
	if run.Stage != "integrate" || run.State != contract.StageRunStateSucceeded || run.Result == nil {
		t.Fatalf("%s run %s(%s) with result %v, want a succeeded integrate run with a result", run.Stage, run.State,
			optional(run.FailureClass), run.Result)
	}
	if run.ResultSchema == nil || *run.ResultSchema != contract.OutputContractFaroResultIntegrateV5 {
		t.Fatalf("result schema %v, want faro/result.integrate.v5", run.ResultSchema)
	}
	raw, err := json.Marshal(*run.Result)
	must(t, err)
	var result contract.IntegrateResult
	must(t, json.Unmarshal(raw, &result))
	if result.Status != status || run.RoutingKey == nil || string(*run.RoutingKey) != string(status) {
		t.Fatalf("status %s routed %v, want %s both", result.Status, run.RoutingKey, status)
	}
	return result
}

// wantLanded requires a landed result whose commit is set, naming check run checkedBy as the check it reuses, with
// attempts fetches and no path, and returns the commit.
func wantLanded(t *testing.T, r contract.IntegrateResult, attempts int, checkedBy contract.UUID) string {
	t.Helper()
	if r.Commit == nil || r.CheckedBy == nil || *r.CheckedBy != checkedBy {
		t.Fatalf("landed result %+v, want its commit and checked_by the check run %s", r, checkedBy)
	}
	equal(t, "landing attempts", r.Attempts, attempts)
	if len(r.Paths) != 0 {
		t.Errorf("landed paths %q, want none", r.Paths)
	}
	return string(*r.Commit)
}

// wantUnchecked requires an unchecked result on main whose merged tip commit, recorded as the run's output in Faro's
// clone, is built on main, and returns that tip commit.
func wantUnchecked(t *testing.T, repo contract.ConfigReposElem, run contract.StageRunRecord, main string) string {
	t.Helper()
	r := integrateOutcome(t, run, contract.IntegrateStatusUnchecked)
	equal(t, "unchecked main", string(r.Main), main)
	if r.Commit == nil || r.Tip == nil || r.CheckedBy != nil || len(r.Paths) != 0 {
		t.Fatalf("unchecked result %+v, want the merged commit and tip alone", r)
	}
	if run.Output == nil || run.Output.Commit != *r.Tip || string(run.Output.Base) != main {
		t.Fatalf("unchecked run output %+v, want the merged tip %s on %s", run.Output, *r.Tip, main)
	}
	if len(r.Members) == 1 {
		equal(t, "the merged commit's parents", parentsOf(t, string(repo.Path), string(*r.Tip)), main)
	}
	return string(*r.Tip)
}

// wantNoIntegrateContainer requires no integrate run of detail to have created a container or run a command: integrate
// runs no check (task 48775).
func wantNoIntegrateContainer(t *testing.T, f runFixture, detail contract.TaskDetail) {
	t.Helper()
	for _, r := range detail.StageRuns {
		if r.Stage != "integrate" {
			continue
		}
		if create, execs := checkContainer(t, f, r.ID); create != nil || len(execs) != 0 {
			t.Errorf("integrate run %s created container %q with %d commands, want none", r.ID, create, len(execs))
		}
	}
}

// parentsOf is commit's parents as git lists them.
func parentsOf(t *testing.T, dir, commit string) string {
	t.Helper()
	line := git(t, dir, "rev-list", "--parents", "-n", "1", commit)
	return strings.TrimSpace(strings.TrimPrefix(line, commit))
}

// liveMain is the main branch of the repo's live_path.
func liveMain(t *testing.T, repo contract.ConfigReposElem) string {
	t.Helper()
	return git(t, string(*repo.LivePath), "rev-parse", "refs/heads/main")
}

// gitSucceeds runs git in dir as git does and reports whether it exited 0.
func gitSucceeds(t *testing.T, dir string, args ...string) bool {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{"-c", "core.hooksPath=/dev/null"}, args...)...)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
	return cmd.Run() == nil
}

// wantOnlyFastForwards requires every move of main both in the repo's remote and in its live_path, by their ref logs,
// to go from a commit to one of its descendants.
func wantOnlyFastForwards(t *testing.T, repo contract.ConfigReposElem) {
	t.Helper()
	wantFastForwardsIn(t, repo.Remote)
	wantFastForwardsIn(t, string(*repo.LivePath))
}

// wantFastForwardsIn requires every logged move of main in the repository at dir to be a fast-forward.
func wantFastForwardsIn(t *testing.T, dir string) {
	t.Helper()
	logPath := git(t, dir, "rev-parse", "--path-format=absolute", "--git-path", "logs/refs/heads/main")
	raw, err := os.ReadFile(logPath)
	if os.IsNotExist(err) {
		return
	}
	must(t, err)
	zero := strings.Repeat("0", 40)
	for line := range strings.Lines(string(raw)) {
		fields := strings.Fields(line)
		if len(fields) < 2 || fields[0] == zero {
			continue
		}
		if !gitSucceeds(t, dir, "merge-base", "--is-ancestor", fields[0], fields[1]) {
			t.Errorf("main in %s moved from %s to %s, not a fast-forward", dir, fields[0], fields[1])
		}
	}
}

// wantOwnersCheckoutFollows requires the live_path's checkout still on main with a clean work tree and index.
func wantOwnersCheckoutFollows(t *testing.T, repo contract.ConfigReposElem) {
	t.Helper()
	live := string(*repo.LivePath)
	equal(t, "the owner's HEAD", git(t, live, "symbolic-ref", "HEAD"), "refs/heads/main")
	equal(t, "the owner's status", git(t, live, "status", "--porcelain", "--untracked-files=all"), "")
}

// taskBranches are the faro/* branches in the live_path.
func taskBranches(t *testing.T, repo contract.ConfigReposElem) string {
	t.Helper()
	return git(t, string(*repo.LivePath), "for-each-ref", "--format=%(refname)", "refs/heads/faro/")
}

// branchOf is the local-branch Deliverer's branch of the task.
func branchOf(task contract.TaskRecord) string {
	return "refs/heads/faro/" + strconv.FormatInt(int64(task.Seq), 10) + "-" + string(task.ID)[len(task.ID)-8:]
}

// commitMessage is the landing's message for the task whose implement result summarised summary.
func commitMessage(task contract.TaskRecord, summary string) string {
	return task.Spec.Title + "\n\n" + summary + "\n\nfaro task #" + strconv.FormatInt(int64(task.Seq), 10)
}

// commandsIn counts the execs into run's container whose argv holds word.
func commandsIn(t *testing.T, f runFixture, run contract.UUID, word string) int {
	t.Helper()
	n := 0
	for _, call := range f.fake.calls(t) {
		args := normalizeArgs(call)
		if args[0] == "exec" && slices.Contains(args, word) &&
			slices.ContainsFunc(args, func(a string) bool { return matchesFakeContainer(runName(run), a) }) {
			n++
		}
	}
	return n
}

func note(name, summary string) agentStep {
	return agentStep{stage: "implement", edit: editFiles(map[string]string{name: summary + "\n"}),
		result: map[string]any{"summary": summary}}
}

// treeOf is the tree commit holds in the git repository at dir.
func treeOf(t *testing.T, dir, commit string) string {
	t.Helper()
	return git(t, dir, "rev-parse", commit+"^{tree}")
}

// wantTree requires run to record tree as the tree it ran on or landed.
func wantTree(t *testing.T, run contract.StageRunRecord, tree string) {
	t.Helper()
	if run.TreeSHA == nil {
		t.Fatalf("%s run %s records no tree, want %s", run.Stage, run.ID, tree)
	}
	equal(t, string(run.Stage)+"'s tree", string(*run.TreeSHA), tree)
}

// Two tasks on one repo: their implement runs are admitted together, their integrate runs never are, and both land on
// main in turn, each one squash commit of its own change on top of the other's, with the task's title, summary and
// seq, by Faro's author. The first lands reusing its own check; main moved under the second, so its integrate ends
// unchecked, the merged check checks the merged commit and the next integrate lands exactly that tree, reusing the
// merged check. Every check and integrate run records the hash of its tree (task 124767, AC-2), so the landing without a
// merged check shows the tree its check passed. The remote's main holds both landings, the live_path's main follows it, main only moves fast-forward
// in both, the owner's checkout follows it clean, no integrate run ran a container and no task branch is left.
func TestTwoTasksOnOneRepoLandOnMainInSequence(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := landingFixture(t, integrating())
		m0 := liveMain(t, repo)
		out := runLandingFlow(t, f, landingFlow{repo: repo, tasks: []landingTask{
			{title: "Add note A", steps: []agentStep{note("notes/a.txt", "Adds note A.")}},
			{title: "Add note B", steps: []agentStep{note("notes/b.txt", "Adds note B.")}},
		}})
		if !out.parallel {
			t.Error("no implement run started while the other task's was admitted: the tasks did not run in parallel")
		}
		type landing struct {
			task          contract.TaskRecord
			result        contract.IntegrateResult
			checkedBy     contract.UUID
			merged        string
			file, summary string
		}
		var first, second *landing
		live := string(*repo.LivePath)
		for i, d := range out.details {
			if o := d.Task.Outcome; o == nil || o.Code != "landed" {
				t.Fatalf("task %d outcome %+v, want landed", i, o)
			}
			wantNoIntegrateContainer(t, f, d)
			l := &landing{task: d.Task, file: "notes/a.txt", summary: "Adds note A."}
			if i == 1 {
				l.file, l.summary = "notes/b.txt", "Adds note B."
			}
			runs, stages := runsOf(d)
			switch {
			case slices.Equal(stages, []contract.Key{"implement", "check", "deliver", "integrate"}):
				l.result, l.checkedBy = integrateOutcome(t, runs[3], contract.IntegrateStatusLanded), runs[1].ID
				tree := treeOf(t, string(repo.Path), string(checkVerdict(t, runs[1], contract.CheckStatusPassed).Commit))
				wantTree(t, runs[1], tree)
				wantTree(t, runs[3], tree)
				equal(t, "the first landing's tree", treeOf(t, live, string(*l.result.Commit)), tree)
				first = l
			case slices.Equal(stages, []contract.Key{"implement", "check", "deliver", "integrate", "merged_check", "integrate"}):
				l.merged = string(*integrateOutcome(t, runs[3], contract.IntegrateStatusUnchecked).Commit)
				equal(t, "the merged check's commit", string(checkVerdict(t, runs[4], contract.CheckStatusPassed).Commit), l.merged)
				l.result, l.checkedBy = integrateOutcome(t, runs[5], contract.IntegrateStatusLanded), runs[4].ID
				merged := treeOf(t, string(repo.Path), l.merged)
				if checked := treeOf(t, string(repo.Path), string(checkVerdict(t, runs[1], contract.CheckStatusPassed).Commit)); checked == merged {
					t.Fatalf("the merged tree %s is the checked one: a merged check had nothing to run for", merged)
				}
				for _, run := range runs[3:] {
					wantTree(t, run, merged)
				}
				second = l
			default:
				t.Fatalf("task %d ran %v (%q), want the first lander's four runs or the second's merged check", i, stages, ended(runs))
			}
			for _, integ := range runs {
				if integ.Stage == "integrate" {
					if others := out.alongside[integ.ID]; len(others) != 0 {
						t.Errorf("integrate run %s started while integrate runs %v were admitted", integ.ID, others)
					}
				}
			}
		}
		if first == nil || second == nil {
			t.Fatalf("landings %+v and %+v, want one task landing on an unmoved main and one after a merged check", first, second)
		}
		c1, c2 := wantLanded(t, first.result, 1, first.checkedBy), wantLanded(t, second.result, 1, second.checkedBy)
		equal(t, "the first landing's main", string(first.result.Main), m0)
		equal(t, "the second landing's main", string(second.result.Main), c1)
		equal(t, "the first landing's parents", parentsOf(t, live, c1), m0)
		equal(t, "the second landing's parents", parentsOf(t, live, c2), c1)
		equal(t, "the second landing's tree, the merged check's", treeOf(t, string(repo.Path), c2), treeOf(t, string(repo.Path), second.merged))
		equal(t, "the first landing's change", git(t, live, "diff", "--name-only", m0, c1), first.file)
		equal(t, "the second landing's change", git(t, live, "diff", "--name-only", c1, c2), second.file)
		equal(t, "live main", liveMain(t, repo), c2)
		for _, l := range []*landing{first, second} {
			commit := string(*l.result.Commit)
			equal(t, "landing message", strings.TrimSpace(git(t, live, "log", "-1", "--format=%B", commit)), commitMessage(l.task, l.summary))
			equal(t, "landing author", git(t, live, "log", "-1", "--format=%an <%ae>", commit), faroAuthor.Name+" <"+faroAuthor.Email+">")
			equal(t, "the owner's "+l.file, string(read(t, filepath.Join(live, filepath.FromSlash(l.file)))), l.summary+"\n")
		}
		equal(t, "the remote's main", mainHead(t, repo), c2)
		wantOnlyFastForwards(t, repo)
		wantOwnersCheckoutFollows(t, repo)
		equal(t, "task branches left", taskBranches(t, repo), "")
	})
}

// The owner pushed to the remote from another machine after the task's check and the live_path never pulled it: the
// integrate run builds on the remote's main, not the live_path's older one, and, that tree never checked, ends
// unchecked with the merged commit; the merged check passes it and the next integrate lands exactly that tree there as
// one commit on that head, and the live_path's main fast-forwards to it, the owner's pushed file and the task's both
// in its work tree.
func TestALandingBuildsOnTheRemotesMainAndTheLiveCheckoutFollows(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := landingFixture(t, integrating())
		m0 := liveMain(t, repo)
		live := string(*repo.LivePath)
		var pushed string
		out := runLandingFlow(t, f, landingFlow{repo: repo,
			tasks: []landingTask{{title: "Add a note", steps: []agentStep{{stage: "implement", edit: addNote}}}},
			beforeRun: func(t *testing.T, job contract.Job) {
				if job.Kind == contract.StageKindIntegrate && pushed == "" {
					pushed = laptopPush(t, repo, map[string]string{"laptop.txt": "pushed from the laptop\n"}, "the owner's push")
				}
			}})
		runs := wantStages(t, out.details[0], "implement", "check", "deliver", "integrate", "merged_check", "integrate")
		if job := out.jobs[runs[3].ID]; job.Spec.Integrate == nil || job.Spec.Integrate.Remote != repo.Remote {
			t.Fatalf("the integrate job's spec %+v, want it to name the repo's declared remote %s", job.Spec.Integrate, repo.Remote)
		}
		merged := wantUnchecked(t, repo, runs[3], pushed)
		if job := out.jobs[runs[4].ID]; job.Repos[0].Checkout == nil || string(job.Repos[0].Checkout.Commit) != merged {
			t.Fatalf("the merged check's checkout %+v, want the merged commit %s", job.Repos[0].Checkout, merged)
		}
		equal(t, "the merged check's commit", string(checkVerdict(t, runs[4], contract.CheckStatusPassed).Commit), merged)
		result := integrateOutcome(t, runs[5], contract.IntegrateStatusLanded)
		commit := wantLanded(t, result, 1, runs[4].ID)
		equal(t, "the landing's main", string(result.Main), pushed)
		equal(t, "the owner's push's parents", parentsOf(t, live, pushed), m0)
		equal(t, "landed parents", parentsOf(t, live, commit), pushed)
		equal(t, "the landed tree, the merged check's", treeOf(t, live, commit), treeOf(t, string(repo.Path), merged))
		equal(t, "the landing's change", git(t, live, "diff", "--name-only", pushed, commit), "notes/change.txt")
		equal(t, "the remote's main", mainHead(t, repo), commit)
		equal(t, "live main", liveMain(t, repo), commit)
		equal(t, "the owner's laptop.txt", string(read(t, filepath.Join(live, "laptop.txt"))), "pushed from the laptop\n")
		if o := out.details[0].Task.Outcome; o == nil || o.Code != "landed" {
			t.Fatalf("outcome %+v, want landed", o)
		}
		wantNoIntegrateContainer(t, f, out.details[0])
		wantOnlyFastForwards(t, repo)
		wantOwnersCheckoutFollows(t, repo)
		equal(t, "task branches left", taskBranches(t, repo), "")
	})
}

// The owner's checkout has an uncommitted edit when the landing reaches it: the remote's main already holds the
// landing, the live_path's main and the owner's edit stay as they were, and the integrate run fails transient for the
// retry ladder instead of ending landed.
func TestADirtyLiveCheckoutFailsTransientAfterTheRemoteHoldsTheLanding(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := landingFixture(t, integrating())
		m0 := liveMain(t, repo)
		live := string(*repo.LivePath)
		guide := filepath.Join(live, "docs", "guide.md")
		const edit = "guide, edited by the owner\n"
		var onRemote string
		out := runLandingFlow(t, f, landingFlow{repo: repo,
			tasks: []landingTask{{title: "Add a note", steps: []agentStep{{stage: "implement", edit: addNote}}}},
			beforeRun: func(t *testing.T, job contract.Job) {
				if job.Kind == contract.StageKindIntegrate {
					must(t, os.WriteFile(guide, []byte(edit), 0o600))
				}
			},
			afterRun: func(t *testing.T, job contract.Job) {
				if job.Kind == contract.StageKindIntegrate && onRemote == "" {
					onRemote = mainHead(t, repo)
				}
			}})
		runs, stages := runsOf(out.details[0])
		if len(stages) < 4 || !slices.Equal(stages[:4], []contract.Key{"implement", "check", "deliver", "integrate"}) {
			t.Fatalf("runs at %v (%q), want implement, check, deliver and integrate first", stages, ended(runs))
		}
		integ := runs[3]
		if integ.State != contract.StageRunStateFailed || optional(integ.FailureClass) != string(contract.FailureClassTransient) {
			t.Fatalf("the integrate run over a dirty live checkout ended %s(%s), want failed(transient)", integ.State,
				optional(integ.FailureClass))
		}
		if onRemote == m0 {
			t.Fatalf("the remote's main stayed at %s: the landing must reach the remote before the live checkout", m0)
		}
		equal(t, "the remote landing's parents", parentsOf(t, repo.Remote, onRemote), m0)
		equal(t, "the remote landing's change", git(t, repo.Remote, "diff", "--name-only", m0, onRemote), "notes/change.txt")
		equal(t, "live main", liveMain(t, repo), m0)
		equal(t, "the owner's edit", string(read(t, guide)), edit)
		if o := out.details[0].Task.Outcome; o != nil && o.Code == "landed" {
			t.Fatalf("outcome %+v, want the task not landed while its live checkout lags", o)
		}
		wantOnlyFastForwards(t, repo)
	})
}

// The task adds a completed OpenSpec change. The check stage archives it with `openspec archive <id> -y` in its own
// container before the repo check, records the archived tree as one commit on implement's output (its result's
// commit, the run's output) and checks that tree; what the check writes into its tree is never recorded. The delivery
// takes that commit, and on an unmoved main integrate lands exactly its tree reusing the check, with no container of
// its own, no archive and no check: the landed commit holds the archived spec and neither the change folder nor the
// changes archive folder.
func TestTheCheckArchivesTheTasksOpenSpecChangeAndIntegrateLandsThatTree(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := landingFixture(t, integrating())
		m0 := liveMain(t, repo)
		change := builtWidgetChange()
		change["notes/change.txt"] = "the agent's work\n"
		out := runLandingFlow(t, f, landingFlow{repo: repo,
			tasks: []landingTask{{title: "Change widgets", steps: []agentStep{{stage: "implement", edit: editFiles(change)}}}},
			beforeRun: func(t *testing.T, job contract.Job) {
				if job.Kind == contract.StageKindCheck {
					f.fake.put(t, "check-writes", ".tmpchk/artifact.txt")
				}
			}})
		d := out.details[0]
		runs := wantStages(t, d, "implement", "check", "deliver", "integrate")
		impl, check, deliver, integ := runs[0], runs[1], runs[2], runs[3]
		if impl.Output == nil {
			t.Fatalf("implement run %s recorded no output", impl.ID)
		}
		clone := string(repo.Path)
		checked := string(checkVerdict(t, check, contract.CheckStatusPassed).Commit)
		if checked == string(impl.Output.Commit) {
			t.Fatalf("the check checked implement's commit %s, want the archived tree recorded on top of it", checked)
		}
		equal(t, "the archived commit's parents", parentsOf(t, clone, checked), string(impl.Output.Commit))
		if check.Output == nil || string(check.Output.Commit) != checked || check.Output.Base != impl.Output.Commit {
			t.Fatalf("check output %+v, want the archived commit %s on implement's %s", check.Output, checked, impl.Output.Commit)
		}
		want := []string{"docs/guide.md", "faro-contract.toml", "notes/change.txt", "openspec/specs/widgets/spec.md", "src/main.go"}
		if files := strings.Fields(git(t, clone, "ls-tree", "-r", "--name-only", checked)); !slices.Equal(files, want) {
			t.Fatalf("checked tree %q, want %q: the change archived, no archive folder and no check artifact", files, want)
		}
		equal(t, "the archived spec", git(t, clone, "show", checked+":openspec/specs/widgets/spec.md"), "# widgets\n\nNew.")

		archives, checks := commandsIn(t, f, check.ID, "openspec"), commandsIn(t, f, check.ID, checkArgv[0])
		if archives != 1 || checks != 1 {
			t.Fatalf("the check run ran openspec %d and the check %d times, want once each", archives, checks)
		}
		var order []string
		for _, call := range f.fake.calls(t) {
			args := normalizeArgs(call)
			if args[0] != "exec" || !slices.ContainsFunc(args, func(a string) bool { return matchesFakeContainer(runName(check.ID), a) }) {
				continue
			}
			if i := slices.Index(args, "openspec"); i >= 0 {
				if !slices.Equal(args[i:], []string{"openspec", "archive", "demo-change", "-y"}) {
					t.Errorf("openspec argv %q, want openspec archive demo-change -y", args[i:])
				}
				order = append(order, "archive")
			} else if slices.Contains(args, checkArgv[0]) {
				order = append(order, "check")
			}
		}
		if !slices.Equal(order, []string{"archive", "check"}) {
			t.Errorf("check commands %v, want the archive before the check", order)
		}

		if deliver.Result == nil || (*deliver.Result)["commit"] != checked {
			t.Fatalf("delivery %v, want the archived commit %s the check passed", deliver.Result, checked)
		}
		commit := wantLanded(t, integrateOutcome(t, integ, contract.IntegrateStatusLanded), 1, check.ID)
		live := string(*repo.LivePath)
		equal(t, "landed parents", parentsOf(t, live, commit), m0)
		equal(t, "the landed tree, the checked one", treeOf(t, live, commit), treeOf(t, clone, checked))
		equal(t, "the remote's main", mainHead(t, repo), commit)
		wantNoIntegrateContainer(t, f, d)
		wantOwnersCheckoutFollows(t, repo)
		equal(t, "task branches left", taskBranches(t, repo), "")
	})
}

// Main moves while the task's check runs, and again while the merged check runs (the owner pushes from another
// machine): the first integrate ends unchecked on the first racing head, the merged check passes that merged commit,
// the second integrate finds main moved again and ends unchecked on the newer head, the second merged check passes
// that, and the third integrate lands exactly that tree there, reusing the second merged check; main only ever moved
// fast-forward on the remote and in the live_path.
func TestMainMovingAfterEachCheckSendsTheNewerMergedCommitToAnotherMergedCheck(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := landingFixture(t, integrating())
		m0 := liveMain(t, repo)
		live := string(*repo.LivePath)
		laptop := laptopClone(t, repo)
		out := runLandingFlow(t, f, landingFlow{repo: repo,
			tasks: []landingTask{{title: "Add a note", steps: []agentStep{{stage: "implement", edit: addNote}}}},
			beforeRun: func(t *testing.T, job contract.Job) {
				if job.Stage == "check" {
					f.fake.put(t, "check-moves-main", laptop)
				}
			},
			beforeMergedCheck: func(t *testing.T, fake fakePodman, n int, _ contract.Job) {
				if n == 0 {
					fake.put(t, "check-moves-main", laptop)
				}
			}})
		runs := wantStages(t, out.details[0], "implement", "check", "deliver", "integrate", "merged_check", "integrate",
			"merged_check", "integrate")
		r1 := integrateOutcome(t, runs[3], contract.IntegrateStatusUnchecked).Main
		equal(t, "the first racing commit's parents", parentsOf(t, live, string(r1)), m0)
		merged1 := wantUnchecked(t, repo, runs[3], string(r1))
		equal(t, "the first merged check's commit", string(checkVerdict(t, runs[4], contract.CheckStatusPassed).Commit), merged1)
		r2 := integrateOutcome(t, runs[5], contract.IntegrateStatusUnchecked).Main
		equal(t, "the second racing commit's parents", parentsOf(t, live, string(r2)), string(r1))
		merged2 := wantUnchecked(t, repo, runs[5], string(r2))
		equal(t, "the second merged check's commit", string(checkVerdict(t, runs[6], contract.CheckStatusPassed).Commit), merged2)
		result := integrateOutcome(t, runs[7], contract.IntegrateStatusLanded)
		commit := wantLanded(t, result, 1, runs[6].ID)
		equal(t, "landed main", string(result.Main), string(r2))
		equal(t, "landed parents", parentsOf(t, live, commit), string(r2))
		equal(t, "the landed tree, the second merged check's", treeOf(t, live, commit), treeOf(t, string(repo.Path), merged2))
		equal(t, "the landing's change", git(t, live, "diff", "--name-only", string(r2), commit), "notes/change.txt")
		equal(t, "the remote's main", mainHead(t, repo), commit)
		equal(t, "live main", liveMain(t, repo), commit)
		wantNoIntegrateContainer(t, f, out.details[0])
		wantOnlyFastForwards(t, repo)
		wantOwnersCheckoutFollows(t, repo)
		equal(t, "task branches left", taskBranches(t, repo), "")
	})
}

// mainMovesBeforeTheFirstIntegrate is a beforeIntegrate hook: just before the first integrate run, after the task's
// implement run was prepared on the remote's main, the owner pushes a commit editing the line the task edits to the
// remote from another machine, so the landing conflicts with it; *m1 is that commit.
func mainMovesBeforeTheFirstIntegrate(t *testing.T, repo contract.ConfigReposElem,
	m1 *string) func(*testing.T, fakePodman, int, contract.Job) {
	t.Helper()
	return func(t *testing.T, _ fakePodman, n int, _ contract.Job) {
		if n == 0 {
			*m1 = laptopPush(t, repo, map[string]string{"src/main.go": mainsLine}, "main edits the program")
		}
	}
}

// wantReturnedInput requires implement run impl's published job to take integ's stored result as its input.
func wantReturnedInput(t *testing.T, out landingOutcome, impl, integ contract.StageRunRecord) {
	t.Helper()
	job, ok := out.jobs[impl.ID]
	if !ok || job.Spec.Agent == nil {
		t.Fatalf("no published agent job for implement run %s", impl.ID)
	}
	in := job.Spec.Agent.Inputs.StageResult
	if in == nil || in.StageRunID != integ.ID || in.Stage != "integrate" || integ.RoutingKey == nil || in.RoutingKey != *integ.RoutingKey {
		t.Fatalf("implement input %+v, want integrate run %s's result", in, integ.ID)
	}
	got, err := json.Marshal(in.Body)
	must(t, err)
	want, err := json.Marshal(*integ.Result)
	must(t, err)
	equal(t, "implement's input body", string(got), string(want))
}

// After implement's base was fixed, the remote's main took a commit editing the line the task edits: the landing
// conflicts before any container, naming the path and that head, with main and the owner's checkout untouched;
// implement takes that result as its input, its rebased change is checked and delivered again, and the second
// integrate lands it on the same head, on the remote and in the live_path, which had not pulled that commit.
func TestAConflictReturnsToImplementAndTheRebasedChangeLands(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := landingFixture(t, integrating())
		live := string(*repo.LivePath)
		var m1 string
		out := runLandingFlow(t, f, landingFlow{repo: repo, tasks: []landingTask{{title: "Edit the program", steps: []agentStep{
			{stage: "implement", edit: editFiles(map[string]string{"src/main.go": tasksLine, "notes/change.txt": "the agent's work\n"})},
			{stage: "implement", edit: editFiles(map[string]string{"src/main.go": mainsLine})},
		}}},
			beforeIntegrate: mainMovesBeforeTheFirstIntegrate(t, repo, &m1)})
		runs := wantStages(t, out.details[0], "implement", "check", "deliver", "integrate", "implement", "check", "deliver", "integrate")
		conflict := integrateOutcome(t, runs[3], contract.IntegrateStatusConflict)
		equal(t, "conflict main", string(conflict.Main), m1)
		if !slices.Equal(conflict.Paths, []contract.RelPath{"src/main.go"}) || conflict.Commit != nil || conflict.CheckedBy != nil ||
			conflict.Attempts != 1 {
			t.Fatalf("conflict %+v, want the path src/main.go alone, no commit, no check reused, one fetch", conflict)
		}
		if create, execs := checkContainer(t, f, runs[3].ID); create != nil || len(execs) != 0 {
			t.Errorf("the conflicting landing created container %q with %d commands, want none", create, len(execs))
		}
		wantReturnedInput(t, out, runs[4], runs[3])

		// The rebased change was checked on m1 and main stayed there: the landing reuses that check.
		commit := wantLanded(t, integrateOutcome(t, runs[7], contract.IntegrateStatusLanded), 1, runs[5].ID)
		equal(t, "landed parents", parentsOf(t, live, commit), m1)
		equal(t, "the landing's change", git(t, live, "diff", "--name-only", m1, commit), "notes/change.txt")
		equal(t, "landed program", git(t, live, "show", commit+":src/main.go"), strings.TrimSpace(mainsLine))
		wantNoIntegrateContainer(t, f, out.details[0])
		if o := out.details[0].Task.Outcome; o == nil || o.Code != "landed" {
			t.Fatalf("outcome %+v, want landed", o)
		}
		equal(t, "the remote's main", mainHead(t, repo), commit)
		equal(t, "live main", liveMain(t, repo), commit)
		wantOnlyFastForwards(t, repo)
		wantOwnersCheckoutFollows(t, repo)
		equal(t, "task branches left", taskBranches(t, repo), "")
	})
}

// A change that conflicts again after its return (the returned run keeps its own line on the start Prepare rebased onto
// main, and main edits that line once more) conflicts a second time, naming the newer main, and that second conflict
// opens a failure gate on the second integrate run; the remote's main and the live_path's stay where they were.
func TestASecondConflictOpensAFailureGate(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := landingFixture(t, integrating())
		m0 := liveMain(t, repo)
		var m1, m2 string
		out := runLandingFlow(t, f, landingFlow{repo: repo, tasks: []landingTask{{title: "Edit the program", steps: []agentStep{
			{stage: "implement", edit: editFiles(map[string]string{"src/main.go": tasksLine})},
			{stage: "implement", edit: editFiles(map[string]string{"src/main.go": tasksLine, "notes/change.txt": "its own line kept\n"})},
		}}},
			beforeIntegrate: func(t *testing.T, fake fakePodman, n int, job contract.Job) {
				mainMovesBeforeTheFirstIntegrate(t, repo, &m1)(t, fake, n, job)
				if n == 1 {
					m2 = laptopPush(t, repo, map[string]string{"src/main.go": "package main\n\n// main's line, again\n"}, "main edits it again")
				}
			}})
		runs := wantStages(t, out.details[0], "implement", "check", "deliver", "integrate", "implement", "check", "deliver", "integrate")
		equal(t, "the first conflict's main", string(integrateOutcome(t, runs[3], contract.IntegrateStatusConflict).Main), m1)
		equal(t, "the second conflict's main", string(integrateOutcome(t, runs[7], contract.IntegrateStatusConflict).Main), m2)
		g := openFailureGate(out.details[0])
		if g == nil || g.StageRunID == nil || *g.StageRunID != runs[7].ID || g.Context.Source != contract.ContextSourceEdgeBound {
			t.Fatalf("open gate %+v, want a failure gate on the second integrate run from its edge's bound", g)
		}
		equal(t, "task state", out.details[0].Task.State, contract.TaskStateBlocked)
		equal(t, "the remote's main", mainHead(t, repo), m2)
		equal(t, "live main", liveMain(t, repo), m0)
		wantOnlyFastForwards(t, repo)
	})
}

// AC-3: main moved, and the merged check of the merged commit fails: nothing lands; implement takes that check's
// verdict as its input and starts from the merged commit (the change on the moved main), and its fix is checked,
// delivered and, main not having moved again, landed reusing that check, as one commit on the moved main.
func TestARedMergedCheckReturnsToImplementOnTheMergedCommitAndItsFixLands(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := landingFixture(t, integrating())
		red := "--- FAIL: TestMergedTree (0.01s)\nmerged tree broken\n"
		var m1 string
		out := runLandingFlow(t, f, landingFlow{repo: repo, mergedExits: []string{"3"},
			tasks: []landingTask{{title: "Add a note", steps: []agentStep{
				{stage: "implement", edit: addNote},
				{stage: "implement", edit: editFiles(map[string]string{"notes/fix.txt": "the fix\n"})},
			}}},
			beforeIntegrate: func(t *testing.T, _ fakePodman, n int, _ contract.Job) {
				if n == 0 {
					m1 = laptopPush(t, repo, map[string]string{"laptop.txt": "pushed from the laptop\n"}, "the owner's push")
				}
			},
			beforeMergedCheck: func(t *testing.T, fake fakePodman, _ int, _ contract.Job) { fake.put(t, "check-stdout", red) }})
		runs := wantStages(t, out.details[0], "implement", "check", "deliver", "integrate", "merged_check", "implement", "check",
			"deliver", "integrate")
		merged := wantUnchecked(t, repo, runs[3], m1)
		verdict := checkVerdict(t, runs[4], contract.CheckStatusFailed)
		equal(t, "the red merged check's commit", string(verdict.Commit), merged)
		if verdict.ExitCode == nil || *verdict.ExitCode != 3 || verdict.LogTail != red {
			t.Fatalf("red merged check %+v, want exit 3 with its output", verdict)
		}
		job, ok := out.jobs[runs[5].ID]
		if !ok || job.Spec.Agent == nil {
			t.Fatalf("no published agent job for implement run %s", runs[5].ID)
		}
		if in := job.Spec.Agent.Inputs.StageResult; in == nil || in.StageRunID != runs[4].ID || in.Stage != "merged_check" ||
			in.RoutingKey != contract.StageOutcomeFailed {
			t.Fatalf("implement input %+v, want the red merged check %s", in, runs[4].ID)
		}
		if c := job.Repos[0].Checkout; c == nil || string(c.Commit) != merged || c.FromRun != runs[3].ID {
			t.Fatalf("implement checkout %+v, want the merged commit %s from integrate run %s", c, merged, runs[3].ID)
		}

		commit := wantLanded(t, integrateOutcome(t, runs[8], contract.IntegrateStatusLanded), 1, runs[6].ID)
		live := string(*repo.LivePath)
		equal(t, "landed parents", parentsOf(t, live, commit), m1)
		equal(t, "the landing's change", git(t, live, "diff", "--name-only", m1, commit), "notes/change.txt\nnotes/fix.txt")
		equal(t, "the landed tree, the fix's check's", treeOf(t, live, commit),
			treeOf(t, string(repo.Path), string(checkVerdict(t, runs[6], contract.CheckStatusPassed).Commit)))
		equal(t, "the remote's main", mainHead(t, repo), commit)
		equal(t, "live main", liveMain(t, repo), commit)
		wantNoIntegrateContainer(t, f, out.details[0])
		wantOnlyFastForwards(t, repo)
		equal(t, "task branches left", taskBranches(t, repo), "")
	})
}

// A repo contract with [dev] integrate = "none": integrate ends skipped with no container, main and the owner's
// checkout stay as they were, the task's branch stays for a human merge and the task ends checked.
func TestARepoThatOptsOutKeepsItsBranchAndEndsChecked(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := landingFixture(t, optingOut())
		m0 := liveMain(t, repo)
		out := runLandingFlow(t, f, landingFlow{repo: repo,
			tasks: []landingTask{{title: "Add a note", steps: []agentStep{{stage: "implement", edit: addNote}}}}})
		d := out.details[0]
		runs := wantStages(t, d, "implement", "check", "deliver", "integrate")
		skipped := integrateOutcome(t, runs[3], contract.IntegrateStatusSkipped)
		equal(t, "skipped main", string(skipped.Main), m0)
		if skipped.Commit != nil || skipped.CheckedBy != nil || len(skipped.Paths) != 0 {
			t.Fatalf("skipped result %+v, want no commit, check or path", skipped)
		}
		if create, execs := checkContainer(t, f, runs[3].ID); create != nil || len(execs) != 0 {
			t.Errorf("the skipped landing created container %q with %d commands, want none", create, len(execs))
		}
		if o := d.Task.Outcome; o == nil || o.Code != "checked" {
			t.Fatalf("outcome %+v, want checked", o)
		}
		equal(t, "the remote's main", mainHead(t, repo), m0)
		equal(t, "live main", liveMain(t, repo), m0)
		checked := checkVerdict(t, runs[1], contract.CheckStatusPassed).Commit
		equal(t, "the task's branch", git(t, string(*repo.LivePath), "rev-parse", branchOf(d.Task)), string(checked))
		wantOwnersCheckoutFollows(t, repo)
	})
}
