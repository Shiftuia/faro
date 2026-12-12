package step3_test

// Result and admission builders the step-3 suites share, and the one structural check of rule 5 of the step-3
// reference no tool covers: core spells no gate option or effect by hand.

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/task"
)

// ---------------------------------------------------------------- builders that can disagree with themselves

// endedWith is a successful end whose result schema, routing key and body are chosen independently (R3-4).
func (w *world) endedWith(run contract.UUID, schema contract.OutputContract, key contract.StageOutcome, body map[string]any) task.Input {
	p := contract.EventPayloadStageRunEnded{State: contract.TerminalStageRunStateSucceeded, RunningS: 300,
		Invocations: []contract.Invocation{},
		Result:      &contract.EventPayloadStageRunEndedResult{Schema: schema, RoutingKey: key, Body: body}}
	return byCommand(w.in(contract.EventKindStageRunEnded, ptr(run), worker, p), w.startJob[run])
}

func (w *world) answeredExt(gate contract.UUID, option contract.Key, actor contract.Actor, ext *int) task.Input {
	in := w.answered(gate, option, actor)
	p := in.Payload.(contract.EventPayloadGateAnswered)
	p.ExtendBudgetS = ext
	in.Payload = p
	return in
}

// mustInvalidOutputPath: the report ended the run failed(invalid_output), stored no result, closed the run's commands,
// and the ladder opened a failure gate at once (README rule 1).
func mustInvalidOutputPath(t *testing.T, w *world, r result, run contract.UUID) {
	t.Helper()
	rec := w.run(run)
	if rec.State != contract.StageRunStateFailed || rec.FailureClass == nil || *rec.FailureClass != contract.FailureClassInvalidOutput ||
		rec.Result != nil || rec.RoutingKey != nil {
		t.Fatalf("run %s#%d = %s (class %v, result %v, key %v); want failed(invalid_output) with no stored result",
			rec.Stage, rec.Attempt, rec.State, rec.FailureClass, rec.Result != nil, rec.RoutingKey)
	}
	if r.out.CloseRun == nil || r.out.CloseRun.StageRunID != run {
		t.Fatalf("the failed run's commands are not closed (CloseRun %+v)", r.out.CloseRun)
	}
	// The ladder retries an invalid_output once (task 8796): the end creates the stage's next attempt and opens no gate.
	created := derivedOf[contract.EventPayloadStageRunCreated](r.out)
	if len(created) != 1 || len(derivedOf[contract.EventPayloadGateOpened](r.out)) != 0 ||
		created[0].Stage != rec.Stage || created[0].Attempt != rec.Attempt+1 ||
		created[0].Inputs.PreviousFailure == nil || *created[0].Inputs.PreviousFailure != contract.FailureClassInvalidOutput {
		t.Fatalf("want one retry of %s (attempt %d, previous_failure invalid_output) and no gate, got %s",
			rec.Stage, rec.Attempt+1, describe(r.in, r.out))
	}
	w.mustTask(contract.TaskStateRunning)
}

// ---------------------------------------------------------------- rule 5: spec is data

// TestGateKindTableIsGenerated — R3-11 (option semantics are generated into the Go table): a generated Go file holds
// the x-faro-gate-kinds table, and no hand-written core file spells a gate option id or effect as a string literal.
// INV-5
func TestGateKindTableIsGenerated(t *testing.T) {
	words := map[string]bool{}
	for _, k := range gateKinds(t) { // the structured table (amendment 3g, R4-1)
		for _, o := range k.options {
			words[o.id], words[o.effect] = true, true
		}
		if k.agentEffect != "" {
			words[k.agentEffect] = true
		}
	}
	generated := false
	for _, dir := range []string{"contract", "core/task", "core/graph", "core"} {
		entries, err := os.ReadDir(filepath.Join(repoRoot, dir))
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
				continue
			}
			path := filepath.Join(repoRoot, dir, e.Name())
			src := readFile(t, path)
			isGen := bytes.HasPrefix(src, []byte("// Code generated"))
			if isGen && bytes.Contains(src, []byte("x-faro-gate-kinds")) {
				generated = true
			}
			if isGen || dir == "contract" {
				continue
			}
			f, err := parser.ParseFile(token.NewFileSet(), path, src, 0)
			if err != nil {
				t.Fatal(err)
			}
			ast.Inspect(f, func(n ast.Node) bool {
				if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING {
					if s, err := strconv.Unquote(lit.Value); err == nil && words[s] {
						t.Errorf("%s/%s spells the gate option or effect %q by hand; take it from the generated table", dir, e.Name(), s)
					}
				}
				return true
			})
		}
	}
	if !generated {
		t.Error("no generated Go file (\"// Code generated\") under contract/ or core/ holds the x-faro-gate-kinds table")
	}
}
