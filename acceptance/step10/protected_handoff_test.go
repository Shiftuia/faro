package step10_test

// The protected handoff through the container worker and its harvest on local Git (task 20166; live #15562, whose
// implementer needed a contract change, and #14659, doccheck.toml): when the rule of the outcome an implementer ends
// on returns protected edits (dev.repo v12's done), its edit of a path the repo contract protects is no
// permission_violation. The harvest leaves every such edit out of the implementer's commit, the run succeeds on
// protected_edit with a faro/result.protected-edit.v1 result whose diff is the evidence, and the declaration routes it
// to write_tests, which makes or refuses the change; implement then continues from the author's tree. The implementer
// never lands a protected change itself. Under a rule that returns none (dev.repo v8's) the edit is still refused.

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// implementerReason is the scripted implementer's own account of its protected edit, in its summary and changes_md.
const implementerReason = "AC-1 needs the new enum value, so I added it to the contract."

// protectedContract is the fixture's contract file, under the repo contract's protected entry "contracts".
const protectedContract = "contracts/api.json"

// The contract as main has it and as the implementer (then the test author) changes it.
const (
	contractV1 = "{\"version\": 1}\n"
	contractV2 = "{\"version\": 2}\n"
)

// contractFixture is a fixture repo whose contract protects "contracts" and an anchored docs entry and whose main holds
// protectedContract, with the run fixture whose fake Podman PATH reaches the host's git.
func contractFixture(t *testing.T) (runFixture, contract.ConfigReposElem) {
	t.Helper()
	gitPath := lookGit(t)
	repo := devRepo(t, map[string]string{
		"faro-contract.toml": devContract(devTable("build", `["contracts", "docs/"]`, "1024")),
		protectedContract:    contractV1,
		"docs/guide.md":      "guide\n",
		"src/main.go":        "package main\n",
	}, nil)
	f := preparedRun(t)
	withGit(t, f, gitPath)
	return f, repo
}

// doneWithReason is a done result whose summary and changes_md give implementerReason.
func doneWithReason() map[string]any {
	return map[string]any{"status": "done", "summary": implementerReason, "changes_md": implementerReason}
}

// codeAndContract is the implementer's work: its code beside its edit of the protected contract.
func codeAndContract(code string) func(t *testing.T, ws string) {
	return editFiles(map[string]string{"src/code.go": code, protectedContract: contractV2})
}

// handedEdit requires run to have succeeded on protected_edit with faro's protected-edit result and no gate open, its
// output its code alone on from, and the next run's job, handed, to take that result as its input: the edit's path,
// its diff and the implementer's own result. It returns the result as handed.
func handedEdit(t *testing.T, out returnOutcome, repo contract.ConfigReposElem, run, handed contract.StageRunRecord,
	from contract.GitSHA) contract.ProtectedEditResult {
	t.Helper()
	if run.State != contract.StageRunStateSucceeded || run.RoutingKey == nil || *run.RoutingKey != contract.StageOutcomeProtectedEdit {
		t.Fatalf("implement %s(%s) on %v, want succeeded on protected_edit", run.State, optional(run.FailureClass), run.RoutingKey)
	}
	if run.ResultSchema == nil || *run.ResultSchema != contract.OutputContractFaroResultProtectedEditV1 {
		t.Fatalf("implement result schema %v, want %s", run.ResultSchema, contract.OutputContractFaroResultProtectedEditV1)
	}
	if run.Output == nil {
		t.Fatal("the handed run recorded no output, want its code recorded without the protected edit")
	}
	equal(t, "the implementer's commit's paths", changedPaths(t, repo.Path, string(from), string(run.Output.Commit)), "src/code.go")
	in := out.jobs[handed.ID].Spec.Agent.Inputs.StageResult
	if in == nil || in.StageRunID != run.ID || in.Stage != "implement" || in.RoutingKey != contract.StageOutcomeProtectedEdit ||
		in.Schema != contract.OutputContractFaroResultProtectedEditV1 {
		t.Fatalf("%s input %+v, want implement run %s's protected_edit", handed.Stage, in, run.ID)
	}
	raw, err := json.Marshal(in.Body)
	must(t, err)
	var res contract.ProtectedEditResult
	must(t, json.Unmarshal(raw, &res))
	if res.Status != contract.ProtectedEditStatusProtectedEdit || res.Outcome != contract.StageOutcomeDone || res.Truncated {
		t.Errorf("handed result status %s outcome %s truncated %v, want protected_edit from done, whole", res.Status, res.Outcome,
			res.Truncated)
	}
	if len(res.Paths) != 1 || res.Paths[0] != protectedContract {
		t.Errorf("handed paths %q, want %s alone", res.Paths, protectedContract)
	}
	for _, line := range []string{protectedContract, "-{\"version\": 1}", "+{\"version\": 2}"} {
		if !strings.Contains(res.Diff, line) {
			t.Errorf("handed diff %q lacks %q", res.Diff, line)
		}
	}
	if summary, _ := res.Result["summary"].(string); summary != implementerReason {
		t.Errorf("handed result's own summary %q, want the implementer's %q", summary, implementerReason)
	}
	for _, g := range out.detail.Gates {
		t.Errorf("gate %s (%s) opened, want none: the handoff is its edge's first", g.ID, g.Kind)
	}
	return res
}

// The live case: the implementer writes its code, edits the protected contract the criteria need and ends done. The
// run succeeds on protected_edit: its output records the code alone, and write_tests, the stage dev.repo v12 routes
// protected_edit to, finds the code beside the contract as main has it, with the diff and the implementer's reason as
// its input. It applies the change and ends done; implement continues from its tree unchanged (an empty commit), and
// the check passes on the contract as the test author changed it.
func TestAnImplementersProtectedEditGoesToTheTestAuthorWhoAppliesIt(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := contractFixture(t)
		out := runReturnFlow(t, f, v9Flow(t, repo, []agentStep{
			{"write_tests", editFiles(map[string]string{fixtureTest: "want 1\n"}), nil},
			{"implement", codeAndContract("package main // 1\n"), doneWithReason()},
			{"write_tests", editFiles(map[string]string{protectedContract: contractV2}), nil},
			{"implement", unchanged, nil},
		}))
		runs := wantStages(t, out.detail, "write_tests", "implement", "write_tests", "implement", "check")
		tests, impl, author, again := runs[0], runs[1], runs[2], runs[3]
		if rule := out.jobs[impl.ID].Spec.Agent.Outcomes["done"]; rule.ProtectedEdit == nil ||
			*rule.ProtectedEdit != contract.StageOutcomeProtectedEdit {
			t.Fatalf("implement job rule for done %+v, want its protected edits returned as protected_edit", rule)
		}
		if tests.Output == nil {
			t.Fatal("the tests recorded no output")
		}
		handedEdit(t, out, repo, impl, author, tests.Output.Commit)
		equal(t, "the author's checkout", out.jobs[author.ID].Repos[0].Checkout.Commit, impl.Output.Commit)
		equal(t, "the implementer's code in the author's checkout", out.found[author.ID]["src/code.go"], "package main // 1\n")
		equal(t, "the contract in the author's checkout", out.found[author.ID][protectedContract], contractV1)
		if author.State != contract.StageRunStateSucceeded || author.Output == nil {
			t.Fatalf("the author %s(%s) with output %v, want its change recorded", author.State, optional(author.FailureClass), author.Output)
		}
		equal(t, "the author's change", changedPaths(t, repo.Path, string(impl.Output.Commit), string(author.Output.Commit)),
			protectedContract)
		equal(t, "the contract implement continues on", out.found[again.ID][protectedContract], contractV2)
		equal(t, "the code implement continues on", out.found[again.ID]["src/code.go"], "package main // 1\n")
		wantChecked(t, out, runs[4], again.ID, wantEmptyCommit(t, repo, again, author.Output.Commit))
	})
}

// The test author may refuse the handed edit: it changes nothing and ends done, giving its reason, and implement runs
// again on its own recorded code, the contract as main has it, the author's result its input; its unchanged done is an
// empty commit the check passes.
func TestTheTestAuthorMayRefuseAHandedProtectedEdit(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := contractFixture(t)
		refusal := map[string]any{"summary": "The contract stays: AC-1 holds with the existing version field."}
		out := runReturnFlow(t, f, v9Flow(t, repo, []agentStep{
			{"write_tests", editFiles(map[string]string{fixtureTest: "want 1\n"}), nil},
			{"implement", codeAndContract("package main // 2\n"), doneWithReason()},
			{"write_tests", unchanged, refusal},
			{"implement", unchanged, nil},
		}))
		runs := wantStages(t, out.detail, "write_tests", "implement", "write_tests", "implement", "check")
		impl, author, again := runs[1], runs[2], runs[3]
		handedEdit(t, out, repo, impl, author, runs[0].Output.Commit)
		if author.State != contract.StageRunStateSucceeded || author.RoutingKey == nil || *author.RoutingKey != contract.StageOutcomeDone ||
			author.Output != nil {
			t.Fatalf("the refusing author %s(%s) on %v with output %v, want succeeded on done recording nothing", author.State,
				optional(author.FailureClass), author.RoutingKey, author.Output)
		}
		in := out.jobs[again.ID].Spec.Agent.Inputs.StageResult
		if in == nil || in.StageRunID != author.ID {
			t.Fatalf("implement's input %+v, want the refusing author's result", in)
		}
		equal(t, "implement's checkout", out.jobs[again.ID].Repos[0].Checkout.Commit, impl.Output.Commit)
		equal(t, "the contract implement continues on", out.found[again.ID][protectedContract], contractV1)
		wantChecked(t, out, runs[4], again.ID, wantEmptyCommit(t, repo, again, impl.Output.Commit))
	})
}

// The handoff edge is bounded twice: an implementer that edits the protected contract a third time, its author having
// refused twice, still succeeds on protected_edit, and the bound's failure gate opens on that run instead of a third
// handoff; nothing protected was recorded.
func TestAThirdProtectedEditOpensTheFailureGate(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := contractFixture(t)
		out := runReturnFlow(t, f, v9Flow(t, repo, []agentStep{
			{"write_tests", editFiles(map[string]string{fixtureTest: "want 1\n"}), nil},
			{"implement", codeAndContract("package main // 3\n"), doneWithReason()},
			{"write_tests", unchanged, nil},
			{"implement", codeAndContract("package main // 4\n"), doneWithReason()},
			{"write_tests", unchanged, nil},
			{"implement", codeAndContract("package main // 5\n"), doneWithReason()},
		}))
		runs := wantStages(t, out.detail, "write_tests", "implement", "write_tests", "implement", "write_tests", "implement")
		third := runs[5]
		if third.State != contract.StageRunStateSucceeded || third.RoutingKey == nil ||
			*third.RoutingKey != contract.StageOutcomeProtectedEdit {
			t.Fatalf("the third implement %s(%s) on %v, want succeeded on protected_edit", third.State,
				optional(third.FailureClass), third.RoutingKey)
		}
		if len(out.detail.Gates) != 1 {
			t.Fatalf("gates %+v, want the bound's one failure gate", out.detail.Gates)
		}
		g := out.detail.Gates[0]
		if g.Kind != contract.GateKindFailure || g.State != contract.GateStateOpen || g.StageRunID == nil ||
			*g.StageRunID != third.ID || g.Context.Source != contract.ContextSourceEdgeBound {
			t.Fatalf("gate %+v, want an open edge_bound failure gate on run %s", g, third.ID)
		}
		for _, r := range runs[1:] {
			if r.Stage == "implement" && r.Output != nil {
				equal(t, "the contract in "+string(r.ID)+"'s output", git(t, string(repo.Path), "show",
					string(r.Output.Commit)+":"+protectedContract), strings.TrimSpace(contractV1))
			}
		}
	})
}

// A protected diff past the result's bound is cut, not refused: the handed result's diff holds its first 16384
// characters, starting at the diff's header, and says so with truncated; the run still succeeds on protected_edit.
func TestAnOversizedProtectedDiffIsCutAndMarked(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := contractFixture(t)
		big := "{\"enum\": [\"" + strings.Repeat("x", 20000) + "\"]}\n"
		out := runReturnFlow(t, f, v9Flow(t, repo, []agentStep{
			{"write_tests", editFiles(map[string]string{fixtureTest: "want 1\n"}), nil},
			{"implement", editFiles(map[string]string{"src/code.go": "package main // 6\n", protectedContract: big}), doneWithReason()},
			{"write_tests", unchanged, nil},
			{"implement", unchanged, nil},
		}))
		runs := wantStages(t, out.detail, "write_tests", "implement", "write_tests", "implement", "check")
		impl := runs[1]
		if impl.State != contract.StageRunStateSucceeded || impl.RoutingKey == nil || *impl.RoutingKey != contract.StageOutcomeProtectedEdit {
			t.Fatalf("implement %s(%s) on %v, want succeeded on protected_edit", impl.State, optional(impl.FailureClass), impl.RoutingKey)
		}
		raw, err := json.Marshal(out.jobs[runs[2].ID].Spec.Agent.Inputs.StageResult.Body)
		must(t, err)
		var res contract.ProtectedEditResult
		must(t, json.Unmarshal(raw, &res))
		if !res.Truncated || len([]rune(res.Diff)) != 16384 || !strings.HasPrefix(res.Diff, "diff --git") {
			t.Fatalf("handed diff of %d characters (truncated %v, starting %q), want its first 16384, marked truncated",
				len([]rune(res.Diff)), res.Truncated, res.Diff[:min(len(res.Diff), 20)])
		}
	})
}

// A protected path stays the implementer's violation where its outcome's rule returns no protected edit (dev.repo v8
// as frozen, whose protected test return is retired): a contract edit beside an edit of the protected test fails
// permission_violation naming the contract, records nothing and never reaches the test author; the ladder's one retry
// (task 8796) reads the contract's path in its job, and the same edit again opens the gate. acceptance/harvest pins
// the contract edited alone.
func TestAnImplementersProtectedContractEditIsStillRefused(t *testing.T) {
	t.Parallel()
	files := map[string]string{"src/code.go": "package main // 11\n", protectedContract: contractV2, fixtureTest: "want 1\n"}
	withAdapter(t, func(t *testing.T) {
		f, repo := contractFixture(t)
		out := runReturnFlow(t, f, returnFlow{repo: repo, steps: []agentStep{
			{"write_tests", editFiles(map[string]string{fixtureTest: "want 2\n"}), nil},
			{"implement", editFiles(files), doneWithReason()},
			{"implement", editFiles(files), doneWithReason()},
		}})
		runs := wantStages(t, out.detail, "write_tests", "implement", "implement")
		impl := runs[1]
		if impl.State != contract.StageRunStateFailed ||
			optional(impl.FailureClass) != string(contract.FailureClassPermissionViolation) || impl.Output != nil {
			t.Fatalf("implement %s(%s) with output %v, want failed(permission_violation) with none", impl.State,
				optional(impl.FailureClass), impl.Output)
		}
		failure := runFailure(t, out, impl)
		if len(failure.ValidatorErrors) != 1 || failure.ValidatorErrors[0].Path != protectedContract ||
			failure.ValidatorErrors[0].Keyword != "protected" {
			t.Errorf("the run's end failure %+v, want one protected error naming %s", failure, protectedContract)
		}
		if got := refIn(t, repo.Path, outRefOf(impl.ID)); got != "" {
			t.Errorf("the refused harvest left its out ref at %s", got)
		}
		wantRetriedRefusal(t, out, repo, runs[1], runs[2], contract.FailureClassPermissionViolation,
			protectedContract, "protected")
	})
}
