package step8_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/maintenance"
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

// The delivery dir a deliver job names outlives every GC while its task is open, so a retry finds the intent in it, and
// goes at the first GC after the task closes.
func TestGCRemovesTheDeliveryDirTheJobNamedOnceItsTaskEnds(t *testing.T) {
	scenario(t, "none", func(b *lab) {
		t := b.t
		task := b.intake("deliver-dir-gc")
		j := b.start(task, "execute")
		b.finish(j)
		b.terminal(j, "succeeded", "")
		d := b.start(task, "deliver")
		dir := string(d.Spec.Deliver.DeliveryDir)
		must(t, os.MkdirAll(dir, 0o700))
		must(t, os.WriteFile(filepath.Join(dir, "intent.json"), []byte("{}\n"), 0o600))
		// The lab's clones and the example's image caches are none of this sweep's business.
		cfg := b.cfg
		cfg.Repos, cfg.Images = nil, nil
		dirAfterGC := func() bool {
			advance(time.Second)
			_, err := maintenance.New(b.peer, cfg, time.Now, nil).Run(t.Context(), contract.CommandPayloadRunMaintenance{
				Kind: contract.MaintenanceKindGC, Trigger: contract.CommandPayloadRunMaintenanceTriggerOperator})
			must(t, err)
			_, err = os.Stat(filepath.Join(dir, "intent.json"))
			return err == nil
		}

		want(t, dirAfterGC(), true)
		b.finish(d)
		b.terminal(d, "succeeded", "")
		want(t, scalar[string](t, b.peer, "SELECT state FROM tasks WHERE id=?", task), "done")
		want(t, dirAfterGC(), false)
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
