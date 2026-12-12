package worker

import (
	"strings"
	"testing"
)

func fileHunk(path, sign string, lines int) string {
	var b strings.Builder
	b.WriteString("diff --git a/" + path + " b/" + path + "\n--- a/" + path + "\n+++ b/" + path + "\n@@ -1 +1 @@\n")
	for range lines {
		b.WriteString(sign + "row of the file, long enough to count\n")
	}
	return b.String()
}

func TestBudgetPatchSummarisesDeletionsAndNamesWhatDoesNotFit(t *testing.T) {
	t.Parallel()
	var patch strings.Builder
	var names []string
	for _, f := range []struct {
		path, sign string
		lines      int
	}{{"gone/a.txt", "-", 12000}, {"gone/b.txt", "-", 12000}, {"src/main.go", "+", 3}, {"data/big.csv", "+", 40000}} {
		patch.WriteString(fileHunk(f.path, f.sign, f.lines))
		names = append(names, f.path)
	}
	files, err := splitPatch(patch.String(), names)
	if err != nil {
		t.Fatal(err)
	}
	got := budgetPatch(patch.String(), files)
	if len(got) > reviewPatchBudget {
		t.Fatalf("budgeted patch is %d bytes, over the budget %d", len(got), reviewPatchBudget)
	}
	for _, want := range []string{"+++ b/src/main.go\n", "gone/a.txt  +0 -12000\n", "gone/b.txt  +0 -12000\n", "data/big.csv  +40000 -0\n", "omitted for size"} {
		if !strings.Contains(got, want) {
			t.Errorf("budgeted patch lacks %q", want)
		}
	}
	if strings.Contains(got, "row of the file") && strings.Count(got, "row of the file") != 3 {
		t.Error("budgeted patch carries lines of a summarised or omitted file")
	}
}

func TestBudgetPatchKeepsASmallPatchWhole(t *testing.T) {
	t.Parallel()
	patch := fileHunk("gone/a.txt", "-", 5)
	files, err := splitPatch(patch, []string{"gone/a.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if got := budgetPatch(patch, files); got != patch {
		t.Errorf("a patch within the budget changed: %q", got)
	}
}

func TestSplitPatchRefusesNamesThatDoNotMatchTheFiles(t *testing.T) {
	t.Parallel()
	if _, err := splitPatch(fileHunk("a", "+", 1), []string{"a", "b"}); err == nil {
		t.Error("a name list of another length was accepted")
	}
}
