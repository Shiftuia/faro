package step10_test

// An integrate conflict on a protected path (task 20166; live #18370: write_tests had added an enum value to
// contracts/api-write.v1.json, main had added another, and every return to implement ended rebase_conflict, since
// implement may not touch the contract). The integrate run decides with the predicate Prepare's rebase refuses a
// conflicted path by: a conflict on a protected path ends conflict_protected, which dev.repo v12 routes to write_tests.
// write_tests writes protected paths, so its job protects none and its Prepare keeps the markers on the contract for
// it to resolve; implement then continues from its tree and the change lands. A conflict on ordinary paths alone
// still ends conflict and goes to implement. The fixture is integrate_test.go's.
//
// Protected conflicts (task 20166, `integrate_conflict_protected_test.go`) run `landingFlow` over
// `handoffLandingDeclaration` (`dev.repo` v12 as released, `shipped.Released`, without review) on `contractsFixture`
// (`contracts` protected, a contract file on main): when write_tests and main add different values on one enum line,
// the first integrate must end `conflict_protected` (`faro/result.integrate.v3`) naming that path alone; the next run
// is `write_tests`, its input that result, its job's `dev.rebase` onto the conflict's main, and its workspace's
// contract holding `<<<<<<<`, `=======` and `>>>>>>>` once each with both values; its resolution is recorded on that
// main and the task lands one commit on it with the resolved contract. A conflict on the program alone under the same
// declaration must end `conflict` and return to implement, the integrate job carrying `integrate.conflict_protected`
// true.

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
)

// The protected contract's one enum line as the base, the test author and main have it, and as the author resolves it.
const (
	baseEnum     = "{\n  \"status\": [\"open\", \"closed\"]\n}\n"
	authorsEnum  = "{\n  \"status\": [\"open\", \"closed\", \"archived\"]\n}\n"
	mainsEnum    = "{\n  \"status\": [\"open\", \"closed\", \"paused\"]\n}\n"
	resolvedEnum = "{\n  \"status\": [\"open\", \"closed\", \"paused\", \"archived\"]\n}\n"
)

// handoffLandingDeclaration is dev.repo v12's fixture (the protected handoff, the current landing; the shipped version
// puts design first),
// without its review stage, active and named devProbe: a passed check delivers and no stage reads review; its terminal outcomes are the ends its edges and their exhausted targets reach,
// and failed when it ends on a failure class.
func handoffLandingDeclaration(t *testing.T) []byte {
	t.Helper()
	var d map[string]any
	must(t, json.Unmarshal(shipped.Released(t, "dev.repo", 12), &d))
	if v, _ := d["version"].(float64); v != 12 {
		t.Fatalf("the released dev.repo is v%v, want v12 (the protected handoff)", d["version"])
	}
	d["name"], d["status"] = devProbe, "active"
	delete(d, "gaps")
	var stages []any
	for _, s := range d["stages"].([]any) {
		m := s.(map[string]any)
		if m["id"] == "review" {
			continue
		}
		var reads []any
		for _, from := range m["input_from"].([]any) {
			if from != "review" {
				reads = append(reads, from)
			}
		}
		m["input_from"] = reads
		stages = append(stages, m)
	}
	var edges, terminal []any
	reach := func(end any) {
		if end != nil && !slices.Contains(terminal, end) {
			terminal = append(terminal, end)
		}
	}
	for _, e := range d["edges"].([]any) {
		m := e.(map[string]any)
		if m["from"] == "review" {
			continue
		}
		if m["from"] == "check" && m["on"] == "passed" {
			m["to"] = map[string]any{"stage": "deliver", "gate": nil, "end": nil}
		}
		reach(m["to"].(map[string]any)["end"])
		if exhausted, ok := m["exhausted"].(map[string]any); ok {
			reach(exhausted["end"])
		}
		edges = append(edges, m)
	}
	if classes, _ := d["ends_on_failure"].([]any); len(classes) > 0 {
		reach("failed")
	}
	d["stages"], d["edges"], d["terminal_outcomes"] = stages, edges, terminal
	raw, err := json.Marshal(d)
	must(t, err)
	return raw
}

// contractsFixture is landingFixture protecting contracts/, whose main, pushed to the remote and pulled into the
// live_path before any task, holds the contract at baseEnum.
func contractsFixture(t *testing.T) (runFixture, contract.ConfigReposElem) {
	t.Helper()
	f, repo := landingFixture(t, devTable("build", `["contracts"]`, "1024"))
	laptopPush(t, repo, map[string]string{protectedContract: baseEnum}, "the contract")
	git(t, string(*repo.LivePath), "pull", "-q", "--ff-only", "origin", "main")
	return f, repo
}

// mainMoves pushes files to main, as the owner does, before the first integrate, recording the pushed commit in m1.
func mainMoves(t *testing.T, repo contract.ConfigReposElem, m1 *string, files map[string]string) func(*testing.T, fakePodman, int, contract.Job) {
	t.Helper()
	return func(t *testing.T, _ fakePodman, n int, _ contract.Job) {
		if n == 0 {
			*m1 = laptopPush(t, repo, files, "main moves")
		}
	}
}

// testsMembers and implMembers are the null members of a test author's and an implementer's done result.
var (
	testsMembers = map[string]any{"test_right": nil, "no_tests": nil}
	implMembers  = map[string]any{"test_wrong": nil, "rerun": nil, "recheck": nil}
)

// The live case: the test author added an enum value to the protected contract and main added another on the same
// line. The integrate run ends conflict_protected naming the contract; write_tests takes that result as its input, its
// job rebases the task onto the conflict's main and its workspace holds the contract with one conflict, both values
// marked; it resolves the line and its output is recorded on that main. implement continues unchanged, and the second
// integrate lands one commit on that main holding the resolved contract.
func TestAConflictOnAProtectedPathGoesToTheTestAuthorWithItsMarkers(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := contractsFixture(t)
		live := string(*repo.LivePath)
		var m1, found string
		resolve := func(t *testing.T, ws string) {
			found = treeFiles(t, ws)[protectedContract]
			writeTree(t, ws, map[string]string{protectedContract: resolvedEnum})
		}
		out := runLandingFlow(t, f, landingFlow{repo: repo, declaration: handoffLandingDeclaration(t), testAuthor: true,
			tasks: []landingTask{{title: "Archive a status", steps: []agentStep{
				{stage: "write_tests", edit: editFiles(map[string]string{protectedContract: authorsEnum, fixtureTest: "want 1\n"}),
					result: testsMembers},
				{stage: "implement", edit: editFiles(map[string]string{"src/code.go": "package main // archive\n"}), result: implMembers},
				{stage: "write_tests", edit: resolve, result: testsMembers},
				{stage: "implement", edit: unchanged, result: implMembers},
			}}},
			beforeIntegrate: mainMoves(t, repo, &m1, map[string]string{protectedContract: mainsEnum})})
		runs := wantStages(t, out.details[0], "write_tests", "implement", "check", "deliver", "integrate",
			"write_tests", "implement", "check", "deliver", "integrate")
		conflict := integrateOutcome(t, runs[4], contract.IntegrateStatusConflictProtected)
		equal(t, "conflict main", string(conflict.Main), m1)
		if !slices.Equal(conflict.Paths, []contract.RelPath{protectedContract}) {
			t.Fatalf("conflicted paths %q, want %s alone", conflict.Paths, protectedContract)
		}
		author := runs[5]
		wantReturnedInput(t, out, author, runs[4])
		job := out.jobs[author.ID]
		if job.Dev == nil || job.Dev.Rebase == nil || string(job.Dev.Rebase.Onto) != m1 {
			t.Fatalf("the author's job dev %+v, want a rebase onto the conflict's main %s", job.Dev, m1)
		}
		for _, marker := range []string{"<<<<<<<", "=======", ">>>>>>>"} {
			if n := strings.Count(found, marker); n != 1 {
				t.Errorf("the author's contract holds %q %d times, want once: %q", marker, n, found)
			}
		}
		for _, side := range []string{"\"archived\"", "\"paused\""} {
			if !strings.Contains(found, side) {
				t.Errorf("the author's contract %q lacks %s", found, side)
			}
		}
		if author.State != contract.StageRunStateSucceeded || author.Output == nil || string(author.Output.Base) != m1 {
			t.Fatalf("the author %s(%s) with output %+v, want its resolution recorded on %s", author.State,
				optional(author.FailureClass), author.Output, m1)
		}
		commit := wantLanded(t, integrateOutcome(t, runs[9], contract.IntegrateStatusLanded), 1, runs[7].ID)
		equal(t, "landed parents", parentsOf(t, live, commit), m1)
		equal(t, "landed contract", git(t, live, "show", commit+":"+protectedContract), strings.TrimSpace(resolvedEnum))
		if o := out.details[0].Task.Outcome; o == nil || o.Code != "landed" {
			t.Fatalf("outcome %+v, want landed", o)
		}
		wantOnlyFastForwards(t, repo)
	})
}

// A conflict on ordinary paths alone, under the same declaration, still ends conflict and returns to implement, whose
// rebased change lands; the integrate job routed conflict_protected all along.
func TestAConflictOnOrdinaryPathsStillGoesToImplement(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := contractsFixture(t)
		live := string(*repo.LivePath)
		var m1 string
		out := runLandingFlow(t, f, landingFlow{repo: repo, declaration: handoffLandingDeclaration(t), testAuthor: true,
			tasks: []landingTask{{title: "Edit the program", steps: []agentStep{
				{stage: "write_tests", edit: editFiles(map[string]string{fixtureTest: "want 1\n"}), result: testsMembers},
				{stage: "implement", edit: editFiles(map[string]string{"src/main.go": tasksLine}), result: implMembers},
				{stage: "implement", edit: editFiles(map[string]string{"src/main.go": mainsLine, "notes/change.txt": "rebased\n"}),
					result: implMembers},
			}}},
			beforeIntegrate: mainMoves(t, repo, &m1, map[string]string{"src/main.go": mainsLine})})
		runs := wantStages(t, out.details[0], "write_tests", "implement", "check", "deliver", "integrate",
			"implement", "check", "deliver", "integrate")
		if spec := out.jobs[runs[4].ID].Spec.Integrate; spec == nil || len(spec.Members) != 1 || spec.Members[0].ConflictProtected == nil || !*spec.Members[0].ConflictProtected {
			t.Fatalf("the integrate job's part %+v, want conflict_protected routed on member", spec)
		}
		conflict := integrateOutcome(t, runs[4], contract.IntegrateStatusConflict)
		if !slices.Equal(conflict.Paths, []contract.RelPath{"src/main.go"}) {
			t.Fatalf("conflicted paths %q, want src/main.go alone", conflict.Paths)
		}
		wantReturnedInput(t, out, runs[5], runs[4])
		commit := wantLanded(t, integrateOutcome(t, runs[8], contract.IntegrateStatusLanded), 1, runs[6].ID)
		equal(t, "landed parents", parentsOf(t, live, commit), m1)
		if o := out.details[0].Task.Outcome; o == nil || o.Code != "landed" {
			t.Fatalf("outcome %+v, want landed", o)
		}
	})
}
