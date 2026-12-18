package worker

// The protected handoff's conversion rules (task 20166), one case each, on the shipped implement schema: the step10
// suite keeps one end-to-end handoff through the writer, the container and the harvest.

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
	"github.com/Shiftuia/faro/gitx"
	"github.com/Shiftuia/faro/harvest"
)

const (
	returnTest   = "contracts/api.json"
	returnReason = "AC-1 needs the new enum value, so I added it to the contract."
	returnDiff   = "diff --git a/contracts/api.json b/contracts/api.json\n-{\"version\": 1}\n+{\"version\": 2}\n"
)

// implementSchema is the shipped implement result schema.
func implementSchema(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile("../config/work-types/schemas/result.implement.v6.json")
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// returnJob is an implement job whose done outcome returns its protected edits as protected_edit, as core resolves
// dev.repo's implement.
func returnJob(schema string) contract.Job {
	changed := contract.TreePolicyChanged
	returns := contract.StageOutcomeProtectedEdit
	rules := contract.AgentSpecOutcomes{
		"done": {Allowed: true, TreePolicy: &changed, ProtectedEdit: &returns, ForbiddenMembers: []string{"test_wrong"}},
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
	return &harvest.Output{ProtectedEdits: &harvest.ProtectedEdits{Paths: paths, Diff: diff}, Changed: changed}
}

// handed is the protected-edit result of a done run that dropped the edits of paths with diff, after requiring one.
func handed(t *testing.T, res *contract.EventPayloadStageRunEndedResult, diff string, paths ...string) *contract.EventPayloadStageRunEndedResult {
	t.Helper()
	got, ok := protectedEditOf(returnJob(implementSchema(t)), res, dropped(diff, []string{"src/code.go"}, paths...))
	if !ok || got == nil {
		t.Fatalf("protectedEditOf = %v, %v; want faro's protected-edit result", got, ok)
	}
	if got.RoutingKey != contract.StageOutcomeProtectedEdit || got.Schema != contract.OutputContractFaroResultProtectedEditV1 ||
		got.Body["status"] != "protected_edit" {
		t.Fatalf("converted result routes %s on %s with status %v, want protected_edit on faro's schema", got.RoutingKey, got.Schema,
			got.Body["status"])
	}
	return got
}

// The agent's own result is kept whole as the member, beside its outcome, the edits' paths and their diff; the run's
// own result is left as it was.
func TestAProtectedEditKeepsTheAgentsResultAndCarriesItsDiff(t *testing.T) {
	res := implementResult("done", nil)
	got := handed(t, res, returnDiff, returnTest)
	if got.Body["outcome"] != "done" || got.Body["truncated"] != false || got.Body["diff"] != returnDiff {
		t.Errorf("body %+v, want outcome done, the whole diff and truncated false", got.Body)
	}
	if paths, _ := got.Body["paths"].([]any); len(paths) != 1 || paths[0] != returnTest {
		t.Errorf("paths %v, want %s alone", got.Body["paths"], returnTest)
	}
	if own, _ := got.Body["result"].(map[string]any); own["summary"] != returnReason {
		t.Errorf("result member %v, want the agent's own with its summary", own)
	}
	if res.RoutingKey != "done" || res.Body["status"] != "done" {
		t.Errorf("the run's own result changed to %s/%v, want it left done", res.RoutingKey, res.Body["status"])
	}
}

// A diff past the schema's bound is cut to its first 16384 characters and marked, and every control character or
// invalid byte of it is replaced, so the result still decodes.
func TestALongProtectedDiffIsCutAndSanitised(t *testing.T) {
	diff := "diff --git a/x b/x\n" + strings.Repeat("+case want 1\x00\xff\n", 6000)
	got := handed(t, implementResult("done", nil), diff, returnTest)
	text, _ := got.Body["diff"].(string)
	if n := utf8.RuneCountInString(text); n != 16384 || got.Body["truncated"] != true || !strings.HasPrefix(text, "diff --git") {
		t.Errorf("diff of %d characters, truncated %v, want its first 16384 marked truncated", n, got.Body["truncated"])
	}
	if strings.ContainsRune(text, 0) || !utf8.ValidString(text) {
		t.Error("the diff keeps a control character or an invalid byte")
	}
	raw, err := json.Marshal(got.Body)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := decode.Decode(string(got.Schema), raw); err != nil {
		t.Errorf("the converted result does not decode: %v", err)
	}
}

// A rule that returns no protected edit carries none, so the harvest keeps the edit for the owner instead.
func TestNoHandoffWhereTheRuleReturnsNone(t *testing.T) {
	job := returnJob(implementSchema(t))
	done := job.Spec.Agent.Outcomes["done"]
	done.ProtectedEdit = nil
	job.Spec.Agent.Outcomes["done"] = done
	if got, ok := protectedEditOf(job, implementResult("done", nil), dropped(returnDiff, nil, returnTest)); ok {
		t.Errorf("protectedEditOf under a rule without protected_edit = %v, true; want none", got)
	}
}

// A kept protected edit's evidence is sanitised and cut to its bounds as a handed edit's is, with the run's summary as its
// reason; evidence no partial_output can hold (no path, too many, a path outside the checkout) keeps nothing.
func TestAKeptProtectedEditsEvidenceIsBoundedOrKeepsNothing(t *testing.T) {
	long := strings.Repeat("x", maxProtectedDiffRunes) + "tail\x00"
	edit, ok := protectedPartialEdit(&harvest.ProtectedEdits{Paths: []string{returnTest}, Diff: long},
		strings.Repeat("r", maxProtectedReasonRunes+5)+"\x1b")
	if !ok || !edit.Truncated || utf8.RuneCountInString(edit.Diff) != maxProtectedDiffRunes ||
		utf8.RuneCountInString(edit.Reason) != maxProtectedReasonRunes || string(edit.Paths[0]) != returnTest {
		t.Fatalf("protectedPartialEdit = %+v, %v; want its diff and reason cut to their bounds", edit, ok)
	}
	many := make([]string, maxProtectedPaths+1)
	for i := range many {
		many[i] = "p" + strconv.Itoa(i)
	}
	for name, paths := range map[string][]string{"none": nil, "too many": many, "outside": {"../etc/passwd"}} {
		if got, ok := protectedPartialEdit(&harvest.ProtectedEdits{Paths: paths, Diff: returnDiff}, returnReason); ok {
			t.Errorf("%s: protectedPartialEdit = %+v, true; want none", name, got)
		}
	}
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

// A protected edit its result cannot carry (more paths than the schema holds) is the refusal it was before: the run's
// end names the first path permission_violation(protected), nothing becomes its result, and the out ref the harvest
// recorded goes.
func TestAProtectedEditNoResultCanCarryIsRefusedAndItsOutRefGoes(t *testing.T) {
	ctx := context.Background()
	clone, git := baseClone(t)
	runDir := t.TempDir()
	const run = contract.UUID("0193a1b2-c3d4-7e5f-8a9b-0000000000f1")
	ref := "refs/faro/out/0193a1b2c3d47e5f8a9b0000000000f1"
	git("update-ref", ref, git("rev-parse", "HEAD"))

	job := returnJob(implementSchema(t))
	job.StageRunID, job.Paths.RunDir = run, contract.AbsPath(runDir)
	job.Dev = &contract.DevSpec{}
	job.Repos = []contract.JobReposElem{{RepoID: "fixture", ClonePath: contract.AbsPath(clone)}}
	pending := &pendingHarvest{result: implementResult("done", nil)}
	w := &Worker{deps: Dependencies{GitTimeout: time.Minute}}
	var paths []string
	for i := range 1001 {
		paths = append(paths, "contracts/c"+strconv.Itoa(i)+".json")
	}
	if err := w.finishDropped(ctx, job, pending, dropped(returnDiff, []string{"src/code.go"}, paths...)); err != nil {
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
		f.ValidatorErrors[0].Path != paths[0] || f.ValidatorErrors[0].Keyword != "protected" {
		t.Errorf("the run's end failure %+v, want permission_violation with one protected error naming %s", f, paths[0])
	}
	if got := git("for-each-ref", "--format=%(refname)", "refs/faro/out/"); got != "" {
		t.Errorf("the refused run's out ref is still there: %s", got)
	}
}

// A decision outcome needs the agent's question and every other outcome refuses one: the worker refuses a blocked
// result without its question as /question required before any harvest, and the same for a done carrying one.
func TestADecisionOutcomeNeedsItsQuestion(t *testing.T) {
	job := returnJob(implementSchema(t))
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
	job := returnJob(implementSchema(t))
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
	exit, git, _ := endRun(t, returnJob(implementSchema(t)), map[string]string{"src/code.go": "package main\n"}, implementResult("done", nil), false)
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
	if got := schemaViolations(returnJob(implementSchema(t)), *res); len(got) != 0 {
		t.Errorf("violations %+v, want none", got)
	}
}
