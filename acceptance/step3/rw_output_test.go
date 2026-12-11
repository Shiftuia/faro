package step3_test

// The checkout of a writable (rw-main) run: the output commit of the newest succeeded run of a stage its input_from
// lists that recorded one, else none, so Prepare starts at the task's base pin.

import (
	"maps"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/task"
)

// writableEnv is research with its execute stage an rw stage on rw-main for one repo, on the repo's toolchain image,
// listing itself in input_from: a decision gate's resume continues from the stage's own output. Its config carries
// the [harvest] table and commit author config load requires of an active rw stage, limits already defaulted.
func writableEnv(t *testing.T) task.Env {
	t.Helper()
	env := envWith(t, func(d map[string]any) {
		intake := d["intake"].(map[string]any)
		intake["repos"], intake["aliases"] = []any{"one"}, []any{}
		execute := stageNamed(t, d, "execute")
		execute["input_from"] = []any{"execute"}
		a := execute["agent"].(map[string]any)
		a["permissions"], a["image"] = []any{"rw"}, "repo-toolchain"
		a["workspace"] = map[string]any{"zero": nil, "one": "rw-main", "many": nil}
	})
	env.Config.Harvest = &contract.ConfigHarvest{Gitleaks: "/usr/local/bin/gitleaks",
		MaxChangedFiles: 400, MaxChangedBytes: 8388608, MaxFileBytes: 2097152, MinFreeMiB: 2048}
	env.Config.Git = &contract.ConfigGit{CredentialHelper: "/bin/false",
		Author: &contract.GitIdentity{Name: "Faro Harvest", Email: "faro@example.invalid"}}
	return env
}

// submittedOnBase is the task submission with one primary repo naming a base branch.
func (w *world) submittedOnBase(base contract.Key) task.Input {
	in := w.submitted()
	p := in.Payload.(contract.EventPayloadTaskSubmitted)
	p.Spec.Repos = []contract.TaskRepo{{RepoID: "hostres", Kind: contract.RepoKindPrimary, BaseBranch: &base}}
	in.Payload = p
	return in
}

// endedBlocked ends run blocked (a decision gate), recording output when it is not nil.
func (w *world) endedBlocked(run contract.UUID, output *contract.StageOutput) task.Input {
	in := w.endedOK(run, contract.StageOutcomeBlocked)
	p := in.Payload.(contract.EventPayloadStageRunEnded)
	p.Result.Output = output
	in.Payload = p
	return in
}

// resumeExecute answers the open decision gate and admits the execute run its resume claims.
func (w *world) resumeExecute() (contract.UUID, contract.Job) {
	w.t.Helper()
	w.advance(time.Minute)
	w.accept(w.answered(w.openGate().ID, "ours", reviewer))
	w.advance(time.Second)
	w.accept(w.claimed("execute"))
	run := w.last()
	w.advance(time.Second)
	return run, startJob(w.t, w.accept(w.admitted(run, false)))
}

// The start job names the routing keys whose edge opens a decision gate, read from the pinned declaration (research's
// execute: blocked), so the worker requires the question on exactly those before it holds or harvests a result.
func TestStartJobNamesTheStagesDecisionKeys(t *testing.T) {
	for name, env := range map[string]task.Env{"research": newEnv(t), "writable": writableEnv(t)} {
		t.Run(name, func(t *testing.T) {
			w := newWorldEnv(t, env)
			w.accept(w.submittedOnBase("feature/tests"))
			w.advance(time.Second)
			w.accept(w.claimed("execute"))
			run := w.last()
			w.advance(time.Second)
			job := startJob(t, w.accept(w.admitted(run, false)))
			got := job.Spec.Agent.Result.DecisionKeys
			if len(got) != 1 || got[0] != contract.StageOutcomeBlocked {
				t.Fatalf("decision keys %q, want [blocked]", got)
			}
		})
	}
}

func TestRwCheckoutStartsFromTheNewestListedOutput(t *testing.T) {
	w := newWorldEnv(t, writableEnv(t))
	w.accept(w.submittedOnBase("feature/tests"))
	w.advance(time.Second)
	w.accept(w.claimed("execute"))
	r1 := w.last()
	w.advance(time.Second)
	first := startJob(t, w.accept(w.admitted(r1, false)))
	equal(t, "workspace", first.WorkspaceKind, contract.WorkspaceKindRwMain)
	if len(first.Repos) != 1 || first.Repos[0].Checkout != nil {
		t.Fatalf("first job repos %+v, want one repo and no checkout: nothing recorded an output yet", first.Repos)
	}
	if b := first.Repos[0].BaseBranch; b == nil || *b != "feature/tests" {
		t.Fatalf("base branch %v, want the task's feature/tests", b)
	}
	equal(t, "start job image", first.Spec.Agent.Image, "repo-toolchain")
	if first.Dev == nil {
		t.Fatal("an rw-main job without its dev block")
	}
	images := map[string]string{}
	for key, row := range w.env.Config.Images {
		images[key] = row.Ref
	}
	if !maps.Equal(map[string]string(first.Dev.Images), images) {
		t.Fatalf("dev images %v, want every configured row %v", first.Dev.Images, images)
	}
	if first.Dev.Toolchain != nil || len(first.Dev.ReadOnly) != 0 {
		t.Fatalf("start job dev %+v, want nothing Prepare resolves", *first.Dev)
	}

	output := &contract.StageOutput{RepoID: "hostres", Base: contract.GitSHA(strings.Repeat("1", 40)),
		Commit: contract.GitSHA(strings.Repeat("2", 40)), Ref: "refs/faro/out/" + hex(r1)}
	w.accept(w.started(r1, w.newLeaseRef(r1)))
	w.advance(time.Minute)
	w.accept(w.endedBlocked(r1, output))
	if got := w.run(r1).Output; got == nil || !reflect.DeepEqual(*got, *output) {
		t.Fatalf("run output %v, want the recorded %v", got, *output)
	}

	r2, second := w.resumeExecute()
	wantCheckout(t, second, output.Commit, r1)
	w.accept(w.started(r2, w.newLeaseRef(r2)))
	w.advance(time.Minute)
	w.accept(w.endedBlocked(r2, nil))

	_, third := w.resumeExecute()
	wantCheckout(t, third, output.Commit, r1)
}

func wantCheckout(t *testing.T, job contract.Job, commit contract.GitSHA, from contract.UUID) {
	t.Helper()
	c := job.Repos[0].Checkout
	if c == nil || c.Commit != commit || c.FromRun != from {
		t.Fatalf("checkout %+v, want %s from run %s, the newest listed run that recorded an output", c, commit, from)
	}
}

func hex(id contract.UUID) string { return strings.ReplaceAll(string(id), "-", "") }
