package step10_test

// declared-stage-outcomes through the writer, the dispatcher, the container worker and its harvest on local Git: the
// worker judges a result by the rules its job carries and nothing else, so outcome names no shipped declaration has
// get their declared tree policy; a member a rule requires or forbids is refused naming it; a protected test edit is
// returned with evidence cut to the bounds of the job's own result schema, or refused when that schema cannot carry
// it; an implementer's done with code and a test edit keeps the code as its unreviewed output; and a repo contract's
// test_paths decide which of the test author's paths an implementer's edit returns rather than violates.

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
)

// runFailure is the failure run's exit.json reports.
func runFailure(t *testing.T, out returnOutcome, run contract.StageRunRecord) *contract.EventPayloadStageRunEndedFailure {
	t.Helper()
	var exit struct {
		Failure *contract.EventPayloadStageRunEndedFailure `json:"failure"`
	}
	must(t, json.Unmarshal(read(t, filepath.Join(string(out.jobs[run.ID].Paths.RunDir), "exit.json")), &exit))
	if exit.Failure == nil {
		t.Fatalf("%s's exit.json reports no failure", run.Stage)
	}
	return exit.Failure
}

// implementSchemaWith is dev.repo v8's implement schema under id after edit changes its JSON, as schemas/<file>.
func implementSchemaWith(t *testing.T, id string, edit func(schema map[string]any)) map[string][]byte {
	t.Helper()
	all := shipped.AllSchemas(t)
	var schema map[string]any
	must(t, json.Unmarshal(shipped.ResultSchemaFile(t, implSchemaFile), &schema))
	schema["$id"] = id
	edit(schema)
	raw, err := json.Marshal(schema)
	must(t, err)
	return map[string][]byte{testsSchemaFile: all[testsSchemaFile],
		"schemas/" + strings.TrimPrefix(id, "faro/") + ".json": raw}
}

// probeDeclaration is returnDeclaration whose implement names the result schema id, after edit changes the document.
func probeDeclaration(t *testing.T, id string, edit func(d map[string]any)) []byte {
	t.Helper()
	var d map[string]any
	must(t, json.Unmarshal(returnDeclaration(t), &d))
	d["stages"].([]any)[1].(map[string]any)["agent"].(map[string]any)["result_schema"] = id
	if edit != nil {
		edit(d)
	}
	raw, err := json.Marshal(d)
	must(t, err)
	return raw
}

// testWrongMember is the implement schema's test_wrong object (its non-null branch).
func testWrongMember(schema map[string]any) map[string]any {
	return schema["properties"].(map[string]any)["test_wrong"].(map[string]any)["anyOf"].([]any)[0].(map[string]any)
}

// A member a rule requires is refused null, and one another outcome of the stage requires is refused set: the test
// author's no_tests without its reasons, and its done carrying a test_right, each end failed(invalid_output) before
// any harvest write, the run's validator errors naming the member's pointer with keyword required or forbidden, which
// the ladder's one retry (task 8796) reads in its job.
func TestRequiredAndForbiddenMembersAreCheckedByTheirOutcome(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, pointer, keyword string
		step                   agentStep
	}{
		{"no_tests without its reasons", "/no_tests", "required",
			agentStep{"write_tests", unchanged, map[string]any{"status": "no_tests", "no_tests": nil}}},
		{"done carrying test_right", "/test_right", "forbidden",
			agentStep{"write_tests", editFiles(map[string]string{fixtureTest: "want 1\n"}),
				map[string]any{"test_right": map[string]any{"reason": "AC-1 says 2."}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			withAdapter(t, func(t *testing.T) {
				f, repo := checkFixture(t, "")
				out := runReturnFlow(t, f, returnFlow{repo: repo, steps: []agentStep{tc.step, tc.step}})
				runs := wantStages(t, out.detail, "write_tests", "write_tests")
				if r := runs[0]; r.State != contract.StageRunStateFailed ||
					optional(r.FailureClass) != string(contract.FailureClassInvalidOutput) || r.Output != nil {
					t.Fatalf("write_tests %s(%s) with output %v, want failed(invalid_output) with none", r.State,
						optional(r.FailureClass), r.Output)
				}
				equal(t, "the refused run's out ref", refIn(t, repo.Path, outRefOf(runs[0].ID)), "")
				// The retry's own end is not pinned: its repair resumes a session this fake keeps no transcript of.
				wantRetryNamed(t, out.jobs, runs[0], runs[1], contract.FailureClassInvalidOutput, tc.pointer, tc.keyword)
				failure := runFailure(t, out, runs[0])
				if !slices.ContainsFunc(failure.ValidatorErrors, func(e contract.EventPayloadStageRunEndedFailureValidatorErrorsElem) bool {
					return e.Path == tc.pointer && e.Keyword == tc.keyword
				}) {
					t.Errorf("validator errors %+v, want %s with keyword %s", failure.ValidatorErrors, tc.pointer, tc.keyword)
				}
			})
		})
	}
}

// The worker applies the rules its job carries, whatever the outcomes are called: in a declaration whose implement
// may end adopt (an empty commit when unchanged) or keep (the tree unchanged), outcomes no shipped declaration has,
// an unchanged adopt records an empty commit on the tests that the check passes on, and a keep that changed the tree
// fails invalid_output with nothing recorded.
func TestTheWorkerAppliesTheJobsRulesWithoutTheDeclaration(t *testing.T) {
	t.Parallel()
	const id = "faro/result.implement-probe.v1"
	schemas := implementSchemaWith(t, id, func(schema map[string]any) {
		status := schema["properties"].(map[string]any)["status"].(map[string]any)
		status["enum"] = append(status["enum"].([]any), "adopt", "keep")
	})
	raw := probeDeclaration(t, id, func(d map[string]any) {
		a := d["stages"].([]any)[1].(map[string]any)["agent"].(map[string]any)
		rules, _ := a["outcomes"].(map[string]any)
		if rules == nil {
			rules = map[string]any{}
			a["outcomes"] = rules
		}
		rules["adopt"] = map[string]any{"tree_policy": "empty_commit"}
		rules["keep"] = map[string]any{"tree_policy": "unchanged"}
		toCheck := map[string]any{"stage": "check", "gate": nil, "end": nil}
		d["edges"] = append(d["edges"].([]any), map[string]any{"from": "implement", "on": "adopt", "to": toCheck},
			map[string]any{"from": "implement", "on": "keep", "to": toCheck})
	})
	tests := agentStep{"write_tests", editFiles(map[string]string{fixtureTest: "want 1\n"}), nil}

	t.Run("adopt unchanged", func(t *testing.T) {
		t.Parallel()
		withAdapter(t, func(t *testing.T) {
			f, repo := checkFixture(t, "")
			out := runReturnFlow(t, f, returnFlow{repo: repo, declaration: raw, schemas: schemas, steps: []agentStep{tests,
				{"implement", unchanged, map[string]any{"status": "adopt"}}}})
			runs := wantStages(t, out.detail, "write_tests", "implement", "check")
			if k := runs[1].RoutingKey; k == nil || *k != "adopt" {
				t.Fatalf("implement ended on %v, want adopt", k)
			}
			commit := wantEmptyCommit(t, repo, runs[1], runs[0].Output.Commit)
			wantChecked(t, out, runs[2], runs[1].ID, commit)
		})
	})
	t.Run("keep changed", func(t *testing.T) {
		t.Parallel()
		withAdapter(t, func(t *testing.T) {
			f, repo := checkFixture(t, "")
			keep := agentStep{"implement", editFiles(map[string]string{"src/code.go": "package main // kept\n"}),
				map[string]any{"status": "keep"}}
			out := runReturnFlow(t, f, returnFlow{repo: repo, declaration: raw, schemas: schemas,
				steps: []agentStep{tests, keep, keep}})
			runs := wantStages(t, out.detail, "write_tests", "implement", "implement")
			wantRetriedRefusal(t, out, repo, runs[1], runs[2], contract.FailureClassInvalidOutput, "changed")
		})
	})
}

// The case the test return left open: an implementer ends done with its code and a corrected protected test. The run
// becomes the return (test_wrong) whose evidence says it ended done and names the code it kept; no check, review or
// integrate run reads that code before the author answers; after the author's test_right the next implement run starts
// from the implementer's own output, the code there beside the test as the author wrote it, and its unchanged done is
// an empty commit on that output, which the check passes.
func TestDoneWithCodeAndATestEditReturnsAndTheRerunStartsFromTheCode(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := checkFixture(t, "")
		out := runReturnFlow(t, f, returnFlow{repo: repo, steps: []agentStep{
			{"write_tests", editFiles(map[string]string{fixtureTest: "want 2\n"}), nil},
			{"implement", editFiles(map[string]string{"src/code.go": "package main // 12\n", fixtureTest: "want 1\n"}),
				doneWithReason()},
			{"write_tests", unchanged, testRight()},
			{"implement", unchanged, nil},
		}})
		runs := wantStages(t, out.detail, "write_tests", "implement", "write_tests", "implement", "check")
		impl, returned, rerun := runs[1], runs[2], runs[3]
		wantConvertedReturn(t, out, impl)
		_, evidence := returnedDispute(t, out, returned, impl.ID)
		for _, word := range []string{"done", "src/code.go"} {
			if !strings.Contains(evidence, word) {
				t.Errorf("evidence %q does not say the run ended done keeping %s", evidence, "src/code.go")
				break
			}
		}
		job := out.jobs[rerun.ID]
		if c := job.Repos[0].Checkout; c == nil || c.Commit != impl.Output.Commit || c.FromRun != impl.ID {
			t.Fatalf("the next implement run's checkout %+v, want the implementer's output %s", c, impl.Output.Commit)
		}
		equal(t, "the kept code in the next run's checkout", out.found[rerun.ID]["src/code.go"], "package main // 12\n")
		equal(t, "the author's test in the next run's checkout", out.found[rerun.ID][fixtureTest], "want 2\n")
		wantChecked(t, out, runs[4], rerun.ID, wantEmptyCommit(t, repo, rerun, impl.Output.Commit))
	})
}

// A converted return fits the job's own result schema, not Faro's constants: with an implement schema allowing two
// tests of 40 characters, reasons of 60 and evidence of 300, three long protected test paths return as at most two
// tests within those bounds and the run succeeds on test_wrong. A schema whose test_wrong holds one test, reason and
// evidence (implement before dev.repo v7) carries no converted return: the edit is refused permission_violation
// naming the test, with nothing recorded.
func TestTheConvertedReturnTakesItsBoundsFromTheJobsSchema(t *testing.T) {
	t.Parallel()
	const dir = "tests/a_directory_name_long_enough_to_be_clipped/"
	written := map[string]string{dir + "one_test.go": "want 2\n", dir + "two_test.go": "want 2\n", dir + "three_test.go": "want 2\n"}
	edited := map[string]string{"src/code.go": "package main // 13\n"}
	for path := range written {
		edited[path] = "want 1\n"
	}

	t.Run("narrow bounds", func(t *testing.T) {
		t.Parallel()
		const id = "faro/result.implement-narrow.v1"
		schemas := implementSchemaWith(t, id, func(schema map[string]any) {
			member := testWrongMember(schema)
			props := member["properties"].(map[string]any)
			tests := props["tests"].(map[string]any)
			tests["maxItems"] = 2
			item := tests["items"].(map[string]any)["properties"].(map[string]any)
			item["test"].(map[string]any)["maxLength"] = 40
			item["reason"].(map[string]any)["maxLength"] = 60
			props["evidence"].(map[string]any)["maxLength"] = 300
		})
		withAdapter(t, func(t *testing.T) {
			f, repo := checkFixture(t, "")
			out := runReturnFlow(t, f, returnFlow{repo: repo, declaration: probeDeclaration(t, id, nil), schemas: schemas,
				steps: []agentStep{
					{"write_tests", editFiles(written), nil},
					{"implement", editFiles(edited), doneWithReason()},
					{"write_tests", unchanged, testRight()},
					{"implement", unchanged, nil},
				}})
			runs := wantStages(t, out.detail, "write_tests", "implement", "write_tests", "implement", "check")
			wantConvertedReturn(t, out, runs[1])
			disputed, evidence := returnedDispute(t, out, runs[2], runs[1].ID)
			if len(disputed) > 2 {
				t.Errorf("%d disputed tests, want at most the schema's 2", len(disputed))
			}
			for _, e := range disputed {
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
		})
	})

	t.Run("one test per return", func(t *testing.T) {
		t.Parallel()
		const id = "faro/result.implement-single.v1"
		schemas := implementSchemaWith(t, id, func(schema map[string]any) {
			member := testWrongMember(schema)
			props := member["properties"].(map[string]any)
			item := props["tests"].(map[string]any)["items"].(map[string]any)["properties"].(map[string]any)
			member["required"] = []any{"test", "reason", "evidence"}
			member["properties"] = map[string]any{"test": item["test"], "reason": item["reason"], "evidence": props["evidence"]}
		})
		withAdapter(t, func(t *testing.T) {
			f, repo := checkFixture(t, "")
			out := runReturnFlow(t, f, returnFlow{repo: repo, declaration: probeDeclaration(t, id, nil), schemas: schemas,
				steps: []agentStep{
					{"write_tests", editFiles(map[string]string{fixtureTest: "want 2\n"}), nil},
					{"implement", editFiles(map[string]string{"src/code.go": "package main // 14\n", fixtureTest: "want 1\n"}),
						doneWithReason()},
					{"implement", editFiles(map[string]string{"src/code.go": "package main // 14\n", fixtureTest: "want 1\n"}),
						doneWithReason()},
				}})
			runs := wantStages(t, out.detail, "write_tests", "implement", "implement")
			wantRetriedRefusal(t, out, repo, runs[1], runs[2], contract.FailureClassPermissionViolation, fixtureTest, "protected")
			failure := runFailure(t, out, runs[1])
			if len(failure.ValidatorErrors) != 1 || failure.ValidatorErrors[0].Path != fixtureTest ||
				failure.ValidatorErrors[0].Keyword != "protected" {
				t.Errorf("validator errors %+v, want one protected error naming %s", failure.ValidatorErrors, fixtureTest)
			}
		})
	})
}

// testPathsFixture is a fixture repo whose contract declares test_paths ["tests"] beside its one protected entry, with the
// run fixture whose fake Podman PATH reaches the host's git.
func testPathsFixture(t *testing.T) (runFixture, contract.ConfigReposElem) {
	t.Helper()
	gitPath := lookGit(t)
	dev := strings.Replace(devTable("build", `["docs/"]`, "1024"), "\nscratch_mib", "\ntest_paths = [\"tests\"]\nscratch_mib", 1)
	repo := devRepo(t, map[string]string{
		"faro-contract.toml": devContract(dev),
		"docs/guide.md":      "guide\n",
		"src/main.go":        "package main\n",
	}, nil)
	f := preparedRun(t)
	withGit(t, f, gitPath)
	return f, repo
}

// The repo contract's test_paths name which of the test author's paths are tests (task 6731): an implementer's edit
// of the test under tests/ is still a return, but its edit of api/schema.json, a contract the test author wrote beside
// it, fails permission_violation naming it, records nothing and never reaches the test author; the ladder's one retry
// (task 8796) reads the path in its job.
func TestAnImplementersEditOfATestAuthorsContractIsRefused(t *testing.T) {
	t.Parallel()
	const authored = "api/schema.json"
	tests := agentStep{"write_tests", editFiles(map[string]string{fixtureTest: "want 2\n", authored: "{\"version\": 1}\n"}), nil}

	t.Run("the test is returned", func(t *testing.T) {
		t.Parallel()
		withAdapter(t, func(t *testing.T) {
			f, repo := testPathsFixture(t)
			out := runReturnFlow(t, f, returnFlow{repo: repo, steps: []agentStep{tests,
				{"implement", editFiles(map[string]string{"src/code.go": "package main // 15\n", fixtureTest: "want 1\n"}),
					doneWithReason()},
				{"write_tests", unchanged, testRight()},
				{"implement", unchanged, nil},
			}})
			runs := wantStages(t, out.detail, "write_tests", "implement", "write_tests", "implement", "check")
			wantConvertedReturn(t, out, runs[1])
		})
	})
	t.Run("the contract is refused", func(t *testing.T) {
		t.Parallel()
		withAdapter(t, func(t *testing.T) {
			f, repo := testPathsFixture(t)
			edit := agentStep{"implement", editFiles(map[string]string{"src/code.go": "package main // 16\n", fixtureTest: "want 1\n",
				authored: "{\"version\": 2}\n"}), doneWithReason()}
			out := runReturnFlow(t, f, returnFlow{repo: repo, steps: []agentStep{tests, edit, edit}})
			runs := wantStages(t, out.detail, "write_tests", "implement", "implement")
			wantRetriedRefusal(t, out, repo, runs[1], runs[2], contract.FailureClassPermissionViolation, authored, "protected")
			failure := runFailure(t, out, runs[1])
			if len(failure.ValidatorErrors) != 1 || failure.ValidatorErrors[0].Path != authored ||
				failure.ValidatorErrors[0].Keyword != "protected" {
				t.Errorf("validator errors %+v, want one protected error naming %s", failure.ValidatorErrors, authored)
			}
		})
	})
}
