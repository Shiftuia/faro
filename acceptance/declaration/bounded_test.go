package declaration_test

// Bounded edges, protected outputs and the shipped dev.repo: a cycle loads only when one of its edges is bounded, a
// bound names where the task goes once it is passed, an rw-main stage may protect another rw-main stage's output,
// and dev.repo ships active with its tests, implement, check, review and delivery stages.

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worktype"
)

const (
	reviewSchemaFile = "schemas/result.review.v3.json"
)

// shippedDoc is the shipped declaration name as a generic JSON document, a fresh copy on every call.
func shippedDoc(t testing.TB, name string) map[string]any {
	t.Helper()
	var d map[string]any
	must(t, json.Unmarshal(shipped.WorkType(t, name), &d))
	return d
}

// releasedDoc is the declaration name as version released it (shipped.Released), as a generic JSON object: the base
// of a loader rule a newer shipped version no longer exercises (dev.repo v8's protect_outputs_of).
func releasedDoc(t testing.TB, name string, version int) map[string]any {
	t.Helper()
	var d map[string]any
	must(t, json.Unmarshal(shipped.Released(t, name, version), &d))
	return d
}

// loadNamed runs the work-type loader over d, filed under its own name, with every result schema it names that is
// shipped or kept for a released declaration.
func loadNamed(t testing.TB, d map[string]any) ([]worktype.Declaration, error) {
	t.Helper()
	files := map[string][]byte{d["name"].(string) + ".json": encode(t, d)}
	all := shipped.AllSchemas(t)
	for _, s := range d["stages"].([]any) {
		if a, ok := s.(map[string]any)["agent"].(map[string]any); ok {
			name := "schemas/" + strings.TrimPrefix(a["result_schema"].(string), "faro/") + ".json"
			if raw, shippedSchema := all[name]; shippedSchema {
				files[name] = raw
			} else if raw, kept := shipped.LookupResultSchema(t, name); kept {
				files[name] = raw
			}
		}
	}
	return worktype.Load(files)
}

// edgeOf is d's edge (from, on) as a generic JSON object.
func edgeOf(t testing.TB, d map[string]any, from, on string) map[string]any {
	t.Helper()
	for _, e := range d["edges"].([]any) {
		if m := e.(map[string]any); m["from"] == from && m["on"] == on {
			return m
		}
	}
	t.Fatalf("no edge %s/%s", from, on)
	return nil
}

// bound bounds e at most times, then exhausted to a gate or an end (nil for null).
func bound(e map[string]any, most any, gate, end any) {
	e["max_traversals"] = most
	e["exhausted"] = map[string]any{"gate": gate, "end": end}
}

func toStage(stage string) map[string]any {
	return map[string]any{"stage": stage, "gate": nil, "end": nil}
}

// wantBound requires the loaded declaration's edge (from, on) to be bounded at most times, then go to want ("gate
// <kind>" or "end <outcome>").
func wantBound(t testing.TB, d worktype.Declaration, from contract.Key, on contract.StageOutcome, most int, want string) {
	t.Helper()
	for _, e := range d.Decl.Edges {
		if e.From != from || e.On != on {
			continue
		}
		got := "none"
		switch {
		case e.Exhausted == nil:
		case e.Exhausted.Gate != nil && e.Exhausted.End == nil:
			got = "gate " + string(*e.Exhausted.Gate)
		case e.Exhausted.End != nil && e.Exhausted.Gate == nil:
			got = "end " + string(*e.Exhausted.End)
		}
		if e.MaxTraversals == nil || *e.MaxTraversals != most || got != want {
			t.Errorf("%s.%s is bounded %v then goes to %s, want %d then %s", from, on, e.MaxTraversals, got, most, want)
		}
		return
	}
	t.Errorf("no edge %s.%s", from, on)
}

// The graph may loop only through a bounded edge: removing every bounded edge must leave it acyclic, so a run of
// faro always ends apart from the retry ladder. A bound sits on an edge to a stage and names where the task goes once
// it is passed, a failure gate listed in gate_kinds or an end counted among the terminal outcomes. INV-3
func TestBoundedEdgesLoadOnlyWhereTheyBreakEveryCycle(t *testing.T) {
	d := shippedDoc(t, "dev.repo-lite")
	decls, err := loadNamed(t, d)
	must(t, err)
	wantBound(t, decls[0], "check", contract.StageOutcomeFailed, 2, "gate failure")

	for _, tc := range []struct {
		name string
		edit func(t *testing.T, d map[string]any)
		// onCycle lists the stages one of which the refusal names; nil only requires a refusal.
		onCycle []string
		// offCycle is a stage downstream of the cycle, not on it, which the refusal must not name.
		offCycle string
		loads    bool
	}{
		{name: "a cycle without a bound", onCycle: []string{"implement", "check"}, edit: func(t *testing.T, d map[string]any) {
			e := edgeOf(t, d, "check", "failed")
			delete(e, "max_traversals")
			delete(e, "exhausted")
		}},
		{name: "a cycle with an exit to a stage sorting first", onCycle: []string{"implement", "check"}, offCycle: "archive",
			edit: func(t *testing.T, d map[string]any) {
				e := edgeOf(t, d, "check", "failed")
				delete(e, "max_traversals")
				delete(e, "exhausted")
				renameStage(t, d, "deliver", "archive")
			}},
		{name: "a second cycle left unbounded", onCycle: []string{"implement", "check", "deliver"},
			edit: func(t *testing.T, d map[string]any) { edgeOf(t, d, "deliver", "rejected")["to"] = toStage("implement") }},
		{name: "a bound without exhausted", edit: func(t *testing.T, d map[string]any) {
			delete(edgeOf(t, d, "check", "failed"), "exhausted")
		}},
		{name: "exhausted without a bound", edit: func(t *testing.T, d map[string]any) {
			delete(edgeOf(t, d, "check", "failed"), "max_traversals")
		}},
		{name: "a bound on an edge to a gate", edit: func(t *testing.T, d map[string]any) {
			bound(edgeOf(t, d, "implement", "blocked"), 2, "failure", nil)
		}},
		{name: "a bound on an edge to an end", edit: func(t *testing.T, d map[string]any) {
			bound(edgeOf(t, d, "deliver", "delivered"), 2, "failure", nil)
		}},
		{name: "exhausted into a decision gate", edit: func(t *testing.T, d map[string]any) {
			bound(edgeOf(t, d, "check", "failed"), 2, "decision", nil)
		}},
		{name: "exhausted into a gate kind gate_kinds lacks", edit: func(t *testing.T, d map[string]any) {
			d["gate_kinds"] = []any{"decision"}
			edgeOf(t, d, "deliver", "rejected")["to"] = map[string]any{"stage": nil, "gate": nil, "end": "refused"}
			d["terminal_outcomes"] = []any{"checked", "refused"}
		}},
		{name: "exhausted naming a gate and an end", edit: func(t *testing.T, d map[string]any) {
			bound(edgeOf(t, d, "check", "failed"), 2, "failure", "gave_up")
			d["terminal_outcomes"] = []any{"checked", "gave_up"}
		}},
		{name: "exhausted naming neither", edit: func(t *testing.T, d map[string]any) {
			bound(edgeOf(t, d, "check", "failed"), 2, nil, nil)
		}},
		{name: "max_traversals 0", edit: func(t *testing.T, d map[string]any) { edgeOf(t, d, "check", "failed")["max_traversals"] = 0 }},
		{name: "max_traversals 10", edit: func(t *testing.T, d map[string]any) { edgeOf(t, d, "check", "failed")["max_traversals"] = 10 }},
		{name: "an exhausted end terminal_outcomes lacks", edit: func(t *testing.T, d map[string]any) {
			bound(edgeOf(t, d, "check", "failed"), 2, nil, "gave_up")
		}},
		{name: "an exhausted end among terminal_outcomes", loads: true, edit: func(t *testing.T, d map[string]any) {
			bound(edgeOf(t, d, "check", "failed"), 9, nil, "gave_up")
			d["terminal_outcomes"] = []any{"checked", "gave_up"}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := shippedDoc(t, "dev.repo-lite")
			tc.edit(t, d)
			decls, err := loadNamed(t, d)
			if tc.loads {
				must(t, err)
				wantBound(t, decls[0], "check", contract.StageOutcomeFailed, 9, "end gave_up")
				return
			}
			if err == nil {
				t.Fatal("the declaration loaded")
			}
			if tc.onCycle != nil && !slices.ContainsFunc(tc.onCycle, func(s string) bool { return strings.Contains(err.Error(), s) }) {
				t.Fatalf("load = %v, want a refusal naming a stage of %q", err, tc.onCycle)
			}
			if tc.offCycle != "" && strings.Contains(err.Error(), tc.offCycle) {
				t.Fatalf("load = %v, names %s, which only leaves the cycle", err, tc.offCycle)
			}
		})
	}
}

// renameStage renames stage from to to in d: its id, every edge, input list, protect list and the entry.
func renameStage(t testing.TB, d map[string]any, from, to string) {
	t.Helper()
	swap := func(list []any) {
		for i, v := range list {
			if v == from {
				list[i] = to
			}
		}
	}
	stage(t, d, from)["id"] = to
	for _, s := range d["stages"].([]any) {
		m := s.(map[string]any)
		swap(m["input_from"].([]any))
		if a, ok := m["agent"].(map[string]any); ok {
			if list, ok := a["protect_outputs_of"].([]any); ok {
				swap(list)
			}
		}
	}
	for _, e := range d["edges"].([]any) {
		m := e.(map[string]any)
		if m["from"] == from {
			m["from"] = to
		}
		if dest := m["to"].(map[string]any); dest["stage"] == from {
			dest["stage"] = to
		}
	}
	if d["entry"] == from {
		d["entry"] = to
	}
}

// An rw-main stage may protect the newest output of other rw-main execute stages, the stages that record one; a
// read-only stage has nothing to protect and a check stage records no output. dev.repo v8, as released, is the base:
// v9 protects nothing. INV-3
func TestProtectOutputsOfNamesWritableStages(t *testing.T) {
	decls, err := loadNamed(t, releasedDoc(t, "dev.repo", 8))
	must(t, err)
	implement, ok := decls[0].Graph.Stage("implement")
	if !ok || implement.Agent == nil || !slices.Equal(implement.Agent.ProtectOutputsOf, []contract.Key{"write_tests"}) {
		t.Fatalf("implement %+v, want it to protect write_tests' output", implement)
	}

	protect := func(stageID string, names ...any) func(t *testing.T, d map[string]any) {
		return func(t *testing.T, d map[string]any) {
			a := stage(t, d, "implement")["agent"].(map[string]any)
			delete(a, "protect_outputs_of")
			stage(t, d, stageID)["agent"].(map[string]any)["protect_outputs_of"] = names
		}
	}
	for _, tc := range []struct {
		name string
		edit func(t *testing.T, d map[string]any)
		// mention is what the refusal names; the schema refuses a repeated stage without naming the stage.
		mention string
	}{
		{"on a read-only stage", protect("review", "write_tests"), "review"},
		{"naming an unknown stage", protect("implement", "ghost"), "implement"},
		{"naming a check stage", protect("implement", "check"), "implement"},
		{"naming a read-only stage", protect("implement", "review"), "implement"},
		{"naming the stage itself", protect("implement", "implement"), "implement"},
		{"naming a stage twice", protect("implement", "write_tests", "write_tests"), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := releasedDoc(t, "dev.repo", 8)
			tc.edit(t, d)
			if _, err := loadNamed(t, d); err == nil || !strings.Contains(err.Error(), tc.mention) {
				t.Fatalf("load = %v, want a refusal naming %s", err, tc.mention)
			}
		})
	}
}

// A stage may write the repo contract's protected paths only when it is an rw-main stage whose outputs another stage
// protects (dev.repo v8: what it wrote is then protected by its output instead of by the contract) or the target of
// the declaration's test return or of a protected_return edge (dev.repo v9's and v12's test author, whose output
// nothing protects: it writes the oracle machinery, tools and contracts, which the implementer still may not change).
// INV-3
func TestWritesProtectedPathsOnlyWhereItsOutputIsProtected(t *testing.T) {
	decls, err := loadNamed(t, shippedDoc(t, "dev.repo"))
	must(t, err)
	for id, want := range map[contract.Key]bool{"write_tests": true, "implement": false, "review": false} {
		s, ok := decls[0].Graph.Stage(id)
		if !ok || s.Agent == nil || s.Agent.WritesProtectedPaths != want {
			t.Errorf("%s agent %+v, want writes_protected_paths %v", id, s.Agent, want)
		}
	}

	writes := func(stageID string) func(t *testing.T, d map[string]any) {
		return func(t *testing.T, d map[string]any) {
			stage(t, d, stageID)["agent"].(map[string]any)["writes_protected_paths"] = true
		}
	}
	for _, tc := range []struct {
		name, doc, mention string
		edit               func(t *testing.T, d map[string]any)
	}{
		{"on a stage nothing protects", "dev.repo", "implement", writes("implement")},
		{"on a read-only stage", "dev.repo", "review", writes("review")},
		{"once nothing protects it and no test or protected return targets it", "dev.repo", "write_tests", func(t *testing.T, d map[string]any) {
			delete(stage(t, d, "implement")["agent"].(map[string]any), "protect_outputs_of")
			delete(edgeOf(t, d, "implement", "test_wrong"), "test_return")
			// The protected handoffs ask the owner instead (AC-4), so no protected_return edge targets write_tests.
			for _, key := range [][2]string{{"implement", "protected_edit"}, {"integrate", "conflict_protected"}} {
				e := edgeOf(t, d, key[0], key[1])
				e["to"] = map[string]any{"stage": nil, "gate": "decision", "end": nil}
				delete(e, "max_traversals")
				delete(e, "exhausted")
			}
		}},
		{"on dev.repo-lite's implement", "dev.repo-lite", "implement", writes("implement")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := shippedDoc(t, tc.doc)
			tc.edit(t, d)
			if _, err := loadNamed(t, d); err == nil || !strings.Contains(err.Error(), tc.mention) {
				t.Fatalf("load = %v, want a refusal naming %s", err, tc.mention)
			}
		})
	}
	t.Run("dev.repo v8, whose implementer protects the tests", func(t *testing.T) {
		_, err := loadNamed(t, releasedDoc(t, "dev.repo", 8))
		must(t, err)
	})
}

// The shipped dev.repo is active: one run writes the tests, whose output the implement run may not change; the
// implement run may return a wrong test to the test author once (test_wrong, the declared test return), whose answer,
// fixed tests or test_right, runs implement again; Faro checks the implement output; a fresh read-only review of that
// output against the task's diff base approves it into a local branch or returns it with findings; a failed check and
// a review's changes each return to implement at most twice before a failure gate. Version 3 then integrates the
// delivered change on main, holding the task's repo lease: landed ends landed, a repo opting out ends checked, and a
// conflict or a red check after the merge returns to implement once, then opens a failure gate. Version 4 lets the test
// author end no_tests, which runs implement as done does. Version 5 moves the three agent stages to the schemas that
// carry found items. Version 6 lets implement answer a red check on the merged tree with rerun, an unbounded edge back
// to integrate (task 4555). Version 7 moves implement to the schema whose test_wrong lists every wrong test, each with
// its reason, so one return carries them all (task 5844). Version 8 declares each agent stage's outcome rules
// (declared-stage-outcomes). Version 9 (task 8794) drops the tests' protection: implement protects nothing and may
// change the tests, its test_wrong stays the optional test return, and it moves to the schema with recheck, an edge
// back to the check bounded once; every bound ends the task with its own outcome instead of a failure gate
// (test_return_exhausted, check_exhausted, review_exhausted, conflict_exhausted, integrate_failed), and
// budget_exhausted ends it failed. Version 10 (task 9767), once a conflict's rework is rebased on the conflict's main,
// lets an integrate conflict return to implement twice before it ends conflict_exhausted. Version 11 (task 9877) moves
// implement to faro/result.implement.v6, whose rerun and recheck need only the failing tests and why the failure is
// not the change's, never a passing run of the whole suite: check and integrate run it themselves. Version 12 (task
// 20166) hands a needed protected change to the stage that may make it: implement's done returns its protected edits
// as protected_edit, and an integrate conflict on a protected path ends conflict_protected, each on a protected_return
// edge to write_tests (which now reads integrate too) bounded twice, then a failure gate; write_tests may answer the
// handed diff with an unchanged done, refusing it. implement and write_tests keep their result schemas: protected_edit
// is faro's own outcome, never one of the agent's statuses. Version 13 (task 17744) designs an M or L task first:
// entry_by_tier enters it at design, whose note every later agent stage reads through context_from, and review moves to
// faro/result.review.v3, whose redesign returns to design once (design_test.go). Version 14 (task 22724) only rewords the
// stage guidance: a repository holds no status file, so no stage names one. Version 15 (task 48775) lets integrate
// reuse the passed check: integrate runs no check and holds the light capacity; a main that moved since the check ends
// it unchecked, its merged commit checked by the merged_check stage (kind check, input integrate) before integrate runs
// again; a red merged check returns to implement once, then ends integrate_failed, and implement's rerun runs the merged
// check again. Version 16 (task 68561) ends on no failure class: a run stopped by its time budget keeps its tree as a
// partial and opens the failure gate, so the owner may retry or extend the budget from it; failed is no longer one of
// its terminal outcomes. INV-3
func TestDevRepoShipsActive(t *testing.T) {
	decls, err := worktype.Load(shipped.AllWorkTypes(t))
	must(t, err)
	dev := named(t, decls, "dev.repo")
	equal(t, "status", dev.Decl.Status, contract.WorkTypeStatusActive)
	equal(t, "gaps", len(dev.Decl.Gaps), 0)
	equal(t, "notify_on_end", dev.Decl.NotifyOnEnd, true)
	equal(t, "decision_auto_default", dev.Decl.DecisionAutoDefault, false)
	if !slices.Equal(dev.Decl.Intake.Repos, []contract.RepoCount{contract.RepoCountOne}) {
		t.Fatalf("intake repos %v, want one", dev.Decl.Intake.Repos)
	}
	equal(t, "entry", dev.Graph.Entry(), contract.Key("write_tests"))
	outcomes := slices.Clone(dev.Decl.TerminalOutcomes)
	slices.Sort(outcomes)
	// No failure class ends v16+, and v19 drops unchecked_exhausted (unchecked is unbounded for outside pushes).
	wantOutcomes := []contract.OutcomeCode{"check_exhausted", "checked", "conflict_exhausted", "integrate_failed",
		"landed", "review_exhausted", "test_return_exhausted"}
	if !slices.Equal(outcomes, wantOutcomes) {
		t.Fatalf("terminal outcomes %v, want %v", dev.Decl.TerminalOutcomes, wantOutcomes)
	}
	if len(dev.Decl.EndsOnFailure) != 0 {
		t.Fatalf("ends_on_failure %v, want none: budget_exhausted opens the failure gate (task 68561)", dev.Decl.EndsOnFailure)
	}

	writer := func(id contract.Key, role contract.Key, schema contract.OutputContract, input []contract.Key, protects []contract.Key) {
		t.Helper()
		s, ok := dev.Graph.Stage(id)
		if !ok || s.Kind != contract.StageKindExecute || s.Agent == nil || s.RepoLease != nil {
			t.Fatalf("%s %+v, want an agent stage without a lease", id, s)
		}
		a := s.Agent
		one := a.Workspace.One
		if a.Role != role || a.RoleOverride || !slices.Equal(a.Permissions, []contract.Permission{contract.PermissionRw}) ||
			one == nil || *one != contract.WorkspaceKindRwMain || a.Image != "repo-toolchain" || s.Capacity != "agent-build" ||
			a.ResultSchema != schema || !slices.Equal(s.InputFrom, input) || !slices.Equal(a.ProtectOutputsOf, protects) {
			t.Fatalf("%s %+v agent %+v, want role %s writing rw-main on the toolchain with %s, input %v, protecting %v",
				id, s, *a, role, schema, input, protects)
		}
	}
	// The returned test author reads the implementer's test_wrong or protected edits and continues from its recorded
	// tree; it reads a conflict on a protected path as integrate's result.
	writer("write_tests", "test-author", "faro/result.tests.v3", []contract.Key{"write_tests", "implement", "integrate"}, nil)
	// A conflict's evidence reaches implement as integrate's result, a red merged check's as merged_check's.
	writer("implement", "dev", "faro/result.implement.v6",
		[]contract.Key{"write_tests", "check", "review", "implement", "integrate", "merged_check"}, nil)
	for stageID, want := range map[contract.Key][]contract.StageOutcome{
		"write_tests": {"blocked", "done", "no_tests", "test_right"},
		"implement":   {"blocked", "done", "recheck", "rerun", "test_wrong"},
	} {
		result, ok := dev.Graph.Result(stageID)
		keys := slices.Clone(result.RoutingKeys)
		slices.Sort(keys)
		if !ok || !slices.Equal(keys, want) || !result.Question {
			t.Fatalf("%s result %+v, want statuses %v with the envelope question", stageID, result, want)
		}
	}

	check, _ := dev.Graph.Stage("check")
	if check.Kind != contract.StageKindCheck || check.Check == nil || check.Check.Image != "repo-toolchain" ||
		check.Capacity != "check" || !slices.Equal(check.InputFrom, []contract.Key{"implement"}) {
		t.Fatalf("check %+v, want a check of implement's output on the toolchain", check)
	}

	review, _ := dev.Graph.Stage("review")
	if review.Agent == nil {
		t.Fatalf("review %+v, want an agent stage", review)
	}
	r := review.Agent
	if r.Role != "reviewer" || r.RoleOverride || !slices.Equal(r.Permissions, []contract.Permission{contract.PermissionRo}) ||
		r.Workspace.One == nil || *r.Workspace.One != contract.WorkspaceKindRoMain || r.Workspace.Zero != nil || r.Workspace.Many != nil ||
		r.Image != "agent" || review.Capacity != "agent" || r.ResultSchema != "faro/result.review.v3" ||
		!slices.Equal(review.InputFrom, []contract.Key{"implement"}) || len(r.ProtectOutputsOf) != 0 {
		t.Fatalf("review %+v agent %+v, want a read-only reviewer over implement's output", review, *r)
	}
	result, ok := dev.Graph.Result("review")
	keys := slices.Clone(result.RoutingKeys)
	slices.Sort(keys)
	if !ok || !slices.Equal(keys, []contract.StageOutcome{"approve", "blocked", "changes", "redesign"}) || !result.Question {
		t.Fatalf("review result %+v, want statuses approve, changes, redesign and blocked with the envelope question", result)
	}
	var schema struct {
		Properties struct {
			Findings struct {
				Items struct {
					Required []string `json:"required"`
				} `json:"items"`
			} `json:"findings"`
		} `json:"properties"`
	}
	must(t, json.Unmarshal(shipped.AllSchemas(t)[reviewSchemaFile], &schema))
	if req := schema.Properties.Findings.Items.Required; !slices.Contains(req, "path") || !slices.Contains(req, "line") ||
		!slices.Contains(req, "severity") {
		t.Fatalf("a review finding requires %q, want a path, a line and a severity", req)
	}

	deliver, _ := dev.Graph.Stage("deliver")
	if deliver.Deliver == nil || deliver.Deliver.Target != "local-branch" || !slices.Equal(deliver.InputFrom, []contract.Key{"check"}) ||
		deliver.RepoLease == nil || deliver.RepoLease.From != contract.StageRepoLeaseFromTaskPrimary || deliver.Capacity != "light" {
		t.Fatalf("deliver %+v, want local-branch from the check, leasing the primary repo", deliver)
	}

	wantEdge(t, dev, "write_tests", contract.StageOutcomeDone, "stage implement")
	wantEdge(t, dev, "write_tests", contract.StageOutcomeBlocked, "gate decision")
	wantEdge(t, dev, "write_tests", "test_right", "stage implement")
	wantEdge(t, dev, "write_tests", "no_tests", "stage implement")
	wantEdge(t, dev, "implement", contract.StageOutcomeDone, "stage check")
	wantEdge(t, dev, "implement", contract.StageOutcomeBlocked, "gate decision")
	wantEdge(t, dev, "implement", "test_wrong", "stage write_tests")
	wantBound(t, dev, "implement", "test_wrong", 1, "end test_return_exhausted")
	for _, e := range dev.Decl.Edges {
		if want := e.From == "implement" && e.On == "test_wrong"; e.TestReturn != want {
			t.Errorf("edge %s.%s test_return %v, want %v: implement's test_wrong is the one test return", e.From, e.On, e.TestReturn, want)
		}
		handoff := (e.From == "implement" && e.On == contract.StageOutcomeProtectedEdit) ||
			(e.From == "integrate" && e.On == contract.StageOutcomeConflictProtected)
		if e.ProtectedReturn != handoff {
			t.Errorf("edge %s.%s protected_return %v, want %v: the two protected handoffs alone", e.From, e.On, e.ProtectedReturn, handoff)
		}
	}
	wantEdge(t, dev, "implement", contract.StageOutcomeProtectedEdit, "stage write_tests")
	wantBound(t, dev, "implement", contract.StageOutcomeProtectedEdit, 2, "gate failure")
	wantEdge(t, dev, "integrate", contract.StageOutcomeConflictProtected, "stage write_tests")
	wantBound(t, dev, "integrate", contract.StageOutcomeConflictProtected, 2, "gate failure")
	wantProtectedEditRules(t, dev, map[contract.Key][]string{"implement": {"done"}})
	wantTreePolicyAfter(t, dev, "write_tests", "done", contract.OutcomePrecondition{Stage: "implement", Outcome: contract.StageOutcomeProtectedEdit},
		contract.TreePolicyAny)
	wantEdge(t, dev, "check", contract.StageOutcomePassed, "stage review")
	wantEdge(t, dev, "check", contract.StageOutcomeFailed, "stage implement")
	wantBound(t, dev, "check", contract.StageOutcomeFailed, 2, "end check_exhausted")
	wantEdge(t, dev, "review", "approve", "stage deliver")
	wantEdge(t, dev, "review", "changes", "stage implement")
	wantBound(t, dev, "review", "changes", 2, "end review_exhausted")
	wantEdge(t, dev, "review", contract.StageOutcomeBlocked, "gate decision")
	integrate, _ := dev.Graph.Stage("integrate")
	if integrate.Kind != contract.StageKindIntegrate || integrate.Integrate == nil || len(integrate.Integrate.Params) != 0 ||
		integrate.Capacity != "light" || !slices.Equal(integrate.InputFrom, []contract.Key{"check", "merged_check"}) ||
		integrate.RepoLease == nil || integrate.RepoLease.From != contract.StageRepoLeaseFromTaskPrimary || integrate.RepoLease.RepoID != nil {
		t.Fatalf("integrate %+v, want a light landing of a passed check's commit, leasing the primary repo", integrate)
	}
	merged, _ := dev.Graph.Stage("merged_check")
	if merged.Kind != contract.StageKindCheck || merged.Check == nil || merged.Check.Image != "repo-toolchain" ||
		merged.Capacity != "check" || !slices.Equal(merged.InputFrom, []contract.Key{"integrate"}) || merged.RepoLease != nil {
		t.Fatalf("merged_check %+v, want a check of integrate's merged commit on the toolchain, with no lease", merged)
	}

	wantEdge(t, dev, "deliver", contract.StageOutcomeDelivered, "stage integrate")
	wantEdge(t, dev, "deliver", contract.StageOutcomeRejected, "gate failure")
	wantEdge(t, dev, "integrate", contract.StageOutcomeLanded, "end landed")
	wantEdge(t, dev, "integrate", contract.StageOutcomeSkipped, "end checked")
	wantEdge(t, dev, "integrate", contract.StageOutcomeConflict, "stage implement")
	wantBound(t, dev, "integrate", contract.StageOutcomeConflict, 2, "end conflict_exhausted")
	wantEdge(t, dev, "integrate", contract.StageOutcomeUnchecked, "stage merged_check")
	if _, _, bounded := dev.Graph.Bound("integrate", contract.StageOutcomeUnchecked); bounded {
		t.Error("integrate's unchecked edge is bounded, want unbounded in dev.repo v19 (outside pushes never exhaust a task)")
	}
	if _, ok := dev.Graph.Next("integrate", contract.StageOutcomeFailed); ok {
		t.Error("integrate routes failed: it runs no check, so it has no failed outcome")
	}
	wantEdge(t, dev, "merged_check", contract.StageOutcomePassed, "stage integrate")
	wantEdge(t, dev, "merged_check", contract.StageOutcomeFailed, "stage implement")
	wantBound(t, dev, "merged_check", contract.StageOutcomeFailed, 1, "end integrate_failed")
	wantEdge(t, dev, "implement", "rerun", "stage integrate")
	if _, _, bounded := dev.Graph.Bound("implement", "rerun"); bounded {
		t.Error("implement's rerun edge is bounded, want it bounded only by merged_check's failed edge it answers")
	}
	wantEdge(t, dev, "implement", "recheck", "stage check")
	wantBound(t, dev, "implement", "recheck", 1, "end check_exhausted")
}
