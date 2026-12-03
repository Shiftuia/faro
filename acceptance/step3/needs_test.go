package step3_test

// Start jobs built from declared stage needs: capacity and image rows from config, guidance and permissions from the
// declaration, a stage's input from the stages its input_from lists, and a repo lease on an agent stage.

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/task"
)

// startJob is the one start_job an accepted admission emitted.
func startJob(t *testing.T, r result) contract.Job {
	t.Helper()
	for _, c := range r.out.Commands {
		if c.Record.Kind == contract.CommandKindStartJob {
			return c.Payload.(contract.CommandPayloadStartJob).Job
		}
	}
	t.Fatalf("%s emitted no start_job", r.in.Event.Kind)
	return contract.Job{}
}

// envWith is newEnv with the research declaration after edit changes it.
func envWith(t *testing.T, edit func(d map[string]any)) task.Env {
	t.Helper()
	env := newEnv(t)
	g, err := declarationWith(t, edit)
	if err != nil {
		t.Fatal(err)
	}
	env.Graph = g
	return env
}

func stageNamed(t *testing.T, d map[string]any, id string) map[string]any {
	t.Helper()
	for _, s := range d["stages"].([]any) {
		if m := s.(map[string]any); m["id"] == id {
			return m
		}
	}
	t.Fatalf("no stage %s", id)
	return nil
}

// admittedHolding admits run holding the lease of repo, with a route when it is an agent run.
func (w *world) admittedHolding(run contract.UUID, repo contract.Key) task.Input {
	in := w.admitted(run, true)
	p := in.Payload.(contract.EventPayloadStageRunAdmitted)
	p.RepoLease = &contract.EventPayloadStageRunAdmittedRepoLease{RepoID: repo}
	in.Payload = p
	return in
}

func equal[T comparable](t *testing.T, what string, got, want T) {
	t.Helper()
	if got != want {
		t.Fatalf("%s = %v, want %v", what, got, want)
	}
}

func sameJSON(t *testing.T, what string, got, want any) {
	t.Helper()
	g, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	x, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	if string(g) != string(x) {
		t.Fatalf("%s = %s, want %s", what, g, x)
	}
}

// Each start job carries what its stage declares, resolved when the job is built: the capacity row config holds
// for the stage's key (not a profile the build knows), the image reference of the agent stage's image key, its
// guidance and permissions as declared; the deliver job its lease repo, fencing token and input.
func TestStartJobsCarryTheDeclaredNeeds(t *testing.T) {
	w := newWorld(t)
	w.env.Config.Capacity["agent"] = contract.CapacityRow{CPUTokens: 2, MemMiB: 6144}
	w.accept(w.submitted())
	w.advance(time.Second)
	w.accept(w.claimed("execute"))
	r1 := w.last()
	w.advance(time.Second)
	job := startJob(t, w.accept(w.admitted(r1, false)))
	sameJSON(t, "execute capacity", job.Capacity, contract.JobCapacity{Key: "agent", CPUTokens: 2, MemMiB: 6144})
	equal(t, "execute fencing token", job.FencingToken, (*contract.Seq)(nil))
	agent := job.Spec.Agent
	if agent == nil {
		t.Fatal("the execute job has no agent spec")
	}
	declared, _ := w.env.Graph.Stage("execute")
	equal(t, "image", agent.Image, w.env.Config.Images["agent"].Ref)
	equal(t, "guidance", agent.Guidance, declared.Agent.Guidance)
	if !slices.Equal(agent.Permissions, declared.Agent.Permissions) {
		t.Fatalf("permissions %v, want the declared %v", agent.Permissions, declared.Agent.Permissions)
	}
	equal(t, "execute input", agent.Inputs.StageResult, (*contract.StageResult)(nil))

	w.advance(time.Second)
	w.accept(w.started(r1, w.newLeaseRef(r1)))
	w.advance(time.Minute)
	w.accept(w.endedOK(r1, contract.StageOutcomeDone))
	d1 := w.last()
	w.advance(time.Second)
	in := w.admitted(d1, true)
	job = startJob(t, w.accept(in))
	sameJSON(t, "deliver capacity", job.Capacity, contract.JobCapacity{Key: "light", CPUTokens: 1, MemMiB: 512})
	if job.FencingToken == nil || *job.FencingToken != in.Event.Seq {
		t.Fatalf("deliver fencing token %v, want the admitting seq %d", job.FencingToken, in.Event.Seq)
	}
	equal(t, "deliver workspace", job.WorkspaceKind, contract.WorkspaceKindDir)
	equal(t, "deliver target", job.Spec.Deliver.Target, contract.Key("vault"))
	equal(t, "deliver repo", job.Spec.Deliver.RepoID, contract.Key("second-brain"))
	equal(t, "job repo", job.Repos[0].RepoID, contract.Key("second-brain"))
	equal(t, "deliver source", job.Spec.Deliver.SourceStageRunID, r1)
}

// A stage's input is the stored result of the newest succeeded run of a stage it lists, whatever the list's order;
// a stage whose listed stages have not succeeded gets no input and starts from its pins.
func TestInputFromPicksTheNewestListedResult(t *testing.T) {
	for name, deliverFrom := range map[string][]any{
		"older stage listed first": {"execute", "review"},
		"newer stage listed first": {"review", "execute"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorldEnv(t, envWith(t, func(d map[string]any) {
				execute := stageNamed(t, d, "execute")
				review := map[string]any{}
				for k, v := range execute {
					review[k] = v
				}
				review["id"], review["input_from"] = "review", []any{"execute"}
				execute["input_from"] = []any{"review"}
				d["stages"] = append(d["stages"].([]any), review)
				stageNamed(t, d, "deliver")["input_from"] = deliverFrom
				to := func(stage, gate any) map[string]any { return map[string]any{"stage": stage, "gate": gate, "end": nil} }
				edges := []any{
					map[string]any{"from": "execute", "on": "done", "to": to("review", nil)},
					map[string]any{"from": "review", "on": "done", "to": to("deliver", nil)},
					map[string]any{"from": "review", "on": "blocked", "to": to(nil, "decision")},
				}
				for _, e := range d["edges"].([]any) {
					if m := e.(map[string]any); m["from"] != "execute" || m["on"] != "done" {
						edges = append(edges, m)
					}
				}
				d["edges"] = edges
			}))
			w.accept(w.submitted())
			w.advance(time.Second)
			w.accept(w.claimed("execute"))
			r1 := w.last()
			w.advance(time.Second)
			first := startJob(t, w.accept(w.admitted(r1, false)))
			equal(t, "input before review ran", first.Spec.Agent.Inputs.StageResult, (*contract.StageResult)(nil))
			w.accept(w.started(r1, w.newLeaseRef(r1)))
			w.advance(time.Minute)
			w.accept(w.endedOK(r1, contract.StageOutcomeDone))

			r2 := w.last()
			equal(t, "second run's stage", w.run(r2).Stage, contract.Key("review"))
			w.advance(time.Second)
			review := startJob(t, w.accept(w.admitted(r2, false)))
			sameJSON(t, "review input", review.Spec.Agent.Inputs.StageResult, contract.StageResult{
				Stage: "execute", StageRunID: r1, Schema: shipped.ResearchSchema, RoutingKey: contract.StageOutcomeDone,
				Body: contract.StageResultBody(researchBody(false)),
			})
			w.accept(w.started(r2, w.newLeaseRef(r2)))
			w.advance(time.Minute)
			w.accept(w.endedOK(r2, contract.StageOutcomeDone))

			d1 := w.last()
			w.advance(time.Second)
			deliver := startJob(t, w.accept(w.admitted(d1, true)))
			equal(t, "delivered run", deliver.Spec.Deliver.SourceStageRunID, r2)
		})
	}
}

// An agent stage declaring a lease of the task's primary repo is admitted only holding exactly that lease, with its
// route, and the run and its job carry the admitting seq as fencing token.
func TestExecuteStageHoldsItsDeclaredRepoLease(t *testing.T) {
	w := newWorldEnv(t, envWith(t, func(d map[string]any) {
		intake := d["intake"].(map[string]any)
		intake["repos"] = []any{"one"}
		intake["aliases"] = []any{map[string]any{"name": "research.repo", "repos": "one"}}
		execute := stageNamed(t, d, "execute")
		ws := execute["agent"].(map[string]any)["workspace"].(map[string]any)
		ws["zero"], ws["many"] = nil, nil
		execute["repo_lease"] = map[string]any{"from": "task_primary", "repo_id": nil}
	}))
	w.accept(w.submitted())
	primary := w.task().Spec.Repos[0].RepoID
	w.advance(time.Second)
	w.accept(w.claimed("execute"))
	r1 := w.last()
	w.advance(time.Second)
	w.reject(w.admitted(r1, false), contract.RejectReasonInvalidTransition)
	w.reject(w.admittedHolding(r1, "second-brain"), contract.RejectReasonInvalidTransition)
	if w.run(r1).State != contract.StageRunStateWaiting {
		t.Fatal("a refused admission moved the run")
	}
	in := w.admittedHolding(r1, primary)
	job := startJob(t, w.accept(in))
	if tok := w.run(r1).RepoLeaseFencingToken; tok == nil || *tok != in.Event.Seq {
		t.Fatalf("run fencing token %v, want the admitting seq %d", tok, in.Event.Seq)
	}
	if job.FencingToken == nil || *job.FencingToken != in.Event.Seq {
		t.Fatalf("job fencing token %v, want the admitting seq %d", job.FencingToken, in.Event.Seq)
	}
	if job.Spec.Agent == nil || w.run(r1).Route == nil {
		t.Fatal("the leasing agent run lost its route")
	}
	equal(t, "job repo", job.Repos[0].RepoID, primary)
}
