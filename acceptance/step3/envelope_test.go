package step3_test

import (
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
)

// X-3. Core reads only the envelope of an agent body: the stage's schema id, an edge for the routing key, a status
// equal to it and, on a decision edge alone, a valid question. Fields the worker already validated once are not read
// again: a fitting envelope is accepted and stored verbatim whatever else the body holds, and an unfit one ends
// invalid_output.
func TestCoreReadsOnlyTheEnvelope(t *testing.T) {
	for name, edit := range map[string]func(map[string]any){
		"status alone":              func(b map[string]any) { clear(b); b["status"] = "done"; b["question"] = nil },
		"no question member":        func(b map[string]any) { delete(b, "question") },
		"a member the schema lacks": func(b map[string]any) { b["extra"] = true },
		"NUL in the title":          func(b map[string]any) { b["title"] = "a\x00b" },
		"a null list":               func(b map[string]any) { b["findings"] = nil },
		"an unknown enum value": func(b map[string]any) {
			b["sources"].([]any)[0].(map[string]any)["kind"] = "future"
		},
	} {
		t.Run("accepted/"+name, func(t *testing.T) {
			w := newWorld(t)
			run := w.toRunning()
			body := researchBody(false)
			edit(body)
			res := w.accept(w.endedWith(run, shipped.ResearchSchema, contract.StageOutcomeDone, body))
			rec := w.run(run)
			if rec.State != contract.StageRunStateSucceeded || rec.RoutingKey == nil || *rec.RoutingKey != contract.StageOutcomeDone ||
				!jsonEqual(t, rec.Result, body) {
				t.Fatalf("a fitting envelope was not accepted verbatim: %s", describe(res.in, res.out))
			}
			if next := w.run(w.last()); next.Stage != "deliver" {
				t.Fatalf("the done edge did not create the deliver run: %+v", next)
			}
		})
	}
	for name, tc := range map[string]struct {
		key  contract.StageOutcome
		edit func(map[string]any)
	}{
		"a key without an edge":       {"maybe", func(b map[string]any) { b["status"] = "maybe" }},
		"a status that is not a text": {contract.StageOutcomeDone, func(b map[string]any) { b["status"] = 7 }},
		"a question on a done edge":   {contract.StageOutcomeDone, func(b map[string]any) { b["question"] = researchBody(true)["question"] }},
		"no question on the decision edge": {contract.StageOutcomeBlocked, func(b map[string]any) {
			b["status"] = "blocked"
			delete(b, "question")
		}},
	} {
		t.Run("invalid_output/"+name, func(t *testing.T) {
			w := newWorld(t)
			run := w.toRunning()
			body := researchBody(false)
			tc.edit(body)
			res := w.accept(w.endedWith(run, shipped.ResearchSchema, tc.key, body))
			mustInvalidOutputPath(t, w, res, run)
		})
	}
}

// The start job of an agent stage carries the result schema its declaration names, as the load registered it:
// id, digest, bytes and the wire copy derived from them, which is all the worker and runner need.
func TestStartJobCarriesTheStageResultSchema(t *testing.T) {
	w := newWorld(t)
	w.accept(w.submitted())
	w.advance(time.Second)
	w.accept(w.claimed("execute"))
	r1 := w.last()
	w.advance(time.Second)
	res := w.accept(w.admitted(r1, false))
	onlyCommand(t, res.out, contract.CommandKindStartJob, r1, "")
	job := res.out.Commands[0].Payload.(contract.CommandPayloadStartJob).Job
	want, ok := loadResearch(t).Graph.Result("execute")
	if !ok {
		t.Fatal("the research graph holds no result schema for execute")
	}
	got := job.Spec.Agent.Result
	if got.ID != shipped.ResearchSchema || got.ID != want.ID || got.SHA256 != want.SHA256 ||
		got.Schema != string(shipped.Schemas(t)["schemas/result.research.v2.json"]) || got.Wire != want.Wire {
		t.Fatalf("start job result {%s %s, %d schema bytes, %d wire bytes}, want the loaded research schema %s %s",
			got.ID, got.SHA256, len(got.Schema), len(got.Wire), want.ID, want.SHA256)
	}
}
