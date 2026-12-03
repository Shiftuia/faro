package declaration_test

import (
	"encoding/json"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/worktype"
)

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func equal[T comparable](t testing.TB, what string, got, want T) {
	t.Helper()
	if got != want {
		t.Fatalf("%s = %v, want %v", what, got, want)
	}
}

// research is the shipped research declaration as a generic JSON document, a fresh copy on every call.
func research(t testing.TB) map[string]any {
	t.Helper()
	var d map[string]any
	must(t, json.Unmarshal(shipped.WorkType(t, "research"), &d))
	return d
}

func encode(t testing.TB, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	must(t, err)
	return raw
}

// load runs the work-type loader over d with the shipped result schemas.
func load(t testing.TB, d map[string]any) ([]worktype.Declaration, error) {
	t.Helper()
	return worktype.Load(shipped.WithSchemas(t, map[string][]byte{"research.json": encode(t, d)}))
}

// stage is the declaration's stage with id, failing the test when there is none.
func stage(t testing.TB, d map[string]any, id string) map[string]any {
	t.Helper()
	for _, s := range d["stages"].([]any) {
		if m := s.(map[string]any); m["id"] == id {
			return m
		}
	}
	t.Fatalf("no stage %s", id)
	return nil
}

func intake(d map[string]any) map[string]any { return d["intake"].(map[string]any) }

func agent(t testing.TB, d map[string]any) map[string]any {
	t.Helper()
	return stage(t, d, "execute")["agent"].(map[string]any)
}

func workspace(t testing.TB, d map[string]any) map[string]any {
	t.Helper()
	return agent(t, d)["workspace"].(map[string]any)
}

// copyJSON is a deep copy of v through JSON.
func copyJSON(t testing.TB, v any) any {
	t.Helper()
	var out any
	must(t, json.Unmarshal(encode(t, v), &out))
	return out
}
