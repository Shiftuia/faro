package resultschema

import (
	"os"
	"path/filepath"
	"testing"
)

const schemasDir = "../config/work-types/schemas"

func shipped(t *testing.T, file string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(schemasDir, file))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func wantBound(t *testing.T, s *Schema, path, keyword string, want int, wantOK bool) {
	t.Helper()
	got, ok := s.Bound(path, keyword)
	if ok != wantOK || got != want {
		t.Errorf("Bound(%q, %q) = %d, %v; want %d, %v", path, keyword, got, ok, want, wantOK)
	}
}

func TestBoundReadsTheEnvelopeQuestionTheSchemaRefers(t *testing.T) {
	s, err := Parse("result.research.v2.json", shipped(t, "result.research.v2.json"))
	if err != nil {
		t.Fatal(err)
	}
	wantBound(t, s, "/question/text", "maxLength", 4000, true)
	wantBound(t, s, "/question/options", "minItems", 1, true)
	wantBound(t, s, "/question/options/2/label", "maxLength", 200, true)
	wantBound(t, s, "/summary", "minLength", 0, false)
}

func TestBoundReadsTheClientOutputSchemaOfAClientResultRun(t *testing.T) {
	output := []byte(`{"type":"object","additionalProperties":false,"required":["tags"],` +
		`"properties":{"tags":{"type":"array","maxItems":3,"items":{"type":"string","maxLength":7}}}}`)
	s, err := ParseWithOutput("result.agent-run.v1.json", shipped(t, "result.agent-run.v1.json"), output)
	if err != nil {
		t.Fatal(err)
	}
	wantBound(t, s, "/output/tags", "maxItems", 3, true)
	wantBound(t, s, "/output/tags/1", "maxLength", 7, true)
	wantBound(t, s, "/declined/reason", "maxLength", 4000, true)
	wantBound(t, s, "", "maxLength", 0, false)
}
