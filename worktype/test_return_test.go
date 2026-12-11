package worktype

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// devRepoFiles is the shipped dev.repo declaration, with its stage's input_from rewritten by edit, and the
// three result schemas it names.
func devRepoFiles(t *testing.T, edit func(stages map[string]map[string]any)) map[string][]byte {
	t.Helper()
	dir := filepath.Join("..", "config", "work-types")
	raw, err := os.ReadFile(filepath.Join(dir, "dev.repo.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	stages := map[string]map[string]any{}
	var names []string
	for _, s := range doc["stages"].([]any) {
		m := s.(map[string]any)
		stages[m["id"].(string)] = m
		if a, ok := m["agent"].(map[string]any); ok {
			names = append(names, strings.TrimPrefix(a["result_schema"].(string), "faro/"))
		}
	}
	edit(stages)
	if raw, err = json.Marshal(doc); err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{"dev.repo.json": raw}
	for _, name := range names {
		schema, err := os.ReadFile(filepath.Join(dir, "schemas", name+".json"))
		if err != nil {
			t.Fatal(err)
		}
		files["schemas/"+name+".json"] = schema
	}
	return files
}

func TestTestReturnNeedsEachSideToReadTheOthersOutput(t *testing.T) {
	for name, edit := range map[string]func(map[string]map[string]any){
		"author without the implementer": func(s map[string]map[string]any) { s["write_tests"]["input_from"] = []any{"write_tests"} },
		"author without itself":          func(s map[string]map[string]any) { s["write_tests"]["input_from"] = []any{"implement"} },
		"implementer without the author": func(s map[string]map[string]any) {
			s["implement"]["input_from"] = []any{"check", "review", "implement"}
		},
		"implementer without itself": func(s map[string]map[string]any) {
			s["implement"]["input_from"] = []any{"write_tests", "check", "review"}
		},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Load(devRepoFiles(t, edit)); err == nil || !strings.Contains(err.Error(), "test_return") {
				t.Fatalf("Load = %v, want a refusal naming test_return", err)
			}
		})
	}
	if _, err := Load(devRepoFiles(t, func(map[string]map[string]any) {})); err != nil {
		t.Fatalf("shipped dev.repo: %v", err)
	}
}

func TestTestReturnNeedsBothAnswersToGoStraightBackUnbounded(t *testing.T) {
	for _, outcome := range []string{"done", "test_right"} {
		t.Run(outcome, func(t *testing.T) {
			files := devRepoFiles(t, func(map[string]map[string]any) {})
			var doc map[string]any
			if err := json.Unmarshal(files["dev.repo.json"], &doc); err != nil {
				t.Fatal(err)
			}
			for _, e := range doc["edges"].([]any) {
				m := e.(map[string]any)
				if m["from"] == "write_tests" && m["on"] == outcome {
					m["max_traversals"] = 1
					m["exhausted"] = map[string]any{"gate": "failure", "end": nil}
				}
			}
			raw, err := json.Marshal(doc)
			if err != nil {
				t.Fatal(err)
			}
			files["dev.repo.json"] = raw
			if _, err := Load(files); err == nil || !strings.Contains(err.Error(), "test_return") {
				t.Fatalf("Load = %v, want a refusal naming test_return", err)
			}
		})
	}
}
