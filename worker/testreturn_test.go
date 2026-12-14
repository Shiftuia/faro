package worker

// The protected test return's conversion rules (task 6162), one case each, on the shipped implement schema or a
// narrowed copy of it: the step10 suite keeps one end-to-end return through the writer, the container and the harvest.

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/gitx"
	"github.com/Shiftuia/faro/harvest"
)

const (
	returnTest   = "tests/fixture_test.go"
	returnReason = "The fixture test wants 2 but AC-1 says 1, so I corrected the test to want 1."
	returnDiff   = "diff --git a/tests/fixture_test.go b/tests/fixture_test.go\n-want 2\n+want 1\n"
)

// implementSchema is the shipped implement result schema, after edit changes its JSON when edit is set.
func implementSchema(t *testing.T, edit func(schema map[string]any)) string {
	t.Helper()
	raw, err := os.ReadFile("../config/work-types/schemas/result.implement.v6.json")
	if err != nil {
		t.Fatal(err)
	}
	if edit == nil {
		return string(raw)
	}
	var schema map[string]any
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatal(err)
	}
	edit(schema)
	if raw, err = json.Marshal(schema); err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// testWrongBranch is the schema's test_wrong object (its non-null branch).
func testWrongBranch(schema map[string]any) map[string]any {
	return schema["properties"].(map[string]any)["test_wrong"].(map[string]any)["anyOf"].([]any)[0].(map[string]any)
}

// returnJob is an implement job whose done and test_wrong outcomes return a protected test edit as test_wrong, as core
// resolves dev.repo's implement after write_tests, checked against schema.
func returnJob(schema string) contract.Job {
	changed, anyTree := contract.TreePolicyChanged, contract.TreePolicyAny
	returns := contract.StageOutcome("test_wrong")
	rules := contract.AgentSpecOutcomes{
		"done":       {Allowed: true, TreePolicy: &changed, ProtectedEdit: &returns, ForbiddenMembers: []string{"test_wrong"}},
		"test_wrong": {Allowed: true, TreePolicy: &anyTree, ProtectedEdit: &returns, RequiredMembers: []string{"test_wrong"}},
	}
	return contract.Job{Spec: contract.JobSpec{Agent: &contract.AgentSpec{
		Result:   contract.AgentSpecResult{ID: "faro/result.implement.v6", Schema: schema},
		Outcomes: rules,
	}}}
}

// implementResult is a valid implement result ending status, with member test_wrong set when testWrong is not nil.
func implementResult(status string, testWrong map[string]any) *contract.EventPayloadStageRunEndedResult {
	body := contract.EventPayloadStageRunEndedResultBody{
		"status": status, "title": "Fixture change", "summary": returnReason, "changes_md": returnReason,
		"checks": []any{}, "question": nil, "test_wrong": nil, "rerun": nil, "recheck": nil, "found": []any{},
	}
	if testWrong != nil {
		body["test_wrong"] = testWrong
	}
	return &contract.EventPayloadStageRunEndedResult{Schema: "faro/result.implement.v6", RoutingKey: contract.StageOutcome(status), Body: body}
}

// dropped is a harvest output that left paths out of its commit with diff, keeping changed.
func dropped(diff string, changed []string, paths ...string) *harvest.Output {
	return &harvest.Output{Dropped: &harvest.Dropped{Paths: paths, Diff: diff}, Changed: changed}
}

// returnedMember is the converted result's test_wrong tests and evidence, after requiring it to end on test_wrong.
func returnedMember(t *testing.T, got *contract.EventPayloadStageRunEndedResult, ok bool) ([]any, string) {
	t.Helper()
	if !ok || got == nil {
		t.Fatalf("protectedReturnOf = %v, %v; want a test_wrong return", got, ok)
	}
	if got.RoutingKey != "test_wrong" || got.Body["status"] != "test_wrong" {
		t.Fatalf("converted result routes %s with status %v, want test_wrong", got.RoutingKey, got.Body["status"])
	}
	member, _ := got.Body["test_wrong"].(map[string]any)
	tests, _ := member["tests"].([]any)
	evidence, _ := member["evidence"].(string)
	return tests, evidence
}

// testOf is the test field of the i-th disputed test.
func testOf(t *testing.T, tests []any, i int) string {
	t.Helper()
	if i >= len(tests) {
		t.Fatalf("%d disputed tests, want at least %d", len(tests), i+1)
	}
	s, _ := tests[i].(map[string]any)["test"].(string)
	return s
}

// A done run with code and a protected test edit becomes test_wrong: the test, the implementer's summary as its
// reason, and evidence saying the run ended done, which code it kept and the diff.
func TestADoneWithCodeAndATestEditBecomesATestWrongNamingTheKeptCode(t *testing.T) {
	res := implementResult("done", nil)
	got, ok := protectedReturnOf(returnJob(implementSchema(t, nil)), res, dropped(returnDiff, []string{"src/code.go"}, returnTest))
	tests, evidence := returnedMember(t, got, ok)
	if len(tests) != 1 || testOf(t, tests, 0) != returnTest {
		t.Errorf("disputed tests %v, want %s alone", tests, returnTest)
	}
	if reason, _ := tests[0].(map[string]any)["reason"].(string); !strings.Contains(reason, returnReason) {
		t.Errorf("reason %q lacks the implementer's summary", reason)
	}
	for _, part := range []string{"ended done", "src/code.go", "-want 2", "+want 1"} {
		if !strings.Contains(evidence, part) {
			t.Errorf("evidence %q lacks %q", evidence, part)
		}
	}
	if res.RoutingKey != "done" || res.Body["status"] != "done" {
		t.Errorf("the run's own result changed to %s/%v, want it left done", res.RoutingKey, res.Body["status"])
	}
}

// A run whose only change is the protected test still returns it: no code is named as kept.
func TestAProtectedTestEditAloneBecomesATestWrong(t *testing.T) {
	got, ok := protectedReturnOf(returnJob(implementSchema(t, nil)), implementResult("done", nil), dropped(returnDiff, nil, returnTest))
	tests, evidence := returnedMember(t, got, ok)
	if testOf(t, tests, 0) != returnTest || !strings.Contains(evidence, "+want 1") {
		t.Errorf("tests %v and evidence %q, want %s and its diff", tests, evidence, returnTest)
	}
	if strings.Contains(evidence, "stays in the run's output") {
		t.Errorf("evidence %q names kept code for a run that changed none", evidence)
	}
}

// A run that ended test_wrong itself but left its fix of the test keeps its own tests and evidence, the diff added.
func TestATestWrongWithItsOwnTestFixKeepsItsTestsAndEvidence(t *testing.T) {
	own := map[string]any{
		"tests":    []any{map[string]any{"test": returnTest + " TestFixture", "reason": "It wants 2; AC-1 says 1."}},
		"evidence": "fixture_test.go:1: want 2",
	}
	got, ok := protectedReturnOf(returnJob(implementSchema(t, nil)), implementResult("test_wrong", own),
		dropped(returnDiff, []string{"src/code.go"}, returnTest))
	tests, evidence := returnedMember(t, got, ok)
	if testOf(t, tests, 0) != returnTest+" TestFixture" {
		t.Errorf("disputed tests %v, want the implementer's own first", tests)
	}
	if !strings.HasPrefix(evidence, "fixture_test.go:1: want 2") || !strings.Contains(evidence, "+want 1") {
		t.Errorf("evidence %q, want the implementer's own followed by the protected diff", evidence)
	}
	if strings.Contains(evidence, "The run ended") {
		t.Errorf("evidence %q says the run ended elsewhere, but it ended test_wrong", evidence)
	}
}

// A diff longer than the schema's evidence bound is cut to it, and the result still fits the shipped schema.
func TestALongProtectedDiffIsCutToTheSchemasEvidenceBound(t *testing.T) {
	diff := strings.Repeat("+case want 1\n", 6000)
	got, ok := protectedReturnOf(returnJob(implementSchema(t, nil)), implementResult("done", nil), dropped(diff, []string{"src/code.go"}, returnTest))
	tests, evidence := returnedMember(t, got, ok)
	if n := utf8.RuneCountInString(evidence); n != 32000 {
		t.Errorf("evidence of %d characters, want cut to the schema's 32000", n)
	}
	if testOf(t, tests, 0) != returnTest {
		t.Errorf("disputed tests %v, want %s", tests, returnTest)
	}
}

// The bounds are the job's schema's: with at most two tests of 40 characters, reasons of 60 and evidence of 300,
// three long test paths return as two tests within them.
func TestTheConvertedReturnFitsTheJobsSchemaBounds(t *testing.T) {
	schema := implementSchema(t, func(schema map[string]any) {
		props := testWrongBranch(schema)["properties"].(map[string]any)
		tests := props["tests"].(map[string]any)
		tests["maxItems"] = 2
		item := tests["items"].(map[string]any)["properties"].(map[string]any)
		item["test"].(map[string]any)["maxLength"] = 40
		item["reason"].(map[string]any)["maxLength"] = 60
		props["evidence"].(map[string]any)["maxLength"] = 300
	})
	const dir = "tests/a_directory_name_long_enough_to_be_clipped/"
	out := dropped(strings.Repeat(returnDiff, 20), []string{"src/code.go"}, dir+"one_test.go", dir+"three_test.go", dir+"two_test.go")
	got, ok := protectedReturnOf(returnJob(schema), implementResult("done", nil), out)
	tests, evidence := returnedMember(t, got, ok)
	if len(tests) != 2 {
		t.Errorf("%d disputed tests, want the schema's 2", len(tests))
	}
	for _, e := range tests {
		m := e.(map[string]any)
		if n := utf8.RuneCountInString(m["test"].(string)); n > 40 {
			t.Errorf("test %q of %d characters, want at most 40", m["test"], n)
		}
		if n := utf8.RuneCountInString(m["reason"].(string)); n > 60 {
			t.Errorf("reason %q of %d characters, want at most 60", m["reason"], n)
		}
	}
	if n := utf8.RuneCountInString(evidence); n > 300 {
		t.Errorf("evidence of %d characters, want at most 300", n)
	}
}

// A schema whose test_wrong holds one test, reason and evidence (implement before dev.repo v7) carries no converted
// return, so the harvest refuses the edit instead; so does a rule that returns nothing.
func TestNoReturnWhereTheSchemaOrRuleCannotCarryIt(t *testing.T) {
	out := dropped(returnDiff, []string{"src/code.go"}, returnTest)
	if got, ok := protectedReturnOf(returnJob(singleTestSchema(t)), implementResult("done", nil), out); ok {
		t.Errorf("protectedReturnOf on a one-test schema = %v, true; want no return", got)
	}
	job := returnJob(implementSchema(t, nil))
	done := job.Spec.Agent.Outcomes["done"]
	done.ProtectedEdit = nil
	job.Spec.Agent.Outcomes["done"] = done
	if got, ok := protectedReturnOf(job, implementResult("done", nil), out); ok {
		t.Errorf("protectedReturnOf under a rule without protected_edit = %v, true; want no return", got)
	}
}

// singleTestSchema is implement's schema before dev.repo v7: its test_wrong holds one test, reason and evidence.
func singleTestSchema(t *testing.T) string {
	t.Helper()
	return implementSchema(t, func(schema map[string]any) {
		member := testWrongBranch(schema)
		props := member["properties"].(map[string]any)
		item := props["tests"].(map[string]any)["items"].(map[string]any)["properties"].(map[string]any)
		member["required"] = []any{"test", "reason", "evidence"}
		member["properties"] = map[string]any{"test": item["test"], "reason": item["reason"], "evidence": props["evidence"]}
	})
}

// testClone is an empty repository on main and a runner of git in it, hooks off (gitx drops global config).
func testClone(t *testing.T) (string, func(args ...string) string) {
	t.Helper()
	clone := filepath.Join(t.TempDir(), "clone")
	if err := os.Mkdir(clone, 0o755); err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) string {
		t.Helper()
		out, err := gitx.Run(context.Background(), gitx.Options{Timeout: time.Minute, Env: []string{
			"GIT_AUTHOR_NAME=Faro", "GIT_AUTHOR_EMAIL=faro@example.invalid",
			"GIT_COMMITTER_NAME=Faro", "GIT_COMMITTER_EMAIL=faro@example.invalid",
		}}, clone, append([]string{"-c", "core.hooksPath=/dev/null"}, args...)...)
		if err != nil {
			t.Fatalf("git %q: %v", args, err)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q", "-b", "main")
	return clone, git
}

// baseClone is a testClone holding one base commit of src/code.go.
func baseClone(t *testing.T) (string, func(args ...string) string) {
	t.Helper()
	clone, git := testClone(t)
	writeTree(t, clone, map[string]string{"src/code.go": "package main\n"})
	git("add", "-A")
	git("commit", "-q", "-m", "base")
	return clone, git
}

// A protected test edit the job's schema cannot return is the refusal it was before: the run's end names the edit
// permission_violation(protected), nothing becomes its result, and the out ref the harvest recorded goes.
func TestAProtectedEditNoReturnCanCarryIsRefusedAndItsOutRefGoes(t *testing.T) {
	ctx := context.Background()
	clone, git := baseClone(t)
	runDir := t.TempDir()
	const run = contract.UUID("0193a1b2-c3d4-7e5f-8a9b-0000000000f1")
	ref := "refs/faro/out/0193a1b2c3d47e5f8a9b0000000000f1"
	git("update-ref", ref, git("rev-parse", "HEAD"))

	job := returnJob(singleTestSchema(t))
	job.StageRunID, job.Paths.RunDir = run, contract.AbsPath(runDir)
	job.Dev = &contract.DevSpec{}
	job.Repos = []contract.JobReposElem{{RepoID: "fixture", ClonePath: contract.AbsPath(clone)}}
	pending := &pendingHarvest{result: implementResult("done", nil)}
	w := &Worker{deps: Dependencies{GitTimeout: time.Minute}}
	if err := w.finishDropped(ctx, job, pending, dropped(returnDiff, []string{"src/code.go"}, returnTest)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(runDir, resultFile)); !os.IsNotExist(err) {
		t.Errorf("a refused edit wrote %s: %v", resultFile, err)
	}
	raw, err := os.ReadFile(filepath.Join(runDir, exitFile))
	if err != nil {
		t.Fatal(err)
	}
	var exit exitRecord
	if err := json.Unmarshal(raw, &exit); err != nil {
		t.Fatal(err)
	}
	f := exit.Failure
	if f == nil || f.Class != contract.FailureClassPermissionViolation || len(f.ValidatorErrors) != 1 ||
		f.ValidatorErrors[0].Path != returnTest || f.ValidatorErrors[0].Keyword != "protected" {
		t.Errorf("the run's end failure %+v, want permission_violation with one protected error naming %s", f, returnTest)
	}
	if got := git("for-each-ref", "--format=%(refname)", "refs/faro/out/"); got != "" {
		t.Errorf("the refused run's out ref is still there: %s", got)
	}
}

// A decision outcome needs the agent's question and every other outcome refuses one: the worker refuses a blocked
// result without its question as /question required before any harvest, and the same for a done carrying one.
func TestADecisionOutcomeNeedsItsQuestion(t *testing.T) {
	job := returnJob(implementSchema(t, nil))
	job.Spec.Agent.Result.DecisionKeys = []contract.StageOutcome{"blocked"}
	question := map[string]any{"text": "Which default?", "options": []any{map[string]any{"id": "a", "label": "A"}}, "default_option": "a"}
	for _, tc := range []struct {
		name     string
		status   string
		question any
		refused  bool
	}{
		{"blocked without a question", "blocked", nil, true},
		{"blocked with its question", "blocked", question, false},
		{"done carrying a question", "done", question, true},
		{"done without one", "done", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := implementResult(tc.status, nil)
			res.Body["question"] = tc.question
			got := schemaViolations(job, *res)
			want := []contract.EventPayloadStageRunEndedFailureValidatorErrorsElem{{Path: "/question", Keyword: "required"}}
			if tc.refused && (len(got) != 1 || got[0] != want[0]) {
				t.Errorf("violations %+v, want %+v", got, want)
			}
			if !tc.refused && len(got) != 0 {
				t.Errorf("violations %+v, want none", got)
			}
		})
	}
}

// cleanScanner finds no secret anywhere.
type cleanScanner struct{}

func (cleanScanner) Scan(context.Context, string, contract.GitSHA, contract.GitSHA, string) ([]contract.SecretFinding, error) {
	return nil, nil
}

// answeringRunner is a CLI process that ends once with result, its terminal event seen and no session to repair.
type answeringRunner struct {
	result *contract.EventPayloadStageRunEndedResult
}

func (r answeringRunner) Run(context.Context, Invocation) (InvocationResult, error) {
	return InvocationResult{TerminalEvent: true, Result: r.result}, nil
}

// endRun runs result through the worker the way Exec does for an rw-main job: turns settles it, and finishHarvest
// harvests what turns holds pending only afterwards. It returns the run's exit record, whose result.json it asserts
// is written only when want is true. The job's workspace is the files tree, its clone the base commit of baseClone.
func endRun(t *testing.T, job contract.Job, files map[string]string, result *contract.EventPayloadStageRunEndedResult, wantResult bool) (exit exitRecord, git func(args ...string) string, before string) {
	t.Helper()
	ctx := context.Background()
	clone, git := baseClone(t)
	runDir, workspace := t.TempDir(), t.TempDir()
	writeTree(t, workspace, files)
	before = git("count-objects", "-v")
	base := contract.GitSHA(git("rev-parse", "HEAD"))
	job.StageRunID, job.Paths.RunDir, job.Paths.Workspace = "0193a1b2-c3d4-7e5f-8a9b-0000000000f2", contract.AbsPath(runDir), contract.AbsPath(workspace)
	job.Timeouts.WallS = 60
	if err := os.WriteFile(filepath.Join(runDir, mainFile), []byte(base), 0o600); err != nil {
		t.Fatal(err)
	}
	job.Dev = &contract.DevSpec{Base: &base, Harvest: contract.HarvestSpec{
		Author:          contract.GitIdentity{Name: "Faro", Email: "faro@example.invalid"},
		MaxChangedFiles: 100, MaxChangedBytes: 1 << 20, MaxFileBytes: 1 << 20}}
	job.Repos = []contract.JobReposElem{{RepoID: "fixture", ClonePath: contract.AbsPath(clone)}}
	w := &Worker{deps: Dependencies{GitTimeout: time.Minute, SecretScanner: cleanScanner{},
		Now: func() time.Time { return time.Unix(1_800_000_000, 0) }}}

	pending, err := w.turns(ctx, answeringRunner{result}, Invocation{Job: job},
		contract.Invocation{N: 1, Kind: contract.InvocationKindInitial})
	if err == nil && pending != nil {
		err = w.finishHarvest(ctx, job, pending)
	}
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(runDir, resultFile)); wantResult == os.IsNotExist(err) {
		t.Errorf("result.json written: %v, want %v", !os.IsNotExist(err), wantResult)
	}
	raw, err := os.ReadFile(filepath.Join(runDir, exitFile))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &exit); err != nil {
		t.Fatal(err)
	}
	return exit, git, before
}

// blockedJob is returnJob whose blocked outcome is a decision that may change the tree.
func blockedJob(t *testing.T) contract.Job {
	t.Helper()
	job := returnJob(implementSchema(t, nil))
	job.Spec.Agent.Result.DecisionKeys = []contract.StageOutcome{"blocked"}
	job.Spec.Agent.Outcomes["blocked"] = contract.AgentOutcome{Allowed: true, TreePolicy: job.Spec.Agent.Outcomes["done"].TreePolicy}
	return job
}

var blockedEdit = map[string]string{"src/code.go": "package main // changed\n"}

// A blocked result without its question, from a run that changed its tree, ends invalid_output before any harvest:
// the clone gains no object and no out ref, and the run writes no result.
func TestABlockedResultWithoutAQuestionIsNeverHarvested(t *testing.T) {
	exit, git, before := endRun(t, blockedJob(t), blockedEdit, implementResult("blocked", nil), false)
	if f := exit.Failure; f == nil || f.Class != contract.FailureClassInvalidOutput || len(f.ValidatorErrors) != 1 ||
		f.ValidatorErrors[0].Path != "/question" || f.ValidatorErrors[0].Keyword != "required" {
		t.Errorf("the run's end failure %+v, want invalid_output naming /question required", f)
	}
	if got := git("count-objects", "-v"); got != before {
		t.Errorf("the clone holds %q, was %q: the blocked tree was harvested", got, before)
	}
	if got := git("for-each-ref", "--format=%(refname)", "refs/faro/out/"); got != "" {
		t.Errorf("the refused run left its out ref %s", got)
	}
}

// The same edit with its question is harvested: the fixture's limits and author admit it, so the refusal above is the
// missing question's and not a harvest that failed first.
func TestABlockedResultWithItsQuestionIsHarvested(t *testing.T) {
	result := implementResult("blocked", nil)
	result.Body["question"] = map[string]any{"text": "Which way?", "default_option": "a",
		"options": []any{map[string]any{"id": "a", "label": "A"}}}
	exit, git, _ := endRun(t, blockedJob(t), blockedEdit, result, true)
	if exit.Failure != nil {
		t.Errorf("the run's end failure %+v, want none", exit.Failure)
	}
	if got := git("for-each-ref", "--format=%(refname)", "refs/faro/out/"); got == "" {
		t.Error("the blocked run with its question left no out ref")
	}
}

// A done result that leaves the tree as checked out ends harvest_refused naming no_change: the reason the ladder's
// retry shows the agent comes from the worker's own end, never from the harvest alone.
func TestAnUnchangedDoneEndsHarvestRefusedNamingNoChange(t *testing.T) {
	exit, git, _ := endRun(t, returnJob(implementSchema(t, nil)), map[string]string{"src/code.go": "package main\n"}, implementResult("done", nil), false)
	if f := exit.Failure; f == nil || f.Class != contract.FailureClassHarvestRefused || len(f.ValidatorErrors) != 1 ||
		f.ValidatorErrors[0].Keyword != "no_change" {
		t.Errorf("the run's end failure %+v, want harvest_refused with one no_change error", f)
	}
	if got := git("for-each-ref", "--format=%(refname)", "refs/faro/out/"); got != "" {
		t.Errorf("the refused run left its out ref %s", got)
	}
}

// The live defect of task 5623: an implementer that holds 20 tests wrong names them all in one test_wrong, together
// far past the 500 characters one test name may take; the worker accepts that result.
func TestTwentyWrongTestsFitOneReturn(t *testing.T) {
	tests := make([]any, 0, 20)
	for i := 1; i <= 20; i++ {
		name := returnTest + " TestFixture/case_" + strings.Repeat("contradicts_ac_1_", 5) + string(rune('a'+i))
		tests = append(tests, map[string]any{"test": name, "reason": "It wants 2; AC-1 says 1."})
	}
	res := implementResult("test_wrong", map[string]any{"tests": tests, "evidence": "fixture_test.go:1: want 2"})
	if got := schemaViolations(returnJob(implementSchema(t, nil)), *res); len(got) != 0 {
		t.Errorf("violations %+v, want none", got)
	}
}
