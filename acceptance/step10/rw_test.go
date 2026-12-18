package step10_test

// Writable (rw-main) runs end to end on the fake Podman: the writer builds the start job, Prepare clones the repo
// and reads [dev] from the main branch's contract, and the container mounts the whole checkout writable. A missing
// [dev], an unknown toolchain or no room for /scratch starts no container.
//
// `rw_test.go` (E3, `writable-workspace`) runs an active one-stage copy of `dev.repo-lite` through the writer,
// `worker.Handle` with `prepare.IndependentCheckout` and the fake Podman, on local Git repos. It assumes the generated
// `contract.Job.Dev` (`DevSpec`), `JobReposElem.BaseBranch` and `Checkout`, `TaskRepo.BaseBranch` and
// `FailureClassToolchainMissing`. Prepare publishes the resolved toolchain ref in `agent_spec.image` and fills `dev`.
// The launch reads its mounts from the published job. A test edits the start job's `repos[0].checkout` in flight,
// standing in for core's choice (step3 pins that).
//
// `simplify-harvest` drops `worker.Runner`'s `ProtectedPaths`: the published job lists the contract's protected paths
// alone and no read-only path, and the container mounts the whole checkout writable. It assumes
// `worker.Dependencies.SensitivePaths []contract.RelPath`, the entries the payload's composition hands the harvest,
// whose matches a commit names in `Faro-Sensitive` trailers. The worker's `worker_prepare_failed` warning names the
// repo and the `[dev]` condition.

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/adapters/gitleaks"
	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/dispatch"
	"github.com/Shiftuia/faro/engine"
	"github.com/Shiftuia/faro/store"
	"github.com/Shiftuia/faro/worker"
	"github.com/Shiftuia/faro/worktype"
)

const (
	toolchainImage = "localhost/faro-toolchain@sha256:7777777777777777777777777777777777777777777777777777777777777777"
	devProbe       = "dev.rw-probe"
	devSchemaFile  = "schemas/result.dev.v2.json"
)

// sensitive is Faro's sensitive entries and then the Claude CLI's, as the payload's composition hands them to the
// worker.
var sensitive = []contract.RelPath{".github/", ".gitattributes", ".gitmodules", ".envrc", ".vscode/", ".devcontainer/",
	".claude/", ".mcp.json"}

// checkArgv is the fixture contract's check, one argument holding a space.
var checkArgv = []string{"./scripts/verify.sh", "--suite", "two words"}

// devContract is a repo contract of the fixture repo; dev is its [dev] table, or "" for none.
func devContract(dev string) string {
	return "contract = \"faro.repo-contract.v1\"\nrepo_id = \"fixture\"\nenv = []\n" + dev
}

// devTable is a [dev] table naming toolchain, protected paths and scratch, with the check checkArgv.
func devTable(toolchain, protected string, scratch string) string {
	return "\n[dev]\ntoolchain = \"" + toolchain + "\"\nprotected_paths = " + protected + "\nscratch_mib = " + scratch +
		"\n\n[dev.check]\nargv = [\"./scripts/verify.sh\", \"--suite\", \"two words\"]\n"
}

// devRepo is a fixture repo whose origin main holds files (a value starting "->" is a link to the rest) and
// faro-contract.toml; base, when non-nil, adds a branch "feature" off main holding its own files. The returned
// clone is what Prepare fetches into.
func devRepo(t *testing.T, main map[string]string, base map[string]string) contract.ConfigReposElem {
	t.Helper()
	root := shortDir(t)
	origin := filepath.Join(root, "origin")
	git(t, root, "init", "-q", "-b", "main", "--object-format=sha1", "origin")
	commitFiles(t, origin, main, "origin main")
	if base != nil {
		git(t, origin, "switch", "-q", "-c", "feature")
		commitFiles(t, origin, base, "base branch")
		git(t, origin, "switch", "-q", "main")
	}
	git(t, root, "clone", "-q", origin, "clone")
	return contract.ConfigReposElem{ID: "fixture", MainBranch: "main", Remote: origin, Path: contract.AbsPath(filepath.Join(root, "clone"))}
}

func commitFiles(t *testing.T, dir string, files map[string]string, message string) {
	t.Helper()
	for name, content := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		must(t, os.MkdirAll(filepath.Dir(path), 0o700))
		_ = os.Remove(path)
		if target, link := strings.CutPrefix(content, "->"); link {
			must(t, os.Symlink(target, path))
			continue
		}
		must(t, os.WriteFile(path, []byte(content), 0o600))
	}
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-qm", message)
}

// devDeclaration is the shipped dev.repo-lite reduced to its implement stage, active: done ends checked, blocked
// opens a decision gate.
func devDeclaration(t *testing.T) []byte {
	t.Helper()
	var d map[string]any
	must(t, json.Unmarshal(shipped.WorkType(t, "dev.repo-lite"), &d))
	d["name"], d["status"] = devProbe, "active"
	delete(d, "gaps")
	d["stages"] = d["stages"].([]any)[:1]
	d["stages"].([]any)[0].(map[string]any)["input_from"] = []any{"implement"}
	to := func(gate, end any) map[string]any { return map[string]any{"stage": nil, "gate": gate, "end": end} }
	d["edges"] = []any{
		map[string]any{"from": "implement", "on": "done", "to": to(nil, "checked")},
		map[string]any{"from": "implement", "on": "blocked", "to": to("decision", nil)},
	}
	raw, err := json.Marshal(d)
	must(t, err)
	return raw
}

// devRun is one rw-main task through the writer, the dispatcher and the container worker.
type devRun struct {
	// declaration, when set, replaces devDeclaration: a declaration named devProbe naming result.dev.v2.
	declaration []byte
	repo        contract.ConfigReposElem
	base        *contract.Key
	memMiB      int
	// startJob, when set, edits the start job's payload before the worker handles it.
	startJob func(job map[string]any)
	// edit is the agent's work on the checkout before the payload runs; nil adds notes/change.txt, so a done
	// result has a change to harvest.
	edit func(t *testing.T, ws string)
	// beforeExec and afterExec run around the payload with the published job and the worker's dependencies.
	beforeExec, afterExec func(t *testing.T, job contract.Job, deps worker.Dependencies)
	// noScanner leaves the payload without a secret scanner; minFreeMiB, when set, is config's free-space floor.
	noScanner  bool
	minFreeMiB int
	// execMayFail keeps the payload's own error in the outcome instead of failing the test.
	execMayFail bool
	// result, when set, replaces members of the agent's done result body (both turns, a repair's included).
	result map[string]any
	// state, when set, stands between the worker and the writer.
	state func(worker.State) worker.State
}

type devOutcome struct {
	detail    contract.TaskDetail
	published *contract.Job
	// workspaceRoot is config's workspace_root.
	workspaceRoot string
	// execErr is the payload's error when devRun.execMayFail.
	execErr error
	// db is the writer's database, open until the test ends.
	db *sql.DB
}

func runDev(t *testing.T, f runFixture, run devRun) devOutcome {
	t.Helper()
	ctx := withTimeout(t)
	db := migratedResearchDB(t)
	cfg := example[contract.Config](t, "config.example")
	configureRunRoots(&cfg, f)
	withDev(t, &cfg, run.repo, run.memMiB)
	if run.minFreeMiB != 0 {
		cfg.Harvest.MinFreeMiB = run.minFreeMiB
	}
	rev := contract.GitSHA(strings.Repeat("a", 40))
	local := broker.NewNone()
	writer := engine.NewWithBroker(db, cfg, suiteRoles(), fixtureClock, nil, local)
	declaration := run.declaration
	if declaration == nil {
		declaration = devDeclaration(t)
	}
	reply := submitDeclared(t, writer, declaration, run.repo.ID, run.base)

	out := devOutcome{workspaceRoot: string(cfg.Server.WorkspaceRoot), db: db}
	units := &quietUnit{}
	deps := worker.Dependencies{
		State: writer, Systemd: units, Launcher: local.(broker.Launcher), Process: forbiddenHostProcess{},
		Now: fixtureClock, Build: contract.FaroBuild{Version: "v0.0.0-test", Commit: rev}, Executable: "/fixture/faro", Checkout: pinnedCheckout, Repos: shipped.Remotes(cfg),
		Instructions:   func(context.Context, contract.Job) (string, error) { return "Fixture role", nil },
		SensitivePaths: sensitive,
	}
	if !run.noScanner {
		deps.SecretScanner = gitleaks.New(string(cfg.Harvest.Gitleaks))
	}
	if run.state != nil {
		deps.State = run.state(writer)
	}
	w := containerWorker(f.settings, deps)
	units.start = func(ctx context.Context, spec worker.UnitSpec) {
		dir := spec.Launch.Argv[len(spec.Launch.Argv)-1]
		var job contract.Job
		must(t, json.Unmarshal(read(t, filepath.Join(dir, "job.json")), &job))
		out.published = &job
		f.fake.put(t, "turn-false", string(devTurn(t, job, run.result)))
		f.fake.put(t, "turn-true", string(devTurn(t, job, run.result)))
		f.fake.put(t, "running", runName(job.StageRunID))
		edit := run.edit
		if edit == nil {
			edit = addNote
		}
		edit(t, string(job.Paths.Workspace))
		if run.beforeExec != nil {
			run.beforeExec(t, job, deps)
		}
		out.execErr = w.Exec(ctx, string(job.Paths.RunDir))
		if !run.execMayFail {
			must(t, out.execErr)
		}
		if run.afterExec != nil {
			run.afterExec(t, job, deps)
		}
	}
	stamp, err := store.CanonicalTS(fixtureClock().Format(time.RFC3339Nano))
	must(t, err)
	must(t, dispatch.Once(ctx, db, stamp, 20, writer.ClaimCommandAttempt, func(cmd contract.CommandRecord, attempt int64) error {
		if cmd.Kind != contract.CommandKindStartJob {
			return nil
		}
		if run.startJob != nil {
			run.startJob(cmd.Payload["job"].(map[string]any))
		}
		if err := writer.ReconcileCapacity(ctx); err != nil {
			return err
		}
		return w.Handle(ctx, cmd, attempt)
	}))
	detail, found, err := engine.TaskDetail(ctx, db, cfg, contract.Timestamp(stamp), reply.TaskID)
	must(t, err)
	if !found {
		t.Fatal("the rw-main task is missing")
	}
	out.detail = detail
	return out
}

// withDev gives cfg the build toolchain row, the stage's capacity, repo alone, the host's gitleaks
// and Faro's commit identity.
func withDev(t *testing.T, cfg *contract.Config, repo contract.ConfigReposElem, memMiB int) {
	// The limits and floor as config load leaves them: core copies them, it never defaults them again.
	cfg.Harvest = &contract.ConfigHarvest{Gitleaks: contract.AbsPath(gitleaksPath(t)),
		MaxChangedFiles: 400, MaxChangedBytes: 8388608, MaxFileBytes: 2097152, MinFreeMiB: 2048}
	cfg.Git = &contract.ConfigGit{CredentialHelper: "/bin/false", Author: &faroAuthor}
	cfg.Images["build"] = contract.ImageRow{Ref: toolchainImage}
	cfg.Capacity["agent-build"] = contract.CapacityRow{CPUTokens: 1, MemMiB: memMiB}
	cfg.Repos = []contract.ConfigReposElem{repo}
}

// submitDev applies the dev probe declaration, submits its task on repo (from base when not nil) and schedules it.
func submitDev(t *testing.T, writer *engine.Engine, repo contract.Key, base *contract.Key) contract.IntakeResponse {
	t.Helper()
	return submitDeclared(t, writer, devDeclaration(t), repo, base)
}

// submitDeclared is submitDev for raw, a declaration named devProbe.
func submitDeclared(t *testing.T, writer *engine.Engine, raw []byte, repo contract.Key, base *contract.Key) contract.IntakeResponse {
	t.Helper()
	ctx := t.Context()
	rev := contract.GitSHA(strings.Repeat("a", 40))
	decls, err := worktype.Load(map[string][]byte{devProbe + ".json": raw, devSchemaFile: shipped.AllSchemas(t)[devSchemaFile]})
	must(t, err)
	must(t, writer.ApplyConfig(ctx, rev, []engine.WorkTypeBody{{Ref: decls[0].Ref, JSON: raw, Schemas: decls[0].Schemas}}))
	spec := example[contract.TaskSpec](t, "task-spec.research")
	spec.WorkType, spec.Role, spec.Options = devProbe, nil, nil
	spec.Repos = []contract.TaskRepo{{RepoID: repo, Kind: contract.RepoKindPrimary, BaseBranch: base}}
	reply, err := writer.CreateTask(ctx, contract.Actor{Kind: "human", ID: "reviewer"}, spec, contract.SHA256(strings.Repeat("b", 64)))
	must(t, err)
	must(t, writer.Schedule(ctx))
	return reply
}

// devTurn is the recorded structured-ok terminal event carrying a done dev result for job's session, the members
// of result replacing its own.
func devTurn(t *testing.T, job contract.Job, result map[string]any) []byte {
	t.Helper()
	raw := read(t, "../../testdata/claude/structured-ok.stdout.jsonl")
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	var terminal map[string]json.RawMessage
	must(t, json.Unmarshal([]byte(lines[len(lines)-1]), &terminal))
	fields := map[string]any{"status": "done", "title": "Fixture change",
		"summary": "Changed the fixture.", "changes_md": "One change.", "checks": []any{}, "question": nil, "found": []any{}}
	maps.Copy(fields, result)
	body, err := json.Marshal(fields)
	must(t, err)
	terminal["structured_output"] = body
	line, err := json.Marshal(terminal)
	must(t, err)
	return append([]byte(strings.ReplaceAll(string(line), "00000000-0000-4000-8000-0000000000a1",
		job.Spec.Agent.Session.SessionID)), '\n')
}

// withGit makes the host's git reachable on the fake Podman's PATH, as Prepare runs git.
func withGit(t *testing.T, f runFixture, gitPath string) {
	t.Helper()
	must(t, os.Symlink(gitPath, filepath.Join(f.fake.root, "git")))
}

func lookGit(t *testing.T) string {
	t.Helper()
	path, err := exec.LookPath("git")
	must(t, err)
	return path
}

// created is the argv of the run's one container create, or nil.
func created(t *testing.T, f runFixture) []string {
	t.Helper()
	var out []string
	for _, call := range f.fake.calls(t) {
		if args := normalizeArgs(call); args[0] == "create" || args[0] == "run" {
			if out != nil {
				t.Fatalf("two containers created: %q and %q", out, args)
			}
			out = args
		}
	}
	return out
}

// bindMounts is every bind mount of args by source, true when it is read-only.
func bindMounts(args []string) map[string]bool {
	mounts := map[string]bool{}
	for _, key := range []string{"--volume", "-v"} {
		for _, value := range values(args, key) {
			src, rest, _ := strings.Cut(value, ":")
			_, opts, _ := strings.Cut(rest, ":")
			mounts[src] = slices.Contains(strings.Split(opts, ","), "ro")
		}
	}
	for _, value := range values(args, "--mount") {
		src, ro := bindOptions(value)
		mounts[src] = ro
	}
	return mounts
}

// ended is each run's state and failure class, for a failure message.
func ended(runs []contract.StageRunRecord) []string {
	var out []string
	for _, r := range runs {
		out = append(out, string(r.State)+"("+optional(r.FailureClass)+")")
	}
	return out
}

func succeededOnce(t *testing.T, detail contract.TaskDetail) {
	t.Helper()
	if len(detail.StageRuns) != 1 || detail.StageRuns[0].State != contract.StageRunStateSucceeded {
		t.Fatalf("runs %q, want one succeeded run", ended(detail.StageRuns))
	}
}

func failedBeforeAnyContainer(t *testing.T, f runFixture, out devOutcome, class contract.FailureClass) {
	t.Helper()
	runs := out.detail.StageRuns
	if len(runs) != 1 || runs[0].State != contract.StageRunStateFailed || runs[0].FailureClass == nil || *runs[0].FailureClass != class {
		t.Fatalf("runs %q, want one run failed(%s)", ended(runs), class)
	}
	if len(out.detail.Gates) != 1 || out.detail.Gates[0].Kind != contract.GateKindFailure {
		t.Fatalf("gates %+v, want one failure gate", out.detail.Gates)
	}
	if sawPodmanVerb(f.fake.calls(t), "create", "run", "start", "exec") {
		t.Errorf("a run failed(%s) reached a container command", class)
	}
}

func TestRwTurnMountsTheWholeCheckoutWritable(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		gitPath := lookGit(t)
		repo := devRepo(t, map[string]string{
			"faro-contract.toml":       devContract(devTable("build", `["testdata", "docs/"]`, "1024")),
			".github/workflows/ci.yml": "on: push\n",
			"docs/guide.md":            "guide\n",
			"testdata/root.txt":        "root\n",
			"pkg/x/testdata/case.txt":  "case\n",
			"src/main.go":              "package main\n",
		}, nil)
		f := preparedRun(t)
		withGit(t, f, gitPath)
		out := runDev(t, f, devRun{repo: repo, memMiB: 4096})
		succeededOnce(t, out.detail)
		job := out.published
		if job == nil || job.Dev == nil {
			t.Fatal("no published rw-main job with its dev block")
		}
		equal(t, "image", job.Spec.Agent.Image, toolchainImage)
		if job.Dev.Toolchain == nil || *job.Dev.Toolchain != "build" {
			t.Fatalf("toolchain %v, want the contract's build", job.Dev.Toolchain)
		}
		if want := []contract.RelPath{"testdata", "docs/"}; !slices.Equal(job.Dev.Protected, want) {
			t.Fatalf("protected %q, want the contract's %q alone", job.Dev.Protected, want)
		}
		if len(job.Dev.ReadOnly) != 0 {
			t.Fatalf("read-only paths %q, want none", job.Dev.ReadOnly)
		}

		args := created(t, f)
		if args == nil {
			t.Fatal("no container was created")
		}
		ws := string(job.Paths.Workspace)
		cliDir := filepath.Join(string(job.Paths.RunDir), "cli")
		mounts := bindMounts(args)
		for src, ro := range mounts {
			rel, err := filepath.Rel(ws, src)
			switch {
			case !ro && src != ws && src != cliDir:
				t.Errorf("writable mount %q beyond the checkout and its CLI directory", src)
			case src != ws && err == nil && filepath.IsLocal(rel):
				t.Errorf("mount %q beneath the checkout", rel)
			}
		}
		if ro, ok := mounts[ws]; !ok || ro {
			t.Errorf("checkout mount %v (read-only %v), want it writable", ok, ro)
		}
		if !hasOption(args, "--tmpfs", "/scratch:size=1024m,mode=1777", "/scratch:mode=1777,size=1024m") {
			t.Errorf("tmpfs %q, want /scratch of 1024m with mode 1777", values(args, "--tmpfs"))
		}
		if !hasOption(args, "--pull", "never") || !slices.Contains(args, toolchainImage) {
			t.Errorf("container %q, want --pull=never and the toolchain image", args)
		}
		checkDefaultNetwork(t, args)

		argv, err := json.Marshal(checkArgv)
		must(t, err)
		promptNames(t, *job, append(slices.Clone(job.Dev.Protected), contract.RelPath(argv))...)
	})
}

func TestRwRunReadsDevFromTheMainBranch(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		gitPath := lookGit(t)
		repo := devRepo(t, map[string]string{
			"faro-contract.toml": devContract(devTable("build", `["docs/"]`, "1024")),
			"docs/guide.md":      "guide\n",
			"src/main.go":        "package main\n",
		}, map[string]string{
			"faro-contract.toml": devContract(devTable("ghost", `["src"]`, "60000")),
			"feature.txt":        "only on the base branch\n",
		})
		f := preparedRun(t)
		withGit(t, f, gitPath)
		base := contract.Key("feature")
		// The workspace goes once the run's end commits, so the checkout is read right after the payload.
		out := runDev(t, f, devRun{repo: repo, base: &base, memMiB: 4096,
			afterExec: func(t *testing.T, job contract.Job, _ worker.Dependencies) {
				if got := string(read(t, filepath.Join(string(job.Paths.Workspace), "feature.txt"))); got != "only on the base branch\n" {
					t.Errorf("checkout feature.txt = %q, want the base branch's", got)
				}
			}})
		succeededOnce(t, out.detail)
		job := out.published
		if job == nil || job.Dev == nil || job.Dev.Toolchain == nil || *job.Dev.Toolchain != "build" {
			t.Fatalf("published job %+v, want the main branch's toolchain build", job)
		}
		if slices.Contains(job.Dev.Protected, "src") || !slices.Contains(job.Dev.Protected, "docs/") {
			t.Errorf("protected %q, want the main branch's docs/ and not the base branch's src", job.Dev.Protected)
		}
		if s := job.Dev.ScratchMiB; s == nil || *s != 1024 {
			t.Errorf("scratch %v, want the main branch's 1024", s)
		}
		if args := created(t, f); !slices.Contains(args, toolchainImage) {
			t.Errorf("container %q, want the main branch's toolchain image", args)
		}
	})
}

func TestRwRunWithoutDevOrToolchainStartsNoContainer(t *testing.T) {
	for _, tc := range []struct {
		name     string
		contract string
		class    contract.FailureClass
		// mentions are what the worker's Prepare warning names besides the repo.
		mentions []string
	}{
		{"no dev", devContract(""), contract.FailureClassProtocolError, []string{"[dev]"}},
		{"unknown toolchain", devContract(devTable("ghost", "[]", "1024")), contract.FailureClassToolchainMissing, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withAdapter(t, func(t *testing.T) {
				gitPath := lookGit(t)
				repo := devRepo(t, map[string]string{"faro-contract.toml": tc.contract, "src/main.go": "package main\n"}, nil)
				f := preparedRun(t)
				withGit(t, f, gitPath)
				warnings := captureWarnings(t)
				failedBeforeAnyContainer(t, f, runDev(t, f, devRun{repo: repo, memMiB: 4096}), tc.class)
				if tc.mentions != nil {
					warnedAbout(t, warnings, append([]string{string(repo.ID)}, tc.mentions...)...)
				}
			})
		})
	}
}

func TestRwScratchMustStayBelowTheCapacity(t *testing.T) {
	withAdapter(t, func(t *testing.T) {
		gitPath := lookGit(t)
		repo := devRepo(t, map[string]string{"faro-contract.toml": devContract(devTable("build", "[]", "1024"))}, nil)
		f := preparedRun(t)
		withGit(t, f, gitPath)
		warnings := captureWarnings(t)
		// 1024 MiB of /scratch and 512 MiB of /tmp leave nothing of a 1536 MiB capacity for the run itself.
		failedBeforeAnyContainer(t, f, runDev(t, f, devRun{repo: repo, memMiB: 1536}), contract.FailureClassProtocolError)
		warnedAbout(t, warnings, string(repo.ID), "scratch_mib")
	})
}

func TestRwCheckoutClonesTheJobCheckoutElseTheBasePin(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		gitPath := lookGit(t)
		contractFile := devContract(devTable("build", "[]", "1024"))
		t.Run("checkout commit", func(t *testing.T) {
			t.Parallel()
			repo := devRepo(t, map[string]string{"faro-contract.toml": contractFile, "src/main.go": "package main\n"}, nil)
			clone := string(repo.Path)
			// An earlier run's output lives only in Faro's clone, under its out ref.
			git(t, clone, "switch", "-q", "-c", "earlier-run")
			commitFiles(t, clone, map[string]string{"out.txt": "the earlier run's work\n"}, "earlier output")
			commit := git(t, clone, "rev-parse", "HEAD")
			git(t, clone, "update-ref", "refs/faro/out/0193a1b2c3d47e5f8a9b0000000000e3", commit)
			git(t, clone, "switch", "-q", "main")
			git(t, clone, "branch", "-q", "-D", "earlier-run")
			f := preparedRun(t)
			withGit(t, f, gitPath)
			// The workspace goes once the run's end commits, so it is read right after the payload.
			out := runDev(t, f, devRun{repo: repo, memMiB: 4096, startJob: func(job map[string]any) {
				repos := job["repos"].([]any)
				repos[0].(map[string]any)["checkout"] = map[string]any{"commit": commit, "from_run": "0193a1b2-c3d4-7e5f-8a9b-0000000000e3"}
			}, afterExec: func(t *testing.T, job contract.Job, _ worker.Dependencies) {
				checkIndependentCheckout(t, string(job.Paths.Workspace), commit)
			}})
			succeededOnce(t, out.detail)
			promptNames(t, *out.published, contract.RelPath(commit), "0193a1b2-c3d4-7e5f-8a9b-0000000000e3")
		})
		t.Run("base pin", func(t *testing.T) {
			t.Parallel()
			repo := devRepo(t, map[string]string{"faro-contract.toml": contractFile}, map[string]string{"feature.txt": "base\n"})
			pin := git(t, repo.Remote, "rev-parse", "refs/heads/feature")
			f := preparedRun(t)
			withGit(t, f, gitPath)
			base := contract.Key("feature")
			out := runDev(t, f, devRun{repo: repo, base: &base, memMiB: 4096,
				afterExec: func(t *testing.T, job contract.Job, _ worker.Dependencies) {
					checkIndependentCheckout(t, string(job.Paths.Workspace), pin)
				}})
			succeededOnce(t, out.detail)
			promptNames(t, *out.published, contract.RelPath(pin), "feature")
		})
	})
}

// promptNames requires the run's prompt to hold each of names.
func promptNames(t *testing.T, job contract.Job, names ...contract.RelPath) {
	t.Helper()
	prompt := string(read(t, filepath.Join(string(job.Paths.RunDir), "prompt.md")))
	for _, name := range names {
		if !strings.Contains(prompt, string(name)) {
			t.Errorf("prompt does not name %s", name)
		}
	}
}

// warnings is the default logger's text output while a test runs.
type warnings struct {
	mu  sync.Mutex
	out bytes.Buffer
}

func (w *warnings) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.out.Write(p)
}

func captureWarnings(t *testing.T) *warnings {
	t.Helper()
	w := &warnings{}
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(w, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return w
}

// warnedAbout requires one worker_prepare_failed record naming every word.
func warnedAbout(t *testing.T, w *warnings, words ...string) {
	t.Helper()
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, line := range strings.Split(w.out.String(), "\n") {
		named := strings.Contains(line, "worker_prepare_failed")
		for _, word := range words {
			named = named && strings.Contains(line, word)
		}
		if named {
			return
		}
	}
	t.Errorf("no worker_prepare_failed warning names %q in:\n%s", words, w.out.String())
}

// checkIndependentCheckout requires workspace to be a clone detached at commit, borrowing no object store.
func checkIndependentCheckout(t *testing.T, workspace, commit string) {
	t.Helper()
	equal(t, "checkout HEAD", git(t, workspace, "rev-parse", "HEAD"), commit)
	if _, err := os.Stat(filepath.Join(workspace, ".git", "objects", "info", "alternates")); !os.IsNotExist(err) {
		t.Errorf("checkout borrows objects through alternates: %v", err)
	}
}

func equal[T comparable](t *testing.T, what string, got, want T) {
	t.Helper()
	if got != want {
		t.Fatalf("%s = %v, want %v", what, got, want)
	}
}
