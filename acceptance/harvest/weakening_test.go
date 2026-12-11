package harvest_test

// Test weakening (task 8794): once the implementer may change the tests (dev.repo v9), the harvest reads what the
// run's change does to them, by parsing the files (Go's own parser; a line scan elsewhere; never a regular
// expression), and records it with the output for the review: a deleted test file, a test function deleted from a
// kept file, an added skip (Go t.Skip, pytest.mark.skip or xfail, a JavaScript .skip or .only), a test file whose
// assertions drop, an edit of how the tests run (go test flags in a Makefile). It is information, never a refusal:
// the tree is recorded as without it, and a change that weakens nothing carries none.

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/livewait"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/harvest"
)

// testFiles are the base's tests, test configuration and code the weakening fixture changes.
var testFiles = map[string]string{
	// TestTwo asserts nothing, so deleting it drops no assertion.
	"pkg/a_test.go": "package pkg\n\nimport \"testing\"\n\nfunc TestOne(t *testing.T) {\n\tif f() != 1 {\n\t\tt.Fatal(\"one\")\n\t}\n}\n\n" +
		"func TestTwo(t *testing.T) {\n\t_ = f()\n}\n",
	"pkg/b_test.go": "package pkg\n\nimport \"testing\"\n\nfunc TestB(t *testing.T) {\n\tif f() != 1 {\n\t\tt.Error(\"b\")\n\t}\n}\n",
	"pkg/c_test.go": "package pkg\n\nimport \"testing\"\n\nfunc TestThree(t *testing.T) {\n\tif f() != 1 {\n\t\tt.Errorf(\"x\")\n\t}\n" +
		"\tif f() != 1 {\n\t\tt.Errorf(\"y\")\n\t}\n\tif f() != 1 {\n\t\tt.Errorf(\"z\")\n\t}\n}\n",
	"pkg/d_test.go": "package pkg\n\nimport \"testing\"\n\nfunc TestD(t *testing.T) {\n\tif got := f(); got != 1 {\n\t\tt.Fatalf(\"got %d\", got)\n\t}\n}\n",
	"pkg/s_test.go": "package pkg\n\nimport \"testing\"\n\nfunc TestS(t *testing.T) {\n\tif f() != 1 {\n\t\tt.Fatal(\"s\")\n\t}\n}\n",
	"pkg/f.go":      "package pkg\n\nfunc f() int { return 1 }\n",
	"py/test_mod.py": "import pytest\n\n\ndef test_x():\n    assert 1 == 1\n",
	"web/app.test.ts": "import { expect, it } from \"vitest\";\n\nit(\"works\", () => {\n  expect(1).toBe(1);\n});\n",
	"Makefile":        "check:\n\tgo test ./...\n",
}

// weakeningEdits are the run's changes: one weakening of each kind, and changes that weaken nothing (code, a new
// test, a test edited with its assertion kept).
var weakeningEdits = map[string]string{
	"pkg/a_test.go": "package pkg\n\nimport \"testing\"\n\nfunc TestOne(t *testing.T) {\n\tif f() != 1 {\n\t\tt.Fatal(\"one\")\n\t}\n}\n",
	"pkg/c_test.go": "package pkg\n\nimport \"testing\"\n\nfunc TestThree(t *testing.T) {\n\tif f() != 1 {\n\t\tt.Errorf(\"x\")\n\t}\n}\n",
	"pkg/d_test.go": "package pkg\n\nimport \"testing\"\n\nfunc TestD(t *testing.T) {\n\tif v := f(); v != 1 {\n\t\tt.Fatalf(\"f() = %d\", v)\n\t}\n}\n",
	"pkg/s_test.go": "package pkg\n\nimport \"testing\"\n\nfunc TestS(t *testing.T) {\n\tt.Skip(\"flaky\")\n\tif f() != 1 {\n\t\tt.Fatal(\"s\")\n\t}\n}\n",
	"pkg/new_test.go": "package pkg\n\nimport \"testing\"\n\nfunc TestNew(t *testing.T) {\n\tif f() != 1 {\n\t\tt.Fatal(\"new\")\n\t}\n}\n",
	"pkg/f.go":        "package pkg\n\nfunc f() int { return 0 + 1 }\n",
	"py/test_mod.py":  "import pytest\n\n\n@pytest.mark.skip(reason=\"flaky\")\ndef test_x():\n    assert 1 == 1\n",
	"web/app.test.ts": "import { expect, it } from \"vitest\";\n\nit.skip(\"works\", () => {\n  expect(1).toBe(1);\n});\n",
	"Makefile":        "check:\n\tgo test -short ./...\n",
}

// weakeningOf is out's items as path and kind, with the name where want names one.
type weakeningOf struct {
	path string
	kind contract.TestWeakeningKind
	name string
}

// A change with one weakening of each kind records its tree as any change, and the output lists exactly those, in
// path order: the deleted file, the deleted test by name, the skipped Go test by name, the skipped pytest and vitest
// tests, the file whose assertions dropped from three to one, and the Makefile's go test flags. The code edit, the new
// test and the test edited with its assertion kept are none.
func TestHarvestNamesWhatTheChangeDoesToTheTests(t *testing.T) {
	f := newFixture(t, testFiles)
	writeFiles(t, f.ws, weakeningEdits)
	must(t, os.Remove(filepath.Join(f.ws, "pkg", "b_test.go")))
	out, err := harvest.Harvest(livewait.Context(t), f.request(t))
	if err != nil || out == nil {
		t.Fatalf("harvest = %+v, %v; want the tree recorded: a weakening is information, never a refusal", out, err)
	}
	if got := ref(t, f.clone, outRef); got != string(out.Commit) {
		t.Fatalf("%s at %q, want the recorded commit %s", outRef, got, out.Commit)
	}
	want := []weakeningOf{
		{"Makefile", contract.TestWeakeningKindTestConfig, ""},
		{"pkg/a_test.go", contract.TestWeakeningKindDeletedTest, "TestTwo"},
		{"pkg/b_test.go", contract.TestWeakeningKindDeletedFile, ""},
		{"pkg/c_test.go", contract.TestWeakeningKindFewerAssertions, ""},
		{"pkg/s_test.go", contract.TestWeakeningKindAddedSkip, "TestS"},
		{"py/test_mod.py", contract.TestWeakeningKindAddedSkip, ""},
		{"web/app.test.ts", contract.TestWeakeningKindAddedSkip, ""},
	}
	var got []weakeningOf
	for _, w := range out.TestWeakening {
		g := weakeningOf{path: string(w.Path), kind: w.Kind}
		if i := slices.IndexFunc(want, func(x weakeningOf) bool { return x.path == g.path && x.kind == g.kind }); i >= 0 && want[i].name != "" {
			if w.Name == nil {
				t.Errorf("%s %s names no test, want %s", w.Path, w.Kind, want[i].name)
			} else {
				g.name = *w.Name
			}
		}
		got = append(got, g)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("test weakening %+v, want %+v", got, want)
	}
	for _, w := range out.TestWeakening {
		if w.Detail != nil && *w.Detail == "" {
			t.Errorf("%s %s has an empty detail, want null or text", w.Path, w.Kind)
		}
	}
}

// A change that weakens nothing, a new test beside a code edit, records no test weakening.
func TestHarvestOfAChangeThatKeepsTheTestsNamesNoWeakening(t *testing.T) {
	f := newFixture(t, testFiles)
	writeFiles(t, f.ws, map[string]string{"pkg/f.go": weakeningEdits["pkg/f.go"], "pkg/new_test.go": weakeningEdits["pkg/new_test.go"]})
	out, err := harvest.Harvest(livewait.Context(t), f.request(t))
	if err != nil || out == nil {
		t.Fatalf("harvest = %+v, %v; want the tree recorded", out, err)
	}
	if out.TestWeakening != nil {
		t.Fatalf("test weakening %+v, want none", out.TestWeakening)
	}
}
