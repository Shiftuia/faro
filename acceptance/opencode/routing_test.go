package opencode_test

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/livewait"
	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/acceptance/internal/skillstest"
	"github.com/Shiftuia/faro/adapters/opencodecli"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/daemon"
	"github.com/Shiftuia/faro/engine"
	"github.com/Shiftuia/faro/resultschema"
	"github.com/Shiftuia/faro/store"
	"github.com/Shiftuia/faro/worker"
	"github.com/Shiftuia/faro/worktype"
)

var (
	labRevision = contract.GitSHA(strings.Repeat("a", 40))
	labActor    = contract.Actor{Kind: contract.ActorKindHuman, ID: "owner"}
	baseClock   = time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
)

type cleanScanner struct{}

func (cleanScanner) Scan(context.Context, string, contract.GitSHA, contract.GitSHA, string) ([]contract.SecretFinding, error) {
	return nil, nil
}

// runGit executes git isolated from host config and hooks.
func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{
		"-c", "core.hooksPath=/dev/null",
		"-c", "user.name=Fixture",
		"-c", "user.email=fixture@example.invalid",
	}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

func makeRepo(t *testing.T, root, id, repoContract string) contract.ConfigReposElem {
	t.Helper()
	remote := filepath.Join(root, "remote-"+id)
	clone := filepath.Join(root, "clone-"+id)
	must(t, os.MkdirAll(remote, 0o700))
	runGit(t, remote, "init", "-q", "-b", "main", "--object-format=sha1")
	write(t, filepath.Join(remote, "README.md"), []byte("repo "+id+"\n"))
	if repoContract != "" {
		write(t, filepath.Join(remote, "faro-contract.toml"), []byte(repoContract))
	}
	runGit(t, remote, "add", "-A")
	runGit(t, remote, "commit", "-qm", "init "+id)
	runGit(t, root, "clone", "-q", remote, clone)
	return contract.ConfigReposElem{
		ID: contract.Key(id), Path: contract.AbsPath(clone), Remote: remote, MainBranch: "main",
	}
}

func commitContract(t *testing.T, repo contract.ConfigReposElem, body string) {
	t.Helper()
	path := filepath.Join(repo.Remote, "faro-contract.toml")
	if body == "" {
		_ = os.Remove(path)
	} else {
		write(t, path, []byte(body))
	}
	runGit(t, repo.Remote, "add", "-A")
	runGit(t, repo.Remote, "commit", "-qm", "update contract")
}

func contractTOML(id, dataUse string, withDev bool) string {
	var b strings.Builder
	b.WriteString("contract = \"faro.repo-contract.v1\"\nrepo_id = \"" + id + "\"\nenv = []\n")
	if dataUse != "" {
		b.WriteString("model_data_use = \"" + dataUse + "\"\n")
	}
	if withDev {
		b.WriteString("\n[dev]\ntoolchain = \"build\"\nprotected_paths = [\"contracts\"]\nscratch_mib = 1024\n\n")
		b.WriteString("[dev.check]\nargv = [\"true\"]\ntimeout_s = 60\n")
	}
	return b.String()
}

type fakeUnits struct {
	mu      sync.Mutex
	execFn  func(context.Context, string) error
	started []contract.Job
	active  map[string]bool
}

func (u *fakeUnits) StartTransientUnit(ctx context.Context, spec worker.UnitSpec) error {
	runDir := spec.Launch.Argv[len(spec.Launch.Argv)-1]
	var job contract.Job
	raw, err := os.ReadFile(filepath.Join(runDir, "job.json"))
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, &job); err != nil {
		return err
	}
	u.mu.Lock()
	u.started = append(u.started, job)
	if u.active == nil {
		u.active = map[string]bool{}
	}
	u.active[spec.Name] = true
	fn := u.execFn
	u.mu.Unlock()
	if fn != nil {
		defer func() {
			u.mu.Lock()
			delete(u.active, spec.Name)
			u.mu.Unlock()
		}()
		return fn(ctx, runDir)
	}
	return nil
}

func (*fakeUnits) ListJobs(context.Context) ([]worker.UnitJob, error) { return nil, nil }
func (u *fakeUnits) GetUnit(_ context.Context, name string) (worker.Unit, error) {
	u.mu.Lock()
	running := u.active[name]
	u.mu.Unlock()
	if running {
		return worker.Unit{State: worker.UnitActive}, nil
	}
	return worker.Unit{State: worker.UnitInactive}, nil
}
func (*fakeUnits) CancelJob(context.Context, int) error   { return errors.New("unexpected cancel") }
func (*fakeUnits) StopUnit(context.Context, string) error { return nil }

// hostAgentRuntime adapts worker.HostProcess to worker.AgentRuntime so rw-main jobs run through
// Exec's container-close and harvest path on Unix without requiring podman.
type hostAgentRuntime struct {
	process worker.HostProcess
}

func (r hostAgentRuntime) Run(ctx context.Context, in worker.Invocation) (worker.InvocationResult, error) {
	return r.process.Run(ctx, in)
}

func (hostAgentRuntime) Close(context.Context, contract.Job) error { return nil }
func (hostAgentRuntime) Sweep(context.Context, func(context.Context, contract.UUID) (bool, error)) error {
	return nil
}

func (u *fakeUnits) jobs() []contract.Job {
	u.mu.Lock()
	defer u.mu.Unlock()
	return slices.Clone(u.started)
}

// continuationRunner stands in for the paid fallback CLI: it checks the workspace carries the
// partial edit from the limited opencode run, adds its own file, and emits a valid dev.v2 result.
type continuationRunner struct {
	mu         sync.Mutex
	sawPartial bool
}

var _ worker.Runner = (*continuationRunner)(nil)

func (*continuationRunner) NamesOwnSessions() bool                  { return false }
func (*continuationRunner) Secrets(string) ([]worker.Secret, error) { return nil, nil }
func (*continuationRunner) Transcript(contract.Job, contract.TranscriptRef, string) *contract.TranscriptRef {
	return nil
}
func (r *continuationRunner) Turn(in worker.Invocation) (worker.Turn, error) {
	return &continuationTurn{r: r, ws: string(in.Job.Paths.Workspace), output: in.Job.Spec.Agent.Result.ID}, nil
}

type continuationTurn struct {
	r      *continuationRunner
	ws     string
	output contract.OutputContract
}

func (*continuationTurn) Command() []string   { return []string{"true"} }
func (*continuationTurn) Env() []string       { return nil }
func (*continuationTurn) Inherit() []string   { return worker.RuntimeEnv }
func (*continuationTurn) Mounts() []string    { return nil }
func (t *continuationTurn) Workspace() string { return t.ws }
func (t *continuationTurn) Run(context.Context, *exec.Cmd) (worker.InvocationResult, error) {
	if _, err := os.Stat(filepath.Join(t.ws, "notes", "partial.txt")); err == nil {
		t.r.mu.Lock()
		t.r.sawPartial = true
		t.r.mu.Unlock()
	}
	if err := os.MkdirAll(filepath.Join(t.ws, "notes"), 0o700); err != nil {
		return worker.InvocationResult{}, err
	}
	if err := os.WriteFile(filepath.Join(t.ws, "notes", "finish.txt"), []byte("finished on paid fallback\n"), 0o600); err != nil {
		return worker.InvocationResult{}, err
	}
	return worker.InvocationResult{
		TerminalEvent: true,
		Result: &contract.EventPayloadStageRunEndedResult{
			Schema: t.output, RoutingKey: contract.StageOutcomeDone,
			Body: contract.EventPayloadStageRunEndedResultBody{
				"status": "done", "title": "Finish partial work", "summary": "Continued from partial.",
				"changes_md": "Added finish.txt.", "checks": []any{}, "question": nil, "found": []any{},
			},
		},
	}, nil
}

type daemonLab struct {
	root   string
	db     *sql.DB
	cfg    contract.Config
	writer *engine.Engine
	units  *fakeUnits
	now    time.Time
	mu     sync.Mutex
	done   chan error
}

func (l *daemonLab) clock() time.Time {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.now
}

func loadWorkTypeBody(t *testing.T, name string) engine.WorkTypeBody {
	t.Helper()
	raw := shipped.WorkType(t, name)
	canon, err := worktype.CanonicalJSON(raw)
	must(t, err)
	sum := sha256.Sum256(canon)
	var decl contract.WorkType
	must(t, json.Unmarshal(raw, &decl))
	var schemas []*resultschema.Schema
	for file, body := range shipped.SchemasOf(t, name) {
		s, err := resultschema.Parse(strings.TrimPrefix(file, "schemas/"), body)
		must(t, err)
		schemas = append(schemas, s)
	}
	return engine.WorkTypeBody{
		Ref:     contract.WorkTypeRef{Name: decl.Name, Version: decl.Version, SHA256: contract.SHA256(hex.EncodeToString(sum[:]))},
		JSON:    raw,
		Schemas: schemas,
	}
}

func labConfig(
	t *testing.T,
	root string,
	repos []contract.ConfigReposElem,
	accounts []contract.Account,
	table []contract.ConfigRoutingTableElem,
) contract.Config {
	t.Helper()
	cfg := shipped.Instance[contract.Config](t, "config.example")
	cfg.Broker = contract.ConfigBrokerNone
	cfg.Hostres = nil
	cfg.Server.DataDir = contract.AbsPath(filepath.Join(root, "data"))
	cfg.Server.StateDir = contract.AbsPath(filepath.Join(root, "state"))
	cfg.Server.RunRoot = contract.AbsPath(filepath.Join(root, "runs"))
	cfg.Server.WorkspaceRoot = contract.AbsPath(filepath.Join(root, "ws"))
	cfg.Server.TempRoot = contract.AbsPath(filepath.Join(root, "tmp"))
	cfg.Server.CacheRoot = contract.AbsPath(filepath.Join(root, "cache"))
	cfg.Server.TranscriptsDir = contract.AbsPath(filepath.Join(root, "transcripts"))
	cfg.Server.UnixSocket = contract.AbsPath(filepath.Join(root, "faro.sock"))
	cfg.Server.LockFile = contract.AbsPath(filepath.Join(root, "faro.lock"))
	for _, dir := range []contract.AbsPath{
		cfg.Server.DataDir, cfg.Server.StateDir, cfg.Server.RunRoot, cfg.Server.WorkspaceRoot,
		cfg.Server.TempRoot, cfg.Server.CacheRoot, cfg.Server.TranscriptsDir,
	} {
		must(t, os.MkdirAll(string(dir), 0o700))
	}
	cfg.Repos = repos
	cfg.Limits.AgentSlots = 16
	cfg.Routing.Accounts = accounts
	cfg.Routing.Table = table
	cfg.Capacity["agent-build"] = contract.CapacityRow{CPUTokens: 1, MemMiB: 4096}
	cfg.Capacity["check"] = contract.CapacityRow{CPUTokens: 1, MemMiB: 4096}
	cfg.Images["build"] = contract.ImageRow{Ref: "localhost/faro-build@sha256:" + strings.Repeat("d", 64)}
	cfg.Roles.RwAllowed = []contract.Key{"dev"}
	cfg.Harvest = &contract.ConfigHarvest{
		Gitleaks: "/usr/local/bin/gitleaks", MaxChangedFiles: 400, MaxChangedBytes: 8388608, MaxFileBytes: 2097152, MinFreeMiB: 1,
	}
	cfg.Git = &contract.ConfigGit{
		CredentialHelper: "/usr/bin/false",
		Author:           &contract.GitIdentity{Name: "Faro Harvest", Email: "faro@example.invalid"},
	}
	return cfg
}

func startDaemonLab(
	t *testing.T,
	root string,
	repos []contract.ConfigReposElem,
	accounts []contract.Account,
	table []contract.ConfigRoutingTableElem,
	runners map[contract.CLI]worker.Runner,
	runExec bool,
) *daemonLab {
	t.Helper()
	cfg := labConfig(t, root, repos, accounts, table)
	sqlDB, err := store.OpenWriter(t.Context(), filepath.Join(root, "state", "faro.db"))
	must(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	must(t, store.MigrateUp(t.Context(), sqlDB))

	roles := skillstest.New(string(labRevision), map[string]contract.RoleBridge{
		"research": skillstest.RO("research"),
		"dev":      skillstest.RW("dev.repo-lite"),
	})
	lab := &daemonLab{root: root, db: sqlDB, cfg: cfg, units: &fakeUnits{}, now: baseClock, done: make(chan error, 1)}

	boot := engine.New(sqlDB, cfg, roles, lab.clock, nil)
	must(t, boot.ApplyConfig(t.Context(), labRevision, []engine.WorkTypeBody{
		loadWorkTypeBody(t, "research"),
		loadWorkTypeBody(t, "dev.repo-lite"),
	}))

	deps := worker.Dependencies{
		Systemd: lab.units, Process: worker.HostProcess{}, AgentRuntime: hostAgentRuntime{},
		Now: lab.clock, Build: contract.FaroBuild{Version: "v0.0.0-test", Commit: labRevision},
		Executable: "faro", Runners: runners, SecretScanner: cleanScanner{}, GitTimeout: 30 * time.Second,
		Instructions: func(context.Context, contract.Job) (string, error) { return "Fixture instructions.", nil },
	}
	if runExec {
		lab.units.execFn = worker.New(deps).Exec
	}
	ctx, cancel := context.WithCancel(livewait.Context(t))
	ready := make(chan *engine.Engine, 1)
	go func() {
		lab.done <- daemon.Run(ctx, sqlDB, cfg, roles, nil, deps, func(_ context.Context, w *engine.Engine) (daemon.Loop, error) {
			ready <- w
			return func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }, nil
		})
	}()
	t.Cleanup(func() {
		cancel()
		if err := <-lab.done; err != nil && !errors.Is(err, context.Canceled) {
			t.Errorf("daemon exited: %v", err)
		}
	})
	select {
	case lab.writer = <-ready:
	case err := <-lab.done:
		t.Fatalf("daemon exited before ready: %v", err)
	case <-ctx.Done():
		t.Fatalf("timed out waiting for daemon: %v", ctx.Err())
	}
	return lab
}

func (l *daemonLab) submit(t *testing.T, key, workType string, repos []contract.TaskRepo, release bool) contract.UUID {
	t.Helper()
	spec := shipped.Instance[contract.TaskSpec](t, "task-spec.research")
	spec.IdempotencyKey = contract.IdempotencyKey(key)
	spec.WorkType = contract.Key(workType)
	spec.Tier = contract.TierS
	spec.Repos = repos
	spec.Release = &release
	raw, err := json.Marshal(spec)
	must(t, err)
	sum := sha256.Sum256(raw)
	reply, err := l.writer.CreateTask(livewait.Context(t), labActor, spec, contract.SHA256(hex.EncodeToString(sum[:])))
	must(t, err)
	return reply.TaskID
}

func (l *daemonLab) detail(t *testing.T, taskID contract.UUID) contract.TaskDetail {
	t.Helper()
	ts := contract.Timestamp(l.clock().UTC().Format(time.RFC3339Nano))
	d, found, err := engine.TaskDetail(livewait.Context(t), l.db, l.cfg, ts, taskID)
	must(t, err)
	if !found {
		t.Fatalf("task %s not found", taskID)
	}
	return d
}

func (l *daemonLab) awaitAdmitted(t *testing.T, taskID contract.UUID) (contract.Route, []contract.Candidate) {
	t.Helper()
	ctx := livewait.Context(t)
	for {
		var raw string
		err := l.db.QueryRowContext(ctx,
			`SELECT payload_json FROM events WHERE task_id = ? AND kind = 'stage_run.admitted' ORDER BY seq DESC LIMIT 1`,
			string(taskID)).Scan(&raw)
		if err == nil {
			var p contract.EventPayloadStageRunAdmitted
			must(t, json.Unmarshal([]byte(raw), &p))
			if p.Route == nil {
				t.Fatalf("admitted without route: %s", raw)
			}
			return *p.Route, p.SkippedAboveDataUse
		}
		if !errors.Is(err, sql.ErrNoRows) {
			t.Fatal(err)
		}
		select {
		case <-ctx.Done():
			t.Fatalf("timed out waiting for admission of task %s", taskID)
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func (l *daemonLab) awaitRunCount(t *testing.T, taskID contract.UUID, stage contract.Key, want int) {
	t.Helper()
	ctx := livewait.Context(t)
	for {
		var n int
		must(t, l.db.QueryRowContext(ctx,
			`SELECT count(*) FROM stage_runs WHERE task_id = ? AND stage = ?`, string(taskID), string(stage)).Scan(&n))
		if n >= want {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("timed out waiting for %d %s runs on task %s (have %d)", want, stage, taskID, n)
		case <-time.After(15 * time.Millisecond):
		}
	}
}

func checkRoutingCase(
	t *testing.T,
	lab *daemonLab,
	name string,
	repos []contract.TaskRepo,
	wantCeiling *contract.DataUse,
	wantModel string,
	wantSkipped []string,
) {
	t.Run(name, func(t *testing.T) {
		tid := lab.submit(t, "du:"+name, "research", repos, true)
		gotCeiling := lab.detail(t, tid).Task.ModelDataUse
		if (wantCeiling == nil) != (gotCeiling == nil) || (wantCeiling != nil && *wantCeiling != *gotCeiling) {
			t.Errorf("task model_data_use = %v, want %v", gotCeiling, wantCeiling)
		}
		route, skipped := lab.awaitAdmitted(t, tid)
		if string(route.Model) != wantModel {
			t.Errorf("admitted model = %s, want %s", route.Model, wantModel)
		}
		if got := candModels(skipped); !slices.Equal(got, wantSkipped) {
			t.Errorf("skipped_above_data_use = %q, want %q", got, wantSkipped)
		}
	})
}

// AC-2, AC-4: a repo's model_data_use ceiling in faro-contract.toml controls routing and is shown
// on the task read; skipped candidates above the ceiling are recorded on stage_run.admitted;
// absent or unreadable contracts fail closed to paid-only; multiple repos take the lowest ceiling;
// releasing a backlog task re-reads the contract.
func TestRepoDataUseCeilingControlsRoutingAndRecordsSkips(t *testing.T) {
	unixOnly(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	repoPaid := makeRepo(t, root, "repo-paid", contractTOML("repo-paid", "", false))
	repoNone := makeRepo(t, root, "repo-none", contractTOML("repo-none", "none", false))
	repoTrains := makeRepo(t, root, "repo-trains", contractTOML("repo-trains", "trains", false))
	repoFlip := makeRepo(t, root, "repo-flip", contractTOML("repo-flip", "", false))
	repoUnread := contract.ConfigReposElem{
		ID: "repo-unread", Path: contract.AbsPath(filepath.Join(root, "clone-unread")),
		Remote: filepath.Join(root, "missing-remote"), MainBranch: "main",
	}

	ocHome := newAccount(t, root).home
	subToken := filepath.Join(root, "sub.token")
	write(t, subToken, []byte("sub-token\n"))
	accounts := []contract.Account{
		{ID: "opencode-free", CLI: contract.CLIOpencode, TokenFile: contract.AbsPath(ocHome), MaxConcurrent: 4, Enabled: true},
		{ID: "sub-paid", CLI: contract.CLISubscription, TokenFile: contract.AbsPath(subToken), MaxConcurrent: 4, Enabled: true},
	}
	table := []contract.ConfigRoutingTableElem{{
		WorkType: "*", Stage: "*", Tier: "*",
		Candidates: []contract.Candidate{
			cand("opencode/trains-m", du(contract.DataUseTrains)),
			cand("opencode/retains-m", du(contract.DataUseRetains)),
			cand("opencode/none-m", du(contract.DataUseNone)),
			cand("paid-model", nil),
		},
	}}
	lab := startDaemonLab(t, root,
		[]contract.ConfigReposElem{repoPaid, repoNone, repoTrains, repoFlip, repoUnread},
		accounts, table, map[contract.CLI]worker.Runner{
			contract.CLIOpencode:     opencodecli.New(),
			contract.CLISubscription: &continuationRunner{},
		}, false)

	checkRoutingCase(t, lab, "no-ceiling-paid-only",
		[]contract.TaskRepo{{RepoID: "repo-paid", Kind: contract.RepoKindPrimary}},
		nil, "paid-model", []string{"opencode/trains-m", "opencode/retains-m", "opencode/none-m"})
	checkRoutingCase(t, lab, "none-ceiling",
		[]contract.TaskRepo{{RepoID: "repo-none", Kind: contract.RepoKindPrimary}},
		du(contract.DataUseNone), "opencode/none-m", []string{"opencode/trains-m", "opencode/retains-m"})
	checkRoutingCase(t, lab, "two-repos-lowest-none",
		[]contract.TaskRepo{{RepoID: "repo-trains", Kind: contract.RepoKindPrimary}, {RepoID: "repo-none", Kind: contract.RepoKindExtra}},
		du(contract.DataUseNone), "opencode/none-m", []string{"opencode/trains-m", "opencode/retains-m"})
	checkRoutingCase(t, lab, "two-repos-lowest-null",
		[]contract.TaskRepo{{RepoID: "repo-none", Kind: contract.RepoKindPrimary}, {RepoID: "repo-paid", Kind: contract.RepoKindExtra}},
		nil, "paid-model", []string{"opencode/trains-m", "opencode/retains-m", "opencode/none-m"})
	checkRoutingCase(t, lab, "unreadable-fails-closed",
		[]contract.TaskRepo{{RepoID: "repo-unread", Kind: contract.RepoKindPrimary}},
		nil, "paid-model", []string{"opencode/trains-m", "opencode/retains-m", "opencode/none-m"})

	t.Run("release-rereads-ceiling", func(t *testing.T) {
		tid := lab.submit(t, "du:backlog-flip", "research",
			[]contract.TaskRepo{{RepoID: "repo-flip", Kind: contract.RepoKindPrimary}}, false)
		if got := lab.detail(t, tid).Task.ModelDataUse; got != nil {
			t.Fatalf("backlog ceiling = %v, want nil before opt-in", *got)
		}
		commitContract(t, repoFlip, contractTOML("repo-flip", "none", false))
		_, err := lab.writer.ReleaseTask(livewait.Context(t), labActor, tid, contract.ReleaseRequest{
			Schema: "faro.task-release.v1", IdempotencyKey: "du:release-flip",
		})
		must(t, err)
		if got := lab.detail(t, tid).Task.ModelDataUse; got == nil || *got != contract.DataUseNone {
			t.Fatalf("released ceiling = %v, want none", got)
		}
		route, skipped := lab.awaitAdmitted(t, tid)
		if route.Model != "opencode/none-m" {
			t.Errorf("released admitted model = %s, want opencode/none-m", route.Model)
		}
		if got := candModels(skipped); !slices.Equal(got, []string{"opencode/trains-m", "opencode/retains-m"}) {
			t.Errorf("released skipped = %q, want trains and retains", got)
		}
	})
}

// AC-1, AC-3, AC-4: an opencode limit answer without a stated reset records a rejected limit
// window at endedAt + limit_reset_after_min in quota, keeps the partial tree, and fails over to
// the next paid candidate continuing from that partial commit.
func TestOpencodeLimitWithoutResetSetsDefaultWindowAndFailsOverWithPartial(t *testing.T) {
	origPATH := os.Getenv("PATH")
	f := newFakeOpencode(t)
	// Keep system PATH behind f.root so git still resolves while opencode resolves to fake-opencode.
	t.Setenv("PATH", f.root+string(os.PathListSeparator)+origPATH)
	f.plan(t, turn{
		stdout: fixture(t, "limit-no-reset"),
		code:   1,
		edit:   []byte("partial work from opencode\n"),
	})

	repo := makeRepo(t, f.root, "optin-repo", contractTOML("optin-repo", "none", true))
	ocHome := newAccount(t, f.root).home
	subToken := filepath.Join(f.root, "sub.token")
	write(t, subToken, []byte("sub-token\n"))
	resetMin := 180
	accounts := []contract.Account{
		{ID: "opencode-free", CLI: contract.CLIOpencode, TokenFile: contract.AbsPath(ocHome), MaxConcurrent: 1, Enabled: true, LimitResetAfterMin: &resetMin},
		{ID: "sub-paid", CLI: contract.CLISubscription, TokenFile: contract.AbsPath(subToken), MaxConcurrent: 1, Enabled: true},
	}
	table := []contract.ConfigRoutingTableElem{{
		WorkType: "*", Stage: "*", Tier: "*",
		Candidates: []contract.Candidate{
			{CLI: contract.CLIOpencode, Model: freeModel, Effort: contract.EffortHigh, DataUse: du(contract.DataUseNone)},
			{CLI: contract.CLISubscription, Model: "paid-model", Effort: contract.EffortHigh},
		},
	}}
	fallback := &continuationRunner{}
	lab := startDaemonLab(t, f.root, []contract.ConfigReposElem{repo}, accounts, table, map[contract.CLI]worker.Runner{
		contract.CLIOpencode:     opencodecli.New(),
		contract.CLISubscription: fallback,
	}, true)

	tid := lab.submit(t, "oc:limit-partial", "dev.repo-lite",
		[]contract.TaskRepo{{RepoID: "optin-repo", Kind: contract.RepoKindPrimary}}, true)
	// Wait until attempt 2 of implement succeeds and advances to check.
	lab.awaitRunCount(t, tid, "check", 1)

	detail := lab.detail(t, tid)
	var impl1, impl2 *contract.StageRunRecord
	for i := range detail.StageRuns {
		r := &detail.StageRuns[i]
		if r.Stage == "implement" && r.Attempt == 1 {
			impl1 = r
		}
		if r.Stage == "implement" && r.Attempt == 2 {
			impl2 = r
		}
	}
	if impl1 == nil || impl2 == nil {
		t.Fatalf("stage runs = %+v; want implement attempts 1 and 2", detail.StageRuns)
	}
	if impl1.Route == nil || impl1.Route.CLI != contract.CLIOpencode || impl1.FailureClass == nil || *impl1.FailureClass != contract.FailureClassLimit {
		t.Errorf("attempt 1 route %+v failure %v, want opencode limit", impl1.Route, impl1.FailureClass)
	}
	if impl1.PartialOutput == nil || impl1.Output != nil {
		t.Errorf("attempt 1 partial %+v output %+v, want partial_output kept and no output", impl1.PartialOutput, impl1.Output)
	}
	if impl2.Route == nil || impl2.Route.CLI != contract.CLISubscription || impl2.State != contract.StageRunStateSucceeded {
		t.Errorf("attempt 2 route %+v state %s, want subscription succeeded", impl2.Route, impl2.State)
	}
	fallback.mu.Lock()
	sawPartial := fallback.sawPartial
	fallback.mu.Unlock()
	if !sawPartial {
		t.Error("attempt 2 did not see attempt 1's partial edit in its checkout")
	}
	checkContinuationJob(t, lab.units.jobs(), impl2.ID)
	checkQuotaBlockedWindow(t, lab, baseClock.Add(time.Duration(resetMin)*time.Minute))
}

func checkContinuationJob(t *testing.T, jobs []contract.Job, runID contract.UUID) {
	t.Helper()
	for _, j := range jobs {
		if j.StageRunID != runID {
			continue
		}
		if len(j.Repos) == 0 || j.Repos[0].Checkout == nil || j.Repos[0].Checkout.Continuation == nil {
			t.Fatalf("attempt 2 job has no checkout continuation: %+v", j.Repos)
		}
		c := j.Repos[0].Checkout.Continuation
		if c.CLI != contract.CLIOpencode || c.Model != freeModel {
			t.Errorf("continuation cli=%s model=%s, want opencode %s", c.CLI, c.Model, freeModel)
		}
		return
	}
	t.Fatalf("no started job recorded for attempt 2 (%s)", runID)
}

func checkQuotaBlockedWindow(t *testing.T, lab *daemonLab, wantReset time.Time) {
	t.Helper()
	nowTS := contract.Timestamp(lab.clock().UTC().Format(time.RFC3339Nano))
	q, err := engine.Quota(livewait.Context(t), lab.db, lab.cfg, nowTS)
	must(t, err)
	for _, acc := range q.Accounts {
		if acc.AccountID != "opencode-free" {
			continue
		}
		for _, pool := range acc.Pools {
			if pool.BlockedUntil == nil {
				continue
			}
			got, err := time.Parse(time.RFC3339Nano, string(*pool.BlockedUntil))
			must(t, err)
			if got.Equal(wantReset) {
				return
			}
			t.Fatalf("opencode-free blocked_until = %s, want %s", got, wantReset)
		}
		t.Fatalf("opencode-free pools %+v have no blocked_until window at %s", acc.Pools, wantReset)
	}
	t.Fatal("opencode-free account missing from quota read")
}

// AC-3: when no fallback route remains, a limit without a stated reset on an account with
// limit_reset_after_min stays class limit (not protocol_error) and schedules attempt 2 at
// endedAt + limit_reset_after_min.
func TestOpencodeLimitWithoutResetRetriesAtDefaultWindowWhenNoFallbackRemains(t *testing.T) {
	origPATH := os.Getenv("PATH")
	f := newFakeOpencode(t)
	t.Setenv("PATH", f.root+string(os.PathListSeparator)+origPATH)
	f.plan(t, turn{stdout: fixture(t, "limit-no-reset"), code: 1})

	repo := makeRepo(t, f.root, "optin-repo", contractTOML("optin-repo", "none", false))
	ocHome := newAccount(t, f.root).home
	subToken := filepath.Join(f.root, "sub.token")
	write(t, subToken, []byte("sub-token\n"))
	resetMin := 180
	accounts := []contract.Account{
		{ID: "opencode-free", CLI: contract.CLIOpencode, TokenFile: contract.AbsPath(ocHome), MaxConcurrent: 1, Enabled: true, LimitResetAfterMin: &resetMin},
		{ID: "sub-paid", CLI: contract.CLISubscription, TokenFile: contract.AbsPath(subToken), MaxConcurrent: 1, Enabled: true},
	}
	table := []contract.ConfigRoutingTableElem{{
		WorkType: "*", Stage: "*", Tier: "*",
		Candidates: []contract.Candidate{
			{CLI: contract.CLIOpencode, Model: freeModel, Effort: contract.EffortHigh, DataUse: du(contract.DataUseNone)},
			{CLI: contract.CLISubscription, Model: "paid-model", Effort: contract.EffortHigh},
		},
	}}
	lab := startDaemonLab(t, f.root, []contract.ConfigReposElem{repo}, accounts, table, map[contract.CLI]worker.Runner{
		contract.CLIOpencode:     opencodecli.New(),
		contract.CLISubscription: &continuationRunner{},
	}, true)

	// Switch off the paid fallback so opencode-free is the only runnable route.
	off, subj := 1, contract.Key("sub-paid")
	_, err := lab.writer.SetSwitch(livewait.Context(t), labActor, contract.SwitchRequest{
		Schema: "faro.switch.v1", Kind: contract.SwitchKindAccountOff, Value: &off,
		Subject: &subj, Reason: "test no fallback", IdempotencyKey: "oc:sub-off",
	})
	must(t, err)

	tid := lab.submit(t, "oc:limit-default-retry", "research",
		[]contract.TaskRepo{{RepoID: "optin-repo", Kind: contract.RepoKindPrimary}}, true)
	lab.awaitRunCount(t, tid, "execute", 2)

	detail := lab.detail(t, tid)
	if len(detail.Gates) != 0 {
		t.Fatalf("unexpected open gates %+v; want retry scheduled, not failure gate", detail.Gates)
	}
	var run1, run2 *contract.StageRunRecord
	for i := range detail.StageRuns {
		r := &detail.StageRuns[i]
		if r.Stage == "execute" && r.Attempt == 1 {
			run1 = r
		}
		if r.Stage == "execute" && r.Attempt == 2 {
			run2 = r
		}
	}
	if run1 == nil || run1.FailureClass == nil || *run1.FailureClass != contract.FailureClassLimit {
		t.Fatalf("attempt 1 = %+v, want failure_class limit", run1)
	}
	wantRetry := baseClock.Add(time.Duration(resetMin) * time.Minute)
	if run2 == nil || run2.State != contract.StageRunStateWaiting || run2.RetryAfter == nil {
		t.Fatalf("attempt 2 = %+v, want waiting with retry_after %s", run2, wantRetry)
	}
	gotRetry, err := time.Parse(time.RFC3339Nano, string(*run2.RetryAfter))
	must(t, err)
	if !gotRetry.Equal(wantRetry) {
		t.Errorf("attempt 2 retry_after = %s, want %s", gotRetry, wantRetry)
	}
}
