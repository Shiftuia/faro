package shipped

import (
	"encoding/json"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// ResearchSchema is the result schema the shipped research declaration names for its execute stage.
const ResearchSchema = contract.OutputContract("faro/result.research.v2")

// researchDone is a research result that fits ResearchSchema and routes done.
const researchDone = `{
  "status": "done",
  "title": "hostres reclaim after restart",
  "summary": "Reclaim runs in two phases. Leases survive a daemon restart.",
  "document_md": "# Reclaim\n\n1. Phase A ...",
  "sources": [{"kind": "repo_path", "ref": "docs/adr/0001-hostres-architecture.md", "note": "§8"}],
  "findings": [{"finding": "No grant before phase B commits.", "evidence": "§8", "confidence": "high"}],
  "open_questions": [],
  "question": null
}`

// ResearchDone decodes a research result that fits ResearchSchema and routes done into T.
func ResearchDone[T any](t testing.TB) T {
	t.Helper()
	var out T
	if err := json.Unmarshal([]byte(researchDone), &out); err != nil {
		t.Fatalf("research result fixture: %v", err)
	}
	return out
}

// schemasDir is the shipped result schemas' directory under config/work-types.
const schemasDir = "schemas"

// Schemas are the shipped result schemas the research declaration names, keyed "schemas/<file>" as the work-type
// loader takes them. The loader refuses a schema no declaration names, so a fixture holding research alone takes
// these; AllSchemas are every shipped one.
func Schemas(t testing.TB) map[string][]byte {
	t.Helper()
	return SchemasOf(t, "research")
}

// SchemasOf are the shipped result schemas the shipped declaration name names, keyed as Schemas are.
func SchemasOf(t testing.TB, name string) map[string][]byte {
	t.Helper()
	var decl struct {
		Stages []struct {
			Agent *struct {
				ResultSchema string `json:"result_schema"`
			} `json:"agent"`
		} `json:"stages"`
	}
	if err := json.Unmarshal(WorkType(t, name), &decl); err != nil {
		t.Fatalf("%s declaration: %v", name, err)
	}
	all := AllSchemas(t)
	files := make(map[string][]byte)
	for _, s := range decl.Stages {
		if s.Agent == nil {
			continue
		}
		key := path.Join(schemasDir, strings.TrimPrefix(s.Agent.ResultSchema, "faro/")+".json")
		raw, ok := all[key]
		if !ok {
			t.Fatalf("%s names %s, which is not shipped", name, s.Agent.ResultSchema)
		}
		files[key] = raw
	}
	return files
}

// AllSchemas are every shipped result schema, keyed "schemas/<file>".
func AllSchemas(t testing.TB) map[string][]byte {
	t.Helper()
	dir := filepath.Join(WorkTypesDir(t), schemasDir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	files := make(map[string][]byte, len(entries))
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".json") && entry.Type().IsRegular() {
			files[path.Join(schemasDir, entry.Name())] = Read(t, "config/work-types/schemas/"+entry.Name())
		}
	}
	return files
}

// WithSchemas returns declarations plus the shipped result schemas, for a test that loads a declaration of its
// own; a key already in declarations wins.
func WithSchemas(t testing.TB, declarations map[string][]byte) map[string][]byte {
	t.Helper()
	out := Schemas(t)
	for name, raw := range declarations {
		out[name] = raw
	}
	return out
}

// WriteWorkTypes writes files, keyed as the work-type loader takes them ("<name>.json", "schemas/<file>"), into
// dir as a work_types_dir, creating dir/schemas when a key needs it.
func WriteWorkTypes(t testing.TB, dir string, files map[string][]byte) {
	t.Helper()
	for name, raw := range files {
		target := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}
