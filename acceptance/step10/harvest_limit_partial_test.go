package step10_test

// A harvest refused for size (harvest_refused with reason limit, task 65507) keeps its tree as a partial commit on the
// run's own out ref and the stage's next attempt, including one after a failure-gate retry, continues from it, like a
// quota-limit end. Size limits do not apply to keeping that partial, while the secret scan still does (a secret keeps
// no partial and leaves the end harvest_refused). The failure gate of a size refusal names the count or bytes that
// tripped and the limit, so the owner can raise the limit or split the task. no_change and gitlink refusals keep
// today's behaviour: no partial, no out ref and a fresh retry.
//
// `harvest_limit_partial_test.go` (task 65507) drives `devDeclaration` through the writer, the dispatcher, the
// container worker and its harvest on local Git with tightened `[harvest]` limits: over `max_changed_files` across the
// ladder retry, the failure gate (reloaded with a higher limit) and the gate retry; over `max_changed_files` holding
// `leakSource`; over `max_file_bytes` and `max_changed_bytes` to their failure gates; and `no_change` and `gitlink`
// refusals keeping no partial.

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/adapters/gitleaks"
	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/mcp"
	"github.com/Shiftuia/faro/core/pricing"
	"github.com/Shiftuia/faro/dispatch"
	"github.com/Shiftuia/faro/engine"
	"github.com/Shiftuia/faro/store"
	"github.com/Shiftuia/faro/worker"
	"github.com/Shiftuia/faro/worktype"
)

// harvestLimitFlow runs devDeclaration attempts that each end done after applying their edit, under tightened
// [harvest] limits; when answerGate is true and a failure gate opens, it reloads any limit override and answers retry.
type harvestLimitFlow struct {
	repo         contract.ConfigReposElem
	limits       func(*contract.ConfigHarvest)
	attempts     []func(t *testing.T, ws string)
	onGateReload func(*contract.ConfigHarvest)
	answerGate   bool
}

type harvestLimitOutcome struct {
	limitOutcome
	gate *contract.GateRecord
}

func runHarvestLimitFlow(t *testing.T, f runFixture, flow harvestLimitFlow) harvestLimitOutcome {
	t.Helper()
	requireSandbox(t)
	ctx := withTimeout(t)
	db := migratedResearchDB(t)
	cfg := example[contract.Config](t, "config.example")
	configureRunRoots(&cfg, f)
	withDev(t, &cfg, flow.repo, 4096)
	if flow.limits != nil {
		flow.limits(cfg.Harvest)
	}
	rev := contract.GitSHA(strings.Repeat("a", 40))
	local := broker.NewNone()
	writer := engine.NewWithBroker(db, cfg, suiteRoles(), fixtureClock, nil, local)
	raw := devDeclaration(t)
	decls, err := worktype.Load(map[string][]byte{devProbe + ".json": raw, devSchemaFile: shipped.AllSchemas(t)[devSchemaFile]})
	must(t, err)
	bodies := []engine.WorkTypeBody{{Ref: decls[0].Ref, JSON: raw, Schemas: decls[0].Schemas}}
	must(t, writer.ApplyConfig(ctx, rev, bodies))
	reply := submitHarvestTask(t, writer, flow.repo.ID)

	out := harvestLimitOutcome{limitOutcome: limitOutcome{
		jobs: map[contract.UUID]contract.Job{}, found: map[contract.UUID]map[string]string{},
		heads: map[contract.UUID]string{}, prompts: map[contract.UUID]string{},
	}}
	units := &quietUnit{}
	deps := worker.Dependencies{
		State: writer, Systemd: units, Launcher: local.(broker.Launcher), Process: forbiddenHostProcess{},
		Now: fixtureClock, Build: contract.FaroBuild{Version: "v0.0.0-test", Commit: rev}, Executable: "/fixture/faro", Checkout: pinnedCheckout, Repos: shipped.Remotes(cfg),
		Instructions:   func(context.Context, contract.Job) (string, error) { return "Fixture role", nil },
		SensitivePaths: sensitive, SecretScanner: gitleaks.New(string(cfg.Harvest.Gitleaks)),
	}
	w := containerWorker(f.settings, deps)
	units.start = func(ctx context.Context, spec worker.UnitSpec) {
		var job contract.Job
		must(t, json.Unmarshal(read(t, filepath.Join(spec.Launch.Argv[len(spec.Launch.Argv)-1], "job.json")), &job))
		n := len(out.jobs)
		out.jobs[job.StageRunID] = job
		f.fake.put(t, "running", runName(job.StageRunID))
		ws := string(job.Paths.Workspace)
		out.found[job.StageRunID] = treeFiles(t, ws)
		out.heads[job.StageRunID] = git(t, ws, "rev-parse", "HEAD")
		edit := addNote
		if n < len(flow.attempts) {
			edit = flow.attempts[n]
		}
		if edit != nil {
			edit(t, ws)
		}
		putTurn(t, f, job, endDone)
		must(t, w.Exec(ctx, string(job.Paths.RunDir)))
		if prompt, err := os.ReadFile(filepath.Join(string(job.Paths.RunDir), "prompt.md")); err == nil {
			out.prompts[job.StageRunID] = string(prompt)
		}
	}
	dispatchHarvestFlow(t, ctx, db, &cfg, rev, bodies, writer, w, reply.TaskID, flow, &out)
	return out
}

func dispatchHarvestFlow(
	t *testing.T, ctx context.Context, db *sql.DB, cfg *contract.Config, rev contract.GitSHA,
	bodies []engine.WorkTypeBody, writer *engine.Engine, w *worker.Worker, taskID contract.UUID,
	flow harvestLimitFlow, out *harvestLimitOutcome,
) {
	t.Helper()
	stamp, err := store.CanonicalTS(fixtureClock().Format(time.RFC3339Nano))
	must(t, err)
	detail := func() contract.TaskDetail {
		d, found, err := engine.TaskDetail(ctx, db, *cfg, contract.Timestamp(stamp), taskID)
		must(t, err)
		if !found {
			t.Fatal("the task is missing")
		}
		return d
	}
	handled := map[contract.UUID]bool{}
	for round, answered := 0, false; round < 20; round++ {
		started := 0
		must(t, dispatch.Once(ctx, db, stamp, 20, writer.ClaimCommandAttempt, func(cmd contract.CommandRecord, attempt int64) error {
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
		must(t, writer.ReconcileCapacity(ctx))
		must(t, writer.Schedule(ctx))
		if started != 0 {
			continue
		}
		open := openFailureGate(detail())
		if open == nil {
			break
		}
		if out.gate == nil {
			cp := *open
			out.gate = &cp
		}
		if !flow.answerGate || answered {
			break
		}
		if flow.onGateReload != nil {
			flow.onGateReload(cfg.Harvest)
			_, err := writer.Reload(ctx, *cfg, pricing.Catalog{}, mcp.Registry{}, rev, bodies)
			must(t, err)
		}
		answerFailureGate(t, writer, *open, "retry")
		answered = true
		must(t, writer.Schedule(ctx))
	}
	out.detail = detail()
}

func submitHarvestTask(t *testing.T, writer *engine.Engine, repo contract.Key) contract.IntakeResponse {
	t.Helper()
	ctx := t.Context()
	spec := example[contract.TaskSpec](t, "task-spec.research")
	spec.WorkType, spec.Role, spec.Options = devProbe, nil, nil
	spec.Repos = []contract.TaskRepo{{RepoID: repo, Kind: contract.RepoKindPrimary}}
	reply, err := writer.CreateTask(ctx, contract.Actor{Kind: "human", ID: "reviewer"}, spec, contract.SHA256(strings.Repeat("b", 64)))
	must(t, err)
	must(t, writer.Schedule(ctx))
	return reply
}

// wantHarvestPartial requires run to have failed harvest_refused with no output and a partial_output on its own out
// ref whose parent is base and whose changed paths against base equal wantPaths; it returns the partial commit SHA.
func wantHarvestPartial(t *testing.T, repo contract.ConfigReposElem, run contract.StageRunRecord, base, wantPaths string) string {
	t.Helper()
	if run.State != contract.StageRunStateFailed || optional(run.FailureClass) != string(contract.FailureClassHarvestRefused) {
		t.Fatalf("run %s#%d ended %s(%s), want failed(harvest_refused)", run.Stage, run.Attempt, run.State, optional(run.FailureClass))
	}
	if run.Output != nil {
		t.Fatalf("run %s#%d recorded output %+v, want none: a refused harvest keeps only a partial", run.Stage, run.Attempt, *run.Output)
	}
	p := run.PartialOutput
	if p == nil {
		t.Fatalf("run %s#%d recorded no partial_output", run.Stage, run.Attempt)
	}
	equal(t, "partial base", string(p.Base), base)
	equal(t, "partial ref", p.Ref, outRefOf(run.ID))
	equal(t, "partial repo", p.RepoID, repo.ID)
	if p.Start != nil {
		t.Fatalf("partial start %s, want none", *p.Start)
	}
	commit := string(p.Commit)
	equal(t, "partial out ref after run ended", refIn(t, repo.Path, p.Ref), commit)
	equal(t, "partial parent", git(t, string(repo.Path), "rev-parse", commit+"^"), base)
	equal(t, "partial changed paths", changedPaths(t, repo.Path, base, commit), wantPaths)
	return commit
}

// wantContinuedFromPartial requires next's job to continue from prev's partial commit with original base, its
// checkout HEAD at commit holding each of wantFiles, and its prompt naming the continuation.
func wantContinuedFromPartial(t *testing.T, out limitOutcome, prev, next contract.StageRunRecord, base, commit string, wantFiles ...string) {
	t.Helper()
	job := out.jobs[next.ID]
	c := job.Repos[0].Checkout
	if c == nil || string(c.Commit) != commit || c.FromRun != prev.ID || c.Continuation == nil {
		t.Fatalf("run %s#%d checks out %+v, want partial %s from run %s with a continuation",
			next.Stage, next.Attempt, c, commit, prev.ID)
	}
	k, route := c.Continuation, prev.Route
	if string(k.Base) != base || k.Start != nil || route == nil || k.CLI != route.CLI || k.Model != route.Model {
		t.Fatalf("continuation %+v, want base %s, no start and route %+v", *k, base, route)
	}
	equal(t, "continuation checkout HEAD", out.heads[next.ID], commit)
	for _, name := range wantFiles {
		if _, ok := out.found[next.ID][name]; !ok {
			t.Fatalf("run %s#%d did not find %s from the partial in its workspace", next.Stage, next.Attempt, name)
		}
	}
	if job.Dev == nil || job.Dev.Base == nil || string(*job.Dev.Base) != base || job.Dev.Rebase != nil {
		t.Fatalf("run %s#%d published dev %+v, want base %s and no rebase", next.Stage, next.Attempt, job.Dev, base)
	}
	prompt := out.prompts[next.ID]
	for _, name := range []string{string(prev.ID), commit, base, string(route.Model), string(route.CLI)} {
		if !strings.Contains(prompt, name) {
			t.Errorf("continuation prompt of %s#%d does not name %s", next.Stage, next.Attempt, name)
		}
	}
}

// wantLimitGate requires an open failure gate on runID's harvest_refused whose question names each of words.
func wantLimitGate(t *testing.T, gate *contract.GateRecord, runID contract.UUID, words ...string) {
	t.Helper()
	if gate == nil || gate.Kind != contract.GateKindFailure || gate.StageRunID == nil || *gate.StageRunID != runID ||
		gate.Context.FailureClass == nil || *gate.Context.FailureClass != contract.FailureClassHarvestRefused {
		t.Fatalf("gate %+v, want a failure gate on run %s's harvest_refused", gate, runID)
	}
	for _, w := range words {
		if !strings.Contains(gate.Question, w) {
			t.Errorf("failure gate question %q does not name %q", gate.Question, w)
		}
	}
}

// writeParts creates n files notes/part-1.txt .. notes/part-n.txt under ws and returns their sorted paths.
func writeParts(t *testing.T, ws string, from, to int) {
	t.Helper()
	files := make(map[string]string, to-from+1)
	for i := from; i <= to; i++ {
		files["notes/part-"+strconv.Itoa(i)+".txt"] = "part " + strconv.Itoa(i) + "\n"
	}
	writeTree(t, ws, files)
}

func partNames(n int) []string {
	names := make([]string, n)
	for i := 1; i <= n; i++ {
		names[i-1] = "notes/part-" + strconv.Itoa(i) + ".txt"
	}
	return names
}

// AC-1, AC-2, AC-3: a tree exceeding max_changed_files is refused harvest_refused(limit), kept as a partial on its
// out ref without applying size limits, and continued by the ladder retry; when the retry still exceeds the limit its
// tree is kept as a newer partial and its failure gate names the tripped count and limit; once the owner raises the
// limit and answers retry, the gate retry continues from that partial and lands one commit from the original base.
func TestASizeRefusedHarvestKeepsItsTreeAndContinues(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		repo := devFixtureRepo(t)
		f := preparedRun(t)
		withGit(t, f, lookGit(t))
		out := runHarvestLimitFlow(t, f, harvestLimitFlow{
			repo: repo,
			limits: func(h *contract.ConfigHarvest) {
				h.MaxChangedFiles = 3
			},
			attempts: []func(t *testing.T, ws string){
				func(t *testing.T, ws string) { writeParts(t, ws, 1, 5) },
				func(t *testing.T, ws string) { writeParts(t, ws, 6, 6) },
				addNote,
			},
			onGateReload: func(h *contract.ConfigHarvest) {
				h.MaxChangedFiles = 10
			},
			answerGate: true,
		})

		runs := wantStages(t, out.detail, "implement", "implement", "implement")
		first, second, third := runs[0], runs[1], runs[2]
		base := git(t, repo.Remote, "rev-parse", "refs/heads/main")

		p1 := wantHarvestPartial(t, repo, first, base, strings.Join(partNames(5), "\n"))
		wantContinuedFromPartial(t, out.limitOutcome, first, second, base, p1, partNames(5)...)

		p2 := wantHarvestPartial(t, repo, second, base, strings.Join(partNames(6), "\n"))
		wantLimitGate(t, out.gate, second.ID, "6", "3")
		wantContinuedFromPartial(t, out.limitOutcome, second, third, base, p2, partNames(6)...)

		if third.State != contract.StageRunStateSucceeded || third.Output == nil {
			t.Fatalf("third attempt ended %s(%s) with output %v, want succeeded with output",
				third.State, optional(third.FailureClass), third.Output)
		}
		if third.PartialOutput != nil {
			t.Fatalf("succeeded attempt recorded partial %+v", *third.PartialOutput)
		}
		final := string(third.Output.Commit)
		equal(t, "final output base", string(third.Output.Base), base)
		equal(t, "final commit parent", git(t, string(repo.Path), "rev-parse", final+"^"), base)
		wantAll := append([]string{"notes/change.txt"}, partNames(6)...)
		equal(t, "final changed paths", changedPaths(t, repo.Path, base, final), strings.Join(wantAll, "\n"))
		wantEndedDone(t, out.detail)
	})
}

// AC-1, AC-3: a tree over max_changed_files holding a secret is scanned when keeping its partial, so the secret
// refuses keeping it: the run stays failed(harvest_refused) with no partial and no out ref, and the retry starts fresh.
func TestASizeRefusedHarvestHoldingASecretIsNotKept(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		repo := devFixtureRepo(t)
		f := preparedRun(t)
		withGit(t, f, lookGit(t))
		source, _ := leakSource()
		out := runHarvestLimitFlow(t, f, harvestLimitFlow{
			repo: repo,
			limits: func(h *contract.ConfigHarvest) {
				h.MaxChangedFiles = 3
			},
			attempts: []func(t *testing.T, ws string){
				func(t *testing.T, ws string) {
					writeParts(t, ws, 1, 4)
					writeTree(t, ws, map[string]string{leakFile: source})
				},
				addNote,
			},
		})
		runs := wantStages(t, out.detail, "implement", "implement")
		wantFailedWithoutPartial(t, repo, runs[0], contract.FailureClassHarvestRefused)
		wantFreshJob(t, out.limitOutcome, runs[1].ID, leakFile, "notes/part-1.txt")
		wantEndedDone(t, out.detail)
	})
}

// AC-1, AC-2: byte-limit refusals (max_file_bytes and max_changed_bytes) keep their tree as a partial, continue on the
// retry, and name the bytes that tripped and the limit on their failure gate.
func TestAByteLimitHarvestRefusalKeepsItsTreeAndNamesBytesOnItsGate(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		limits    func(*contract.ConfigHarvest)
		attempt1  func(t *testing.T, ws string)
		attempt2  func(t *testing.T, ws string)
		wantFiles []string
		p1Paths   string
		p2Paths   string
		gateWords []string
	}{
		{
			name: "max_file_bytes",
			limits: func(h *contract.ConfigHarvest) {
				h.MaxFileBytes = 1024
			},
			attempt1: func(t *testing.T, ws string) {
				writeTree(t, ws, map[string]string{"notes/big.bin": strings.Repeat("a", 2048)})
			},
			attempt2: func(t *testing.T, ws string) {
				writeTree(t, ws, map[string]string{"notes/small.txt": "tiny\n"})
			},
			wantFiles: []string{"notes/big.bin"},
			p1Paths:   "notes/big.bin",
			p2Paths:   "notes/big.bin\nnotes/small.txt",
			gateWords: []string{"2048", "1024"},
		},
		{
			name: "max_changed_bytes",
			limits: func(h *contract.ConfigHarvest) {
				h.MaxChangedBytes = 1000
				h.MaxFileBytes = 1024
			},
			attempt1: func(t *testing.T, ws string) {
				writeTree(t, ws, map[string]string{
					"notes/a.txt": strings.Repeat("a", 700),
					"notes/b.txt": strings.Repeat("b", 700),
				})
			},
			attempt2:  nil,
			wantFiles: []string{"notes/a.txt", "notes/b.txt"},
			p1Paths:   "notes/a.txt\nnotes/b.txt",
			p2Paths:   "notes/a.txt\nnotes/b.txt",
			gateWords: []string{"1400", "1000"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			withAdapter(t, func(t *testing.T) {
				repo := devFixtureRepo(t)
				f := preparedRun(t)
				withGit(t, f, lookGit(t))
				out := runHarvestLimitFlow(t, f, harvestLimitFlow{
					repo:     repo,
					limits:   tc.limits,
					attempts: []func(t *testing.T, ws string){tc.attempt1, tc.attempt2},
				})
				runs := wantStages(t, out.detail, "implement", "implement")
				base := git(t, repo.Remote, "rev-parse", "refs/heads/main")
				p1 := wantHarvestPartial(t, repo, runs[0], base, tc.p1Paths)
				wantContinuedFromPartial(t, out.limitOutcome, runs[0], runs[1], base, p1, tc.wantFiles...)
				_ = wantHarvestPartial(t, repo, runs[1], base, tc.p2Paths)
				wantLimitGate(t, out.gate, runs[1].ID, tc.gateWords...)
			})
		})
	}
}

// AC-2: no_change and gitlink refusals keep today's behaviour: no partial, no out ref and a fresh retry.
func TestNoChangeAndGitlinkRefusalsKeepNoPartial(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		edit    func(t *testing.T, ws string)
		notKept []string
	}{
		{name: "no_change"},
		{
			name: "gitlink",
			edit: func(t *testing.T, ws string) {
				writeStoppedWork(t, ws)
				sub := filepath.Join(ws, "vendor", "sub")
				writeTree(t, sub, map[string]string{"lib.go": "package lib\n"})
				git(t, sub, "init", "-q")
				git(t, sub, "add", "-A")
				git(t, sub, "commit", "-qm", "nested")
			},
			notKept: []string{stoppedWork, "vendor/sub/lib.go"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			withAdapter(t, func(t *testing.T) {
				repo := devFixtureRepo(t)
				f := preparedRun(t)
				withGit(t, f, lookGit(t))
				out := runHarvestLimitFlow(t, f, harvestLimitFlow{
					repo:     repo,
					attempts: []func(t *testing.T, ws string){tc.edit, addNote},
				})
				runs := wantStages(t, out.detail, "implement", "implement")
				wantFailedWithoutPartial(t, repo, runs[0], contract.FailureClassHarvestRefused)
				wantFreshJob(t, out.limitOutcome, runs[1].ID, tc.notKept...)
				wantEndedDone(t, out.detail)
			})
		})
	}
}
