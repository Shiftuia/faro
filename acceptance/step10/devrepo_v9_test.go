package step10_test

// dev.repo v9 through the writer, the dispatcher, the container worker and its harvest on local Git (task 8794): the
// implementer may change the tests the test author wrote. Its edit of them is recorded with its code as one output
// and goes on to the check with no return and no gate; the output names what the change does to the tests (here a
// deleted test function) for the review to read.
//
// dev.repo v9 (task 8794, `devrepo_v9_test.go`): `cutDeclaration` cuts the shipped `dev.repo` (which must be v9) as
// `returnDeclaration` cuts v8 as released, its terminal outcomes the ends its edges reach; an implementer that deletes
// a test the author wrote, beside its code, must succeed on `done` with both paths in its output, no gate and no
// protected output, its output's `test_weakening` naming the deleted function (`deleted_test`), the author's output
// none, and the task ends `checked`.

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
)

// v9Flow is a returnFlow over dev.repo v12 as released (v9's rules and the protected handoff; the shipped v15 puts
// design first), cut as returnDeclaration cuts v8, with the result schemas it names.
func v9Flow(t *testing.T, repo contract.ConfigReposElem, steps []agentStep) returnFlow {
	t.Helper()
	raw := shipped.Released(t, "dev.repo", 12)
	var d struct {
		Stages []struct {
			Agent *struct {
				ResultSchema string `json:"result_schema"`
			} `json:"agent"`
		} `json:"stages"`
	}
	must(t, json.Unmarshal(raw, &d))
	schemas := map[string][]byte{}
	for _, s := range d.Stages[:2] {
		file := "schemas/" + strings.TrimPrefix(s.Agent.ResultSchema, "faro/") + ".json"
		schemas[file] = shipped.ResultSchemaFile(t, file)
	}
	return returnFlow{repo: repo, declaration: cutDeclaration(t, raw), schemas: schemas, steps: steps}
}

// writtenTests is the test author's file: two tests, each asserting.
const writtenTests = "package tests\n\nimport \"testing\"\n\n" +
	"func TestKeep(t *testing.T) {\n\tif got := 1; got != 1 {\n\t\tt.Fatalf(\"got %d\", got)\n\t}\n}\n\n" +
	"func TestDrop(t *testing.T) {\n\tif got := 2; got != 2 {\n\t\tt.Fatalf(\"got %d\", got)\n\t}\n}\n"

// keptTests is the implementer's edit of writtenTests: TestDrop deleted.
const keptTests = "package tests\n\nimport \"testing\"\n\n" +
	"func TestKeep(t *testing.T) {\n\tif got := 1; got != 1 {\n\t\tt.Fatalf(\"got %d\", got)\n\t}\n}\n"

// An implementer that deletes a test the test author wrote, beside its code, ends done: the harvest records both
// paths as its output, the check runs on that commit and the task ends checked, with no gate and no return to the
// test author; the implement job protected nothing, and its output names the deleted test.
func TestAV9ImplementersEditOfTheTestsLandsWithoutAGate(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := checkFixture(t, "")
		out := runReturnFlow(t, f, v9Flow(t, repo, []agentStep{
			{"write_tests", editFiles(map[string]string{fixtureTest: writtenTests}), nil},
			{"implement", editFiles(map[string]string{fixtureTest: keptTests, "src/code.go": "package main // 13\n"}), nil},
		}))
		runs := wantStages(t, out.detail, "write_tests", "implement", "check")
		tests, impl := runs[0], runs[1]
		if impl.State != contract.StageRunStateSucceeded || impl.RoutingKey == nil || *impl.RoutingKey != contract.StageOutcomeDone ||
			impl.Output == nil {
			t.Fatalf("implement run %s(%s) key %v output %v, want succeeded on done with an output", impl.State,
				optional(impl.FailureClass), impl.RoutingKey, impl.Output)
		}
		if len(out.detail.Gates) != 0 {
			t.Fatalf("gates %+v, want none: the implementer may change the tests", out.detail.Gates)
		}
		if job := out.jobs[impl.ID]; job.Dev == nil || len(job.Dev.ProtectedOutputs) != 0 || len(job.Dev.ProtectedExact) != 0 {
			t.Fatalf("implement dev %+v, want nothing of the test author's protected", job.Dev)
		}
		changed := strings.Fields(changedPaths(t, repo.Path, string(tests.Output.Commit), string(impl.Output.Commit)))
		slices.Sort(changed)
		if !slices.Equal(changed, []string{"src/code.go", fixtureTest}) {
			t.Fatalf("implement changed %q, want its code and the edited test", changed)
		}
		if !slices.ContainsFunc(impl.Output.TestWeakening, func(w contract.TestWeakening) bool {
			return w.Path == fixtureTest && w.Kind == contract.TestWeakeningKindDeletedTest && w.Name != nil && *w.Name == "TestDrop"
		}) {
			t.Fatalf("implement output test_weakening %+v, want %s's TestDrop as deleted", impl.Output.TestWeakening, fixtureTest)
		}
		if tests.Output.TestWeakening != nil {
			t.Errorf("the test author's output names test weakenings %+v, want none: it only added tests", tests.Output.TestWeakening)
		}
		wantChecked(t, out, runs[2], impl.ID, impl.Output.Commit)
	})
}
