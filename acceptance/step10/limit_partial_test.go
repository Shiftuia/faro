package step10_test

// A writable run stopped by its route's limit keeps its tree (task 58970), through the writer, the dispatcher, the
// container worker and its harvest on local Git. An implement run that edits the checkout and then ends with the
// recorded five-hour 429 is harvested like a normal end into a partial commit on its own out ref, recorded on the run
// as partial_output and never as its output; the stage's next attempt, on the next account, checks that commit out,
// keeps the stage's original base, is told in its prompt that it continues stopped work, and ends done with one commit
// whose parent is that base. An unchanged tree, a non-limit failure and a partial the secret scan refuses all retry
// fresh. Prepare publishes a continuation's base and start, and refuses one that also rebases.
//
// `limit_partial_test.go` (task 58970) runs `limitFlow` over `devDeclaration` with a second enabled account of the
// same CLI: an attempt edits its checkout and ends with the recorded `v1-five-hour-429` (exit 1) or `sigterm` (exit
// 143, `protocol_error`), later ones `done`. A limit on a changed tree must leave `partial_output` (base main's head,
// no start, commit one child of base holding the edit, `ref` the run's out ref, kept after its end) and no output; the
// next attempt on `second-account` checks it out (`checkout.continuation`: base and the limited run's route cli and
// model), its HEAD the partial, `dev.base` main's head, no `dev.rebase`, its prompt naming the limited run, the
// partial, the base, the cli, the model and "continue the stopped work", and ends done with one commit from the base
// holding both edits. An unchanged tree, a `protocol_error` end (retried through its gate) and a partial holding
// `leakSource` keep no partial or ref, and the retry checks out the base. A hand-built continuation (`startJob`) with
// a start commit carrying a change to the protected guide must publish `dev.base` and `dev.start` from it and succeed;
// one that also carries `dev.rebase` must end `protocol_error` before any container.

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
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
)

// stoppedWork is what the limited agent had written when its route ran out.
const stoppedWork = "notes/partial.txt"

// turnEnd is how an attempt's agent turn ends: the recorded five-hour 429, the recorded SIGTERM (protocol_error), a
// done result, or silence past a one-second wall budget, which the wall watchdog stops (budget_exhausted).
type turnEnd int

const (
	endLimit turnEnd = iota
	endKilled
	endDone
	endBudget
)

// limitAttempt is one implement attempt: the agent's edit of its checkout (nil: none) and how its turn ends.
type limitAttempt struct {
	edit func(t *testing.T, ws string)
	end  turnEnd
}

// limitFlow is one devDeclaration task whose implement attempts run in turn; an attempt past them ends done with
// addNote. secondAccount configures a second enabled account of the same CLI, so a limit moves on to it at once. A
// failure gate is answered once with answer (retry when empty), carrying extendS.
type limitFlow struct {
	repo          contract.ConfigReposElem
	attempts      []limitAttempt
	secondAccount bool
	answer        contract.Key
	extendS       *int
}

type limitOutcome struct {
	detail contract.TaskDetail
	// jobs are the published jobs by run; found and heads are, by run, the files and the HEAD its checkout held
	// when its container started; prompts are the runs' prompts.
	jobs    map[contract.UUID]contract.Job
	found   map[contract.UUID]map[string]string
	heads   map[contract.UUID]string
	prompts map[contract.UUID]string
}

// recordedStream is the Claude capture name with its session replaced by job's.
func recordedStream(t *testing.T, name, sid string, job contract.Job) string {
	t.Helper()
	raw := read(t, "../../testdata/claude/"+name+".stdout.jsonl")
	return string(bytes.ReplaceAll(raw, []byte("00000000-0000-4000-8000-0000000000"+sid),
		[]byte(job.Spec.Agent.Session.SessionID)))
}

// putTurn makes the fake CLI's turns end as end for job. endBudget rewrites job's run directory job.json to a
// one-second wall budget and holds the silent turn far past it, so the wall watchdog stops it.
func putTurn(t *testing.T, f runFixture, job contract.Job, end turnEnd) {
	t.Helper()
	stream, code, hold := string(devTurn(t, job, nil)), "", ""
	switch end {
	case endLimit:
		stream, code = recordedStream(t, "v1-five-hour-429", "b2", job), "1"
	case endKilled:
		stream, code = recordedStream(t, "sigterm", "a7", job), "143"
	case endBudget:
		job.Timeouts.WallS, job.Timeouts.StallS = 1, 60
		writeJSON(t, filepath.Join(string(job.Paths.RunDir), "job.json"), job)
		stream, hold = "", "30s"
	case endDone:
	}
	if hold != "" {
		f.fake.put(t, "hold-turn", hold)
	} else if err := os.Remove(filepath.Join(f.fake.root, "hold-turn")); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	f.fake.put(t, "turn-false", stream)
	f.fake.put(t, "turn-true", stream)
	if code != "" {
		f.fake.put(t, "exit-code", code)
	} else if err := os.Remove(filepath.Join(f.fake.root, "exit-code")); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
}

func runLimitFlow(t *testing.T, f runFixture, flow limitFlow) limitOutcome {
	t.Helper()
	requireSandbox(t)
	ctx := withTimeout(t)
	db := migratedResearchDB(t)
	cfg := example[contract.Config](t, "config.example")
	configureRunRoots(&cfg, f)
	if flow.secondAccount {
		first := cfg.Routing.Accounts[0]
		cfg.Routing.Accounts = append(cfg.Routing.Accounts, contract.Account{ID: "second-account", CLI: first.CLI,
			TokenFile: first.TokenFile, MaxConcurrent: first.MaxConcurrent, Enabled: true})
	}
	withDev(t, &cfg, flow.repo, 4096)
	rev := contract.GitSHA(strings.Repeat("a", 40))
	local := broker.NewNone()
	writer := engine.NewWithBroker(db, cfg, suiteRoles(), fixtureClock, nil, local)
	reply := submitDev(t, writer, flow.repo.ID, nil)

	out := limitOutcome{jobs: map[contract.UUID]contract.Job{}, found: map[contract.UUID]map[string]string{},
		heads: map[contract.UUID]string{}, prompts: map[contract.UUID]string{}}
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
		attempt := limitAttempt{edit: addNote, end: endDone}
		if n < len(flow.attempts) {
			attempt = flow.attempts[n]
		}
		if attempt.edit != nil {
			attempt.edit(t, ws)
		}
		putTurn(t, f, job, attempt.end)
		must(t, w.Exec(ctx, string(job.Paths.RunDir)))
		if prompt, err := os.ReadFile(filepath.Join(string(job.Paths.RunDir), "prompt.md")); err == nil {
			out.prompts[job.StageRunID] = string(prompt)
		}
	}
	stamp, err := store.CanonicalTS(fixtureClock().Format(time.RFC3339Nano))
	must(t, err)
	detail := func() contract.TaskDetail {
		d, found, err := engine.TaskDetail(ctx, db, cfg, contract.Timestamp(stamp), reply.TaskID)
		must(t, err)
		if !found {
			t.Fatal("the task is missing")
		}
		return d
	}
	handled := map[contract.UUID]bool{}
	// Each round starts what is admitted; a quiet round answers an open failure gate with retry once.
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
		if open == nil || answered {
			break
		}
		answer := flow.answer
		if answer == "" {
			answer = "retry"
		}
		answerFailureGateExtending(t, writer, *open, answer, flow.extendS)
		answered = true
		must(t, writer.Schedule(ctx))
	}
	out.detail = detail()
	return out
}

// writeStoppedWork is the limited agent's half-done edit.
func writeStoppedWork(t *testing.T, ws string) {
	writeTree(t, ws, map[string]string{stoppedWork: "half of the agent's work\n"})
}

// wantEndedDone requires the task done checked.
func wantEndedDone(t *testing.T, detail contract.TaskDetail) {
	t.Helper()
	if o := detail.Task.Outcome; detail.Task.State != contract.TaskStateDone || o == nil || o.Code != "checked" {
		t.Fatalf("task %s with outcome %+v, want done checked", detail.Task.State, o)
	}
}

// wantFailedWithoutPartial requires run failed(class) with neither output nor partial_output, and no out ref in clone.
func wantFailedWithoutPartial(t *testing.T, repo contract.ConfigReposElem, run contract.StageRunRecord, class contract.FailureClass) {
	t.Helper()
	if run.State != contract.StageRunStateFailed || optional(run.FailureClass) != string(class) {
		t.Fatalf("the first run ended %s(%s), want failed(%s)", run.State, optional(run.FailureClass), class)
	}
	if run.PartialOutput != nil || run.Output != nil {
		t.Fatalf("the first run recorded partial %+v and output %+v, want neither", run.PartialOutput, run.Output)
	}
	equal(t, "the first run's out ref", refIn(t, repo.Path, outRefOf(run.ID)), "")
}

// wantFreshJob requires run's job to check out the task's base (no checkout, so no continuation) and its container to
// have found none of names.
func wantFreshJob(t *testing.T, out limitOutcome, run contract.UUID, names ...string) {
	t.Helper()
	job := out.jobs[run]
	if len(job.Repos) != 1 || job.Repos[0].Checkout != nil {
		t.Fatalf("the retry checks out %+v, want the task's base", job.Repos)
	}
	for _, name := range names {
		if _, kept := out.found[run][name]; kept {
			t.Fatalf("the fresh retry found %s in its workspace", name)
		}
	}
}

// A limit end with a changed tree leaves a partial commit on its out ref, cut from the stage's base; the next attempt,
// on the second account, starts from it, its prompt names the continuation, and it ends done with one commit from the
// original base holding both runs' work.
func TestALimitedRunsPartialIsContinuedByTheNextCandidate(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		repo := devFixtureRepo(t)
		f := preparedRun(t)
		withGit(t, f, lookGit(t))
		out := runLimitFlow(t, f, limitFlow{repo: repo, secondAccount: true,
			attempts: []limitAttempt{{edit: writeStoppedWork, end: endLimit}, {edit: addNote, end: endDone}}})

		runs := wantStages(t, out.detail, "implement", "implement")
		limited, next := runs[0], runs[1]
		base := git(t, repo.Remote, "rev-parse", "refs/heads/main")
		if limited.State != contract.StageRunStateFailed || optional(limited.FailureClass) != string(contract.FailureClassLimit) {
			t.Fatalf("the first run ended %s(%s), want failed(limit)", limited.State, optional(limited.FailureClass))
		}
		if limited.Output != nil {
			t.Fatalf("the limited run recorded output %+v, want none: a partial is never the stage's output", *limited.Output)
		}
		partial := limited.PartialOutput
		if partial == nil {
			t.Fatal("the limited run recorded no partial_output")
		}
		equal(t, "the partial's base", string(partial.Base), base)
		equal(t, "the partial's ref", partial.Ref, outRefOf(limited.ID))
		equal(t, "the partial's repo", partial.RepoID, repo.ID)
		if partial.Start != nil {
			t.Fatalf("the partial names start %s, want none: the limited run did not rebase", *partial.Start)
		}
		commit := string(partial.Commit)
		equal(t, "the partial's out ref after its run ended", refIn(t, repo.Path, partial.Ref), commit)
		equal(t, "the partial's parent", git(t, string(repo.Path), "rev-parse", commit+"^"), base)
		equal(t, "the partial's paths", changedPaths(t, repo.Path, base, commit), stoppedWork)

		job := out.jobs[next.ID]
		if job.Spec.Agent == nil || job.Spec.Agent.Route.AccountID != "second-account" {
			t.Fatalf("the next attempt's route %+v, want the second account", job.Spec.Agent)
		}
		c := job.Repos[0].Checkout
		if c == nil || string(c.Commit) != commit || c.FromRun != limited.ID || c.Continuation == nil {
			t.Fatalf("the next attempt checks out %+v, want the partial %s from run %s with a continuation", c, commit, limited.ID)
		}
		k := c.Continuation
		route := limited.Route
		if string(k.Base) != base || k.Start != nil || route == nil || k.CLI != route.CLI || k.Model != route.Model {
			t.Fatalf("continuation %+v, want base %s, no start, and the limited run's route %+v", *k, base, route)
		}
		equal(t, "the next attempt's checkout HEAD", out.heads[next.ID], commit)
		if _, ok := out.found[next.ID][stoppedWork]; !ok {
			t.Fatalf("the next attempt did not find %s in its workspace", stoppedWork)
		}
		if job.Dev == nil || job.Dev.Base == nil || string(*job.Dev.Base) != base || job.Dev.Rebase != nil {
			t.Fatalf("the next attempt's published dev %+v, want base %s and no rebase", job.Dev, base)
		}
		prompt := out.prompts[next.ID]
		for _, name := range []string{string(limited.ID), commit, base, string(route.Model), string(route.CLI)} {
			if !strings.Contains(prompt, name) {
				t.Errorf("the continuation's prompt does not name %s", name)
			}
		}
		if !strings.Contains(strings.ToLower(prompt), "continue the stopped work") {
			t.Error("the continuation's prompt does not tell the agent to continue the stopped work")
		}

		if next.State != contract.StageRunStateSucceeded || next.Output == nil {
			t.Fatalf("the next attempt %s(%s) with output %v, want succeeded with an output", next.State,
				optional(next.FailureClass), next.Output)
		}
		final := string(next.Output.Commit)
		equal(t, "the final output's base", string(next.Output.Base), base)
		equal(t, "the final commit's parent", git(t, string(repo.Path), "rev-parse", final+"^"), base)
		equal(t, "the final output's paths", changedPaths(t, repo.Path, base, final), "notes/change.txt\n"+stoppedWork)
		if next.PartialOutput != nil {
			t.Fatalf("the done run recorded partial %+v", *next.PartialOutput)
		}
		wantEndedDone(t, out.detail)
	})
}

// A limit end with an unchanged tree records no partial and keeps no ref; the next attempt starts fresh.
func TestALimitWithAnUnchangedTreeRetriesFresh(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		repo := devFixtureRepo(t)
		f := preparedRun(t)
		withGit(t, f, lookGit(t))
		out := runLimitFlow(t, f, limitFlow{repo: repo, secondAccount: true,
			attempts: []limitAttempt{{end: endLimit}, {edit: addNote, end: endDone}}})
		runs := wantStages(t, out.detail, "implement", "implement")
		wantFailedWithoutPartial(t, repo, runs[0], contract.FailureClassLimit)
		wantFreshJob(t, out, runs[1].ID)
		wantEndedDone(t, out.detail)
	})
}

// Any other failure keeps today's fresh retry: a protocol_error end (the CLI killed by SIGTERM) after an edit records
// no partial, keeps no ref, and the retry its failure gate's answer creates starts from the task's base without the
// edit.
func TestANonLimitFailureRetriesFresh(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		repo := devFixtureRepo(t)
		f := preparedRun(t)
		withGit(t, f, lookGit(t))
		out := runLimitFlow(t, f, limitFlow{repo: repo,
			attempts: []limitAttempt{{edit: writeStoppedWork, end: endKilled}, {edit: addNote, end: endDone}}})
		runs := wantStages(t, out.detail, "implement", "implement")
		wantFailedWithoutPartial(t, repo, runs[0], contract.FailureClassProtocolError)
		wantFreshJob(t, out, runs[1].ID, stoppedWork)
		wantEndedDone(t, out.detail)
	})
}

// A partial is scanned like any harvest: one holding a secret is refused, so the run keeps no partial and no ref,
// its end stays limit (the stage still fails over at once), and the next attempt starts fresh without the leak.
func TestALimitedPartialHoldingASecretIsRefused(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		repo := devFixtureRepo(t)
		f := preparedRun(t)
		withGit(t, f, lookGit(t))
		source, _ := leakSource()
		leak := func(t *testing.T, ws string) {
			writeTree(t, ws, map[string]string{leakFile: source, stoppedWork: "half of the agent's work\n"})
		}
		out := runLimitFlow(t, f, limitFlow{repo: repo, secondAccount: true,
			attempts: []limitAttempt{{edit: leak, end: endLimit}, {edit: addNote, end: endDone}}})
		runs := wantStages(t, out.detail, "implement", "implement")
		wantFailedWithoutPartial(t, repo, runs[0], contract.FailureClassLimit)
		wantFreshJob(t, out, runs[1].ID, leakFile, stoppedWork)
		wantEndedDone(t, out.detail)
	})
}

// stoppedRun is the run id a hand-built continuation names as the one that stopped.
const stoppedRun = contract.UUID("0193a1b2-c3d4-7e5f-8a9b-0000000000e7")

// stoppedRebasedRun builds, in repo's clone, what a limited rebased run leaves: a start commit on top of main that
// changes the fixture's protected guide (main's newer guide the rebase carried), held by the run's start ref, and a
// partial commit on the start adding stoppedWork, held by its out ref. It returns main's head, the start and the
// partial.
func stoppedRebasedRun(t *testing.T, repo contract.ConfigReposElem) (base, start, partial string) {
	t.Helper()
	clone := string(repo.Path)
	base = git(t, clone, "rev-parse", "refs/remotes/origin/main")
	git(t, clone, "switch", "-q", "-c", "stopped-run", base)
	commitFiles(t, clone, map[string]string{"docs/guide.md": "main's newer guide\n"}, "rebased start")
	start = git(t, clone, "rev-parse", "HEAD")
	commitFiles(t, clone, map[string]string{stoppedWork: "half of the agent's work\n"}, "partial")
	partial = git(t, clone, "rev-parse", "HEAD")
	hex := strings.ReplaceAll(string(stoppedRun), "-", "")
	git(t, clone, "update-ref", "refs/faro/start/"+hex, start)
	git(t, clone, "update-ref", "refs/faro/out/"+hex, partial)
	git(t, clone, "switch", "-q", "main")
	git(t, clone, "branch", "-q", "-D", "stopped-run")
	return base, start, partial
}

// continuationCheckout is the start job's repos[0].checkout of a continuation from stoppedRun.
func continuationCheckout(base, start, partial string) map[string]any {
	return map[string]any{"commit": partial, "from_run": string(stoppedRun), "continuation": map[string]any{
		"base": base, "start": start, "cli": "subscription", "model": "primary-model"}}
}

// Prepare publishes a continuation's base and start as dev.base and dev.start: the run starts at the partial, its
// harvest judges protected paths against the stopped run's start (so the guide the rebase carried is not refused),
// and its output's base and its commit's parent are the stage's original base.
func TestAContinuationPublishesTheStoppedRunsBaseAndStart(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		repo := devFixtureRepo(t)
		base, start, partial := stoppedRebasedRun(t, repo)
		f := preparedRun(t)
		withGit(t, f, lookGit(t))
		var head string
		out := runDev(t, f, devRun{repo: repo, memMiB: 4096, startJob: func(job map[string]any) {
			job["repos"].([]any)[0].(map[string]any)["checkout"] = continuationCheckout(base, start, partial)
		}, beforeExec: func(t *testing.T, job contract.Job, _ worker.Dependencies) {
			head = git(t, string(job.Paths.Workspace), "rev-parse", "HEAD")
		}})
		succeededOnce(t, out.detail)
		equal(t, "the continuation's checkout HEAD", head, partial)
		dev := out.published.Dev
		if dev == nil || dev.Base == nil || string(*dev.Base) != base || dev.Start == nil || string(*dev.Start) != start {
			t.Fatalf("published dev %+v, want base %s and start %s", dev, base, start)
		}
		o := out.detail.StageRuns[0].Output
		equal(t, "the output's base", string(o.Base), base)
		equal(t, "the output commit's parent", git(t, string(repo.Path), "rev-parse", string(o.Commit)+"^"), base)
		equal(t, "the output's paths", changedPaths(t, repo.Path, base, string(o.Commit)),
			"docs/guide.md\nnotes/change.txt\n"+stoppedWork)
		promptNames(t, *out.published, contract.RelPath(partial), contract.RelPath(stoppedRun))
	})
}

// A job that both continues a partial and rebases is refused before any container: protocol_error and its gate.
func TestAContinuationThatAlsoRebasesStartsNoContainer(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		repo := devFixtureRepo(t)
		base, start, partial := stoppedRebasedRun(t, repo)
		f := preparedRun(t)
		withGit(t, f, lookGit(t))
		out := runDev(t, f, devRun{repo: repo, memMiB: 4096, startJob: func(job map[string]any) {
			job["repos"].([]any)[0].(map[string]any)["checkout"] = continuationCheckout(base, start, partial)
			job["dev"].(map[string]any)["rebase"] = map[string]any{"onto": base, "from": base}
		}})
		failedBeforeAnyContainer(t, f, out, contract.FailureClassProtocolError)
	})
}
