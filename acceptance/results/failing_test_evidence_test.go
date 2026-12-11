package results_test

// Live task 9767 (2026-12-11): integrate's check failed on a load timeout in acceptance/step10, and the implementer
// asked a decision gate whether it might run make check to completion, believing rerun and recheck need its own
// passing check as evidence. They do not: faro's check and integrate stages run the repository's full check
// themselves. faro/result.implement.v6, dev.repo v11's implement schema (task 9877), is result.implement.v5 with only
// its text changed: the same members and bounds, so a rerun or recheck carrying the failing tests and why the failure
// is not the change's (its log lines, the paths the change leaves untouched) and no run of the whole suite fits.

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
)

// loadTimeout is the failed check's lines of a load timeout, as the integrate result's fail lines carry them.
const loadTimeout = "--- FAIL: TestDaemonServesUnderLoad (600.00s)\npanic: test timed out after 10m0s\n" +
	"FAIL\tgithub.com/Shiftuia/faro/acceptance/step10\t600.012s"

// untouched is the reason the failure is not the change's: the timeout's lines and the change's paths, which leave
// the failing package untouched.
const untouched = "A load timeout, not an assertion: panic: test timed out after 10m0s while the host ran two checks. " +
	"The change touches config/work-types/dev.repo.json alone; acceptance/step10 and what it drives are untouched."

func TestImplementV6KeepsV5sShapeWithOnlyItsTextChanged(t *testing.T) {
	v6 := parseShipped(t, "result.implement.v6.json")
	equal(t, "id", v6.ID(), "faro/result.implement.v6")
	if keys, want := v6.RoutingKeys(), []contract.StageOutcome{"done", "blocked", "test_wrong", "rerun", "recheck"}; !slices.Equal(keys, want) {
		t.Fatalf("routing keys %v, want %v", keys, want)
	}
	if v5, v6 := withoutText(t, "result.implement.v5.json"), withoutText(t, "result.implement.v6.json"); v5 != v6 {
		t.Fatalf("result.implement.v6 without its id and descriptions\n%s\nwant result.implement.v5's\n%s", v6, v5)
	}
}

// withoutText is the result schema file (shipped, or kept for a released declaration) as canonical JSON with its $id
// and every string description removed: what a body must hold to fit it.
func withoutText(t *testing.T, file string) string {
	t.Helper()
	var doc any
	must(t, json.Unmarshal(shipped.ResultSchemaFile(t, "schemas/"+file), &doc))
	var strip func(v any)
	strip = func(v any) {
		switch n := v.(type) {
		case map[string]any:
			if _, text := n["description"].(string); text {
				delete(n, "description")
			}
			for _, c := range n {
				strip(c)
			}
		case []any:
			for _, c := range n {
				strip(c)
			}
		}
	}
	strip(doc)
	delete(object(t, doc), "$id")
	raw, err := json.Marshal(doc)
	must(t, err)
	return digest(t, raw) + "\n" + string(raw)
}

func TestRerunAndRecheckNeedOnlyTheFailingTestsAndWhyNotAFullRun(t *testing.T) {
	s := parseShipped(t, "result.implement.v6.json")
	rerun := map[string]any{"failed": loadTimeout, "reran": "Nothing: integrate runs the repository's full check again.",
		"results": untouched}
	recheck := map[string]any{"tests": []any{"./acceptance/step10 TestDaemonServesUnderLoad"},
		"evidence": loadTimeout + "\n" + untouched}
	for _, tc := range []struct {
		status string
		body   map[string]any
	}{
		{"rerun", map[string]any{"test_wrong": nil, "rerun": rerun, "recheck": nil}},
		{"recheck", map[string]any{"test_wrong": nil, "rerun": nil, "recheck": recheck}},
	} {
		t.Run(tc.status, func(t *testing.T) {
			if errs := s.Validate(returnBody(t, tc.status, tc.body), false); len(errs) != 0 {
				t.Fatalf("a %s naming the failing tests and why, with no full run, has violations %+v, want none", tc.status, errs)
			}
		})
	}
}
