package step8_test

import (
	"strings"
	"testing"
	"testing/synctest"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
)

// A research task's deliver stage carries the stored execute result to the
// Deliverer its declaration names, never to the agent process, and the task
// ends done(delivered) with the delivery's ref@commit as its outcome.
func TestResearchTaskEndsDeliveredThroughItsDeliverer(t *testing.T) {
	scenario(t, "none", func(b *lab) {
		task := b.intake("deliver-end-to-end")
		j := b.start(task, "execute")
		b.started(j, false, true, 1)
		if strings.Contains(string(read(t, b.file(j, "prompt.md"))), "## Repositories") {
			t.Fatal("a task without repos got a repositories section")
		}
		b.finish(j)
		b.terminal(j, "succeeded", "")

		d := b.start(task, "deliver")
		want(t, d.WorkspaceKind, contract.WorkspaceKindDir)
		spec := d.Spec.Deliver
		want(t, spec.Target, contract.Key("vault"))
		want(t, spec.RepoID, contract.Key("second-brain"))
		want(t, spec.Remote, b.cfg.Repos[1].Remote)
		want(t, spec.SourceStageRunID, j.StageRunID)
		want(t, spec.TaskID, task)
		want(t, spec.Result.Schema, shipped.ResearchSchema)
		equalJSON(t, encode(t, spec.Result.Body),
			[]byte(scalar[string](t, b.peer, "SELECT result_json FROM stage_runs WHERE id=?", j.StageRunID)))
		b.started(d, false, true, 1)
		b.finish(d)
		b.terminal(d, "succeeded", "")
		b.manifest(d, "succeeded")

		want(t, b.process.count(), 1)
		want(t, b.deliverer.memory.Writes(), 1)
		// The port's typed answer is stored as delivery.v2: the adapter's detail kept whole, no rejection.
		want(t, scalar[string](t, b.peer, `SELECT result_schema || ' ' || routing_key || ' ' || json_extract(result_json,'$.target') || ' ' ||
json_extract(result_json,'$.recovered') || ' ' || json_type(result_json,'$.rejection') || ' ' || length(json_extract(result_json,'$.detail.blob'))
FROM stage_runs WHERE id=?`, d.StageRunID), "faro/delivery.v2 delivered vault 0 null 40")
		ref := scalar[string](t, b.peer, "SELECT json_extract(result_json,'$.ref') || '@' || json_extract(result_json,'$.commit') FROM stage_runs WHERE id=?", d.StageRunID)
		want(t, scalar[string](t, b.peer, "SELECT state || ':' || outcome_code FROM tasks WHERE id=?", task), "done:delivered")
		want(t, scalar[string](t, b.peer, "SELECT json_extract(outcome_json,'$.delivery_ref') FROM tasks WHERE id=?", task), ref)
	})
}

// The prompt names each checked-out repo at the exact commit Prepare pinned
// its checkout to, so a run can cite commits without Git in its image.
func TestPromptNamesEachRepoAtItsPinnedCommit(t *testing.T) {
	repo, pin := initPrepareRepo(t, repoTempRoot)
	synctest.Test(t, func(t *testing.T) {
		b := newLab(t, "none")
		defer b.close()
		b.cfg.Repos[0] = repo
		b.bootWithRepoCheckout()
		j := b.start(b.intakeWithRepos("prompt-pins", "research.repo", primaryRepo()), "execute")
		requireRepoLaunch(b, j)
		prompt := string(read(t, b.file(j, "prompt.md")))
		inputs, repos := strings.Index(prompt, "## Stage inputs"), strings.Index(prompt, "## Repositories")
		if inputs < 0 || repos < inputs || !strings.Contains(prompt[repos:], "`"+string(repo.ID)+"` at `"+pin+"`") {
			t.Fatalf("prompt lacks a repositories section after the stage inputs naming %s at %s:\n%s", repo.ID, pin, prompt)
		}
		b.finish(j)
		b.terminal(j, "succeeded", "")
	})
}
