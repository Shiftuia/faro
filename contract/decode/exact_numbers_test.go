package decode

import (
	"bytes"
	"encoding/json"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// exactNumberExample is a contracts/examples document, its schema key and its instance parsed with
// every number kept as its literal.
type exactNumberExample struct {
	schema   string
	instance map[string]any
}

func loadExactNumberExample(t *testing.T, name string) exactNumberExample {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "contracts", "examples", name))
	if err != nil {
		t.Fatal(err)
	}
	var wrap struct {
		Schema   string         `json:"schema"`
		Instance map[string]any `json:"instance"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&wrap); err != nil {
		t.Fatalf("parse %s: %v", name, err)
	}
	return exactNumberExample{schema: wrap.Schema, instance: wrap.Instance}
}

// exactNumberMember walks path (member names and array indexes) through a parsed document;
// set, when non-nil, replaces the member found there.
func exactNumberMember(t *testing.T, doc any, path []any, set any) any {
	t.Helper()
	for i, step := range path {
		last := i == len(path)-1
		switch key := step.(type) {
		case string:
			m, ok := doc.(map[string]any)
			if !ok {
				t.Fatalf("%v: no object at %v", path, step)
			}
			if last && set != nil {
				m[key] = set
			}
			doc = m[key]
		case int:
			list, ok := doc.([]any)
			if !ok || key >= len(list) {
				t.Fatalf("%v: no element %d", path, key)
			}
			if last && set != nil {
				list[key] = set
			}
			doc = list[key]
		}
	}
	return doc
}

// decodeWithMember decodes an example with the member at path set to the JSON number literal.
func decodeWithMember(t *testing.T, file string, path []any, literal string) (any, error) {
	t.Helper()
	ex := loadExactNumberExample(t, file)
	exactNumberMember(t, ex.instance, path, json.Number(literal))
	raw, err := json.Marshal(ex.instance)
	if err != nil {
		t.Fatal(err)
	}
	return Decode(ex.schema, raw)
}

var (
	costPath           = []any{"usage", "cost_usd"}
	invocationCostPath = []any{"invocations", 0, "usage", "cost_usd"}
	invocationExitPath = []any{"invocations", 0, "exit_code"}
	failureExitPath    = []any{"payload", "failure", "exit_code"}
	eventExitPath      = []any{"payload", "invocations", 0, "exit_code"}
)

const (
	stageRunExample = "stage-run.research.json"
	limitEndExample = "event.stage-run-ended-failed-limit.json"
)

// A schema-valid cost or exit code survives decode and re-encode with its exact value: a cost is
// no float64 (2^53+1 and 1e400 are kept), and an exit code spans the whole signed int64 range.
// INV-8
func TestSchemaValidNumbersRoundTripExactly(t *testing.T) {
	for _, row := range []struct {
		file    string
		path    []any
		literal string
	}{
		{stageRunExample, costPath, "9007199254740993"},
		{stageRunExample, invocationCostPath, "9007199254740993"},
		{stageRunExample, costPath, "1e400"},
		{stageRunExample, costPath, "0.1"},
		{stageRunExample, invocationExitPath, "-9223372036854775808"},
		{stageRunExample, invocationExitPath, "9223372036854775807"},
		{limitEndExample, failureExitPath, "-9223372036854775808"},
		{limitEndExample, eventExitPath, "-9223372036854775808"},
	} {
		v, err := decodeWithMember(t, row.file, row.path, row.literal)
		if err != nil {
			t.Errorf("%s %v = %s rejected: %v", row.file, row.path, row.literal, err)
			continue
		}
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		var out any
		if err := dec.Decode(&out); err != nil {
			t.Fatal(err)
		}
		got, _ := exactNumberMember(t, out, row.path, nil).(json.Number)
		g, okGot := new(big.Rat).SetString(string(got))
		w, _ := new(big.Rat).SetString(row.literal)
		if !okGot || g.Cmp(w) != 0 {
			t.Errorf("%s %v: %s re-encoded as %q", row.file, row.path, row.literal, got)
		}
	}
}

// One past either end of int64 is refused by the schema itself, which declares the decoder's range
// at every exit code, and never only by the decoder's integer parse.
func TestExitCodeOutsideInt64IsASchemaViolation(t *testing.T) {
	for _, row := range []struct {
		file    string
		path    []any
		literal string
	}{
		{stageRunExample, invocationExitPath, "-9223372036854775809"},
		{stageRunExample, invocationExitPath, "9223372036854775808"},
		{limitEndExample, failureExitPath, "-9223372036854775809"},
		{limitEndExample, eventExitPath, "-9223372036854775809"},
	} {
		_, err := decodeWithMember(t, row.file, row.path, row.literal)
		var violation *jsonschema.ValidationError
		if !errors.As(err, &violation) {
			t.Errorf("%s %v = %s: got %v, want a schema violation", row.file, row.path, row.literal, err)
		}
	}
}
