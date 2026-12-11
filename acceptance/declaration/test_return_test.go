package declaration_test

import (
	"strings"
	"testing"
)

// The test return is declared by one edge: test_return on an implementing stage's test_wrong edge to the stage whose
// outputs it protects, a stage that writes the protected paths and answers on test_right back to the implementer.
// A declaration breaking that is refused naming test_return; one whose stages produce test_wrong or test_right with
// no such edge loads, those outcomes then ordinary. INV-3
func TestTestReturnEdgeLoadsOnlyBetweenAnImplementerAndItsTestAuthor(t *testing.T) {
	marked := func(from, on string) func(t *testing.T, d map[string]any) {
		return func(t *testing.T, d map[string]any) {
			for _, e := range d["edges"].([]any) {
				delete(e.(map[string]any), "test_return")
			}
			edgeOf(t, d, from, on)["test_return"] = true
		}
	}
	for _, tc := range []struct {
		name string
		edit func(t *testing.T, d map[string]any)
	}{
		{"on the test author's test_right", marked("write_tests", "test_right")},
		{"on a check's failed edge", func(t *testing.T, d map[string]any) {
			marked("implement", "test_wrong")(t, d)
			edgeOf(t, d, "check", "failed")["test_return"] = true
		}},
		{"to a stage the implementer does not protect", func(t *testing.T, d map[string]any) {
			edgeOf(t, d, "implement", "test_wrong")["to"] = toStage("implement")
		}},
		{"whose test_right does not lead back", func(t *testing.T, d map[string]any) {
			edgeOf(t, d, "write_tests", "test_right")["to"] = toStage("check")
		}},
		{"to a test author without test_right", func(t *testing.T, d map[string]any) {
			stage(t, d, "write_tests")["agent"].(map[string]any)["result_schema"] = "faro/result.dev.v2"
			var edges []any
			for _, e := range d["edges"].([]any) {
				// result.dev.v2 produces neither test_right nor no_tests.
				if m := e.(map[string]any); m["from"] != "write_tests" || (m["on"] != "test_right" && m["on"] != "no_tests") {
					edges = append(edges, e)
				}
			}
			d["edges"] = edges
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// v8, as released, is otherwise valid with the return moved: v9's test author writes protected paths only
			// as the return's target.
			d := releasedDoc(t, "dev.repo", 8)
			tc.edit(t, d)
			if _, err := loadNamed(t, d); err == nil || !strings.Contains(err.Error(), "test_return") {
				t.Fatalf("load = %v, want a refusal naming test_return", err)
			}
		})
	}

	t.Run("outcomes of the same name without the edge", func(t *testing.T) {
		d := shippedDoc(t, "dev.repo-lite")
		stage(t, d, "implement")["agent"].(map[string]any)["result_schema"] = "faro/result.implement.v4"
		d["edges"] = append(d["edges"].([]any), map[string]any{"from": "implement", "on": "test_wrong", "to": toStage("check")},
			map[string]any{"from": "implement", "on": "rerun", "to": toStage("check")})
		decls, err := loadNamed(t, d)
		must(t, err)
		for _, e := range decls[0].Decl.Edges {
			if e.TestReturn {
				t.Fatalf("edge %s.%s declares the test return", e.From, e.On)
			}
		}
	})
}
