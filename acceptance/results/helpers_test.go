package results_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/jcs"
	"github.com/Shiftuia/faro/resultschema"
)

const (
	triageFile   = "result.triage.v1.json"
	triageID     = "faro/result.triage.v1"
	triageSchema = "schemas/" + triageFile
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

func read(t testing.TB, path string) []byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	must(t, err)
	return raw
}

// second is the fixture work type triage as the loader takes it: its declaration and its own result schema.
func second(t testing.TB) map[string][]byte {
	t.Helper()
	return map[string][]byte{
		"triage.json": read(t, filepath.Join("testdata", "second", "triage.json")),
		triageSchema:  read(t, filepath.Join("testdata", "second", "schemas", triageFile)),
	}
}

// edited decodes raw, lets edit change it and encodes it again.
func edited(t testing.TB, raw []byte, edit func(map[string]any)) []byte {
	t.Helper()
	var doc map[string]any
	must(t, json.Unmarshal(raw, &doc))
	edit(doc)
	out, err := json.Marshal(doc)
	must(t, err)
	return out
}

// object is v as a JSON object, failing the test when it is not one.
func object(t testing.TB, v any) map[string]any {
	t.Helper()
	m, ok := v.(map[string]any)
	if !ok {
		t.Fatalf("%v is not a JSON object", v)
	}
	return m
}

// digest is the SHA-256 of raw's RFC 8785 canonical form, in hex.
func digest(t testing.TB, raw []byte) string {
	t.Helper()
	canonical, err := jcs.CanonicalJSON(raw)
	must(t, err)
	sum := sha256.Sum256(canonical)
	return hex.EncodeToString(sum[:])
}

// canonical is raw's RFC 8785 canonical form, so two documents compare by value.
func canonical(t testing.TB, raw []byte) string {
	t.Helper()
	out, err := jcs.CanonicalJSON(raw)
	must(t, err)
	return string(out)
}

func parseTriage(t testing.TB) *resultschema.Schema {
	t.Helper()
	s, err := resultschema.Parse(triageFile, second(t)[triageSchema])
	must(t, err)
	return s
}

func parseResearch(t testing.TB) *resultschema.Schema {
	t.Helper()
	const file = "result.research.v2.json"
	s, err := resultschema.Parse(file, shipped.Schemas(t)["schemas/"+file])
	must(t, err)
	return s
}
