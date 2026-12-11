package harvest

import (
	"testing"

	"github.com/Shiftuia/faro/contract"
)

func kinds(items []contract.TestWeakening) []contract.TestWeakeningKind {
	var out []contract.TestWeakeningKind
	for _, it := range items {
		out = append(out, it.Kind)
	}
	return out
}

func TestMethodsOfFakeTypesAreNoTestFunctionsAndDoNotMerge(t *testing.T) {
	before := "package p\nfunc (a *A) Close() { assert.True(nil) }\nfunc (b B) Close() {}\nfunc (b B) TestHelper() {}\n"
	after := "package p\nfunc (a *A) Close() { assert.True(nil) }\nfunc (b B) Close() {}\n"
	if got := goChange("p_test.go", before, after); len(got) != 0 {
		t.Fatalf("items %v, want none: a deleted method is no test function", kinds(got))
	}
}

func TestAnAddedSkipDoesNotHideFewerAssertions(t *testing.T) {
	before := "def test_a():\n    assert 1\n    assert 2\n"
	after := "@pytest.mark.skip\ndef test_a():\n    assert 1\n"
	got := kinds(textChange("t.py", before, after, pythonKind))
	if len(got) != 2 || got[0] != contract.TestWeakeningKindAddedSkip || got[1] != contract.TestWeakeningKindFewerAssertions {
		t.Fatalf("kinds %v, want added_skip and fewer_assertions", got)
	}
}

func TestDeletingAScriptWithoutATestRunnerIsNoWeakening(t *testing.T) {
	if _, changed := configChange("scripts/deploy.sh", "echo hi\n", ""); changed {
		t.Fatal("a deleted script that runs no tests is reported")
	}
	if _, changed := configChange("scripts/check.sh", "go test ./...\n", ""); !changed {
		t.Fatal("a deleted script that ran the tests is not reported")
	}
}
