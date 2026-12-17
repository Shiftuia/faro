package acceptance_test

// The contract test: every example under contracts/examples/ and every work-type declaration
// goes through the strict decoder that decode.Decoders registers for its schema. Valid documents decode into a
// generated type and re-encode to semantically equal JSON; invalid examples are rejected. These replace check 3
// (and the schema half of check 4) of scripts/validate_contracts.py.

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract/decode"
)

// requiredKeys computes the registry keys the contract needs, from the repository files:
//  1. the $id of every contracts/*.json whose root is `type: object` (a message or record);
//  2. the `schema` of every example;
//  3. every request and response body schema of contracts/api.v1.yaml;
//  4. every event and command payload def (`$defs/payload/<kind>`);
//  5. the broker observation in common.v1.
func requiredKeys(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{} // key -> why
	schemas := loadSchemas(t)
	for _, name := range slices.Sorted(maps.Keys(schemas)) {
		if dig(schemas[name], "type") == "object" {
			out[faroIDPrefix+strings.TrimSuffix(name, ".json")] = "root of " + name
		}
	}
	for _, ex := range loadExamples(t) {
		out[ex.schema] = "schema of examples/" + ex.name
	}
	for _, r := range openAPIRefs(t) {
		if r.body {
			out[r.key] = fmt.Sprintf("api.v1.yaml line %d", r.line)
		}
	}
	for _, file := range []string{"event.v1.json", "command.v1.json"} {
		for kind := range object(dig(schemas[file], "$defs", "payload")) {
			out[faroIDPrefix+strings.TrimSuffix(file, ".json")+"#/$defs/payload/"+kind] = "payload def of " + file
		}
	}
	out["faro/common.v1#/$defs/broker_observation"] = "Faro capacity observation"
	return out
}

// TestRegistryCoversTheContract: decode.Decoders has a non-nil decoder for every required key, and every key it
// has names an existing schema node.
func TestRegistryCoversTheContract(t *testing.T) {
	want := requiredKeys(t)
	if len(want) == 0 {
		t.Fatal("computed no required key; the key computation is broken")
	}
	for _, key := range slices.Sorted(maps.Keys(want)) {
		if dec, ok := decode.Decoders[key]; !ok || dec == nil {
			t.Errorf("decode.Decoders has no decoder for %q (%s)", key, want[key])
		}
	}
	schemas := loadSchemas(t)
	for _, key := range slices.Sorted(maps.Keys(decode.Decoders)) {
		if _, err := resolveKey(schemas, key); err != nil {
			t.Errorf("decode.Decoders key %q names no schema node: %v", key, err)
		}
	}
}

// TestExamplesAreWellFormed: every example is {schema, valid, why?, instance} or a variant {schema, valid, why?,
// base, patch}; the file name ends in .invalid.json exactly when valid is false; a variant's base is a valid,
// non-variant example; the schema key names a schema node.
func TestExamplesAreWellFormed(t *testing.T) {
	schemas := loadSchemas(t)
	byName := map[string]example{}
	for _, ex := range loadExamples(t) {
		byName[ex.name] = ex
	}
	for _, ex := range byName {
		for k := range ex.doc {
			if !slices.Contains([]string{"schema", "valid", "why", "instance", "base", "patch"}, k) {
				t.Errorf("examples/%s: unknown member %q", ex.name, k)
			}
		}
		if _, isBool := ex.doc["valid"].(bool); !isBool {
			t.Errorf("examples/%s: valid is not a boolean", ex.name)
		}
		if strings.HasSuffix(ex.name, ".invalid.json") == ex.valid {
			t.Errorf("examples/%s: file name and `valid` (%v) disagree", ex.name, ex.valid)
		}
		_, hasInstance := ex.doc["instance"]
		_, hasPatch := ex.doc["patch"]
		if (ex.base == "") != (hasInstance && !hasPatch) {
			t.Errorf("examples/%s: want either instance, or base and patch", ex.name)
		}
		if ex.base != "" {
			if b, ok := byName[ex.base]; !ok || !b.valid || b.base != "" {
				t.Errorf("examples/%s: base %s must be a valid, non-variant example", ex.name, ex.base)
			}
		}
		if _, err := resolveKey(schemas, ex.schema); err != nil {
			t.Errorf("examples/%s: %v", ex.name, err)
		}
	}
}

// TestValidDocumentsDecodeAndRoundTrip: each valid example and work-type declaration decodes with its strict
// decoder into a generated type, json.Marshal of the result is semantically equal to the input (jsonDiff), and the
// decoder accepts its own output.
func TestValidDocumentsDecodeAndRoundTrip(t *testing.T) {
	defaults := schemaDefaults(t)
	typeOf := map[reflect.Type]string{}
	for _, d := range validDocuments(t) {
		t.Run(d.id, func(t *testing.T) {
			dec := decoderFor(t, d.schema)
			in := mustMarshal(t, d.instance)
			v, err := dec(in)
			if err != nil {
				t.Fatalf("the strict decoder rejects a valid document: %v", err)
			}
			if rt := checkGeneratedType(t, v); rt != nil {
				if prev, seen := typeOf[rt]; seen && prev != d.schema {
					t.Errorf("%s and %s decode into the same type %s; each schema has its own type", prev, d.schema, rt)
				}
				typeOf[rt] = d.schema
			}
			out := mustMarshal(t, v)
			got, err := parseJSON(out)
			if err != nil {
				t.Fatalf("json.Marshal of the decoded value is not one JSON value: %v", err)
			}
			if diff := jsonDiff("", d.instance, got, defaults); diff != "" {
				t.Errorf("re-encoded JSON differs from the input: %s\ninput:  %s\noutput: %s", diff, truncate(string(in)), truncate(string(out)))
			}
			if _, err := dec(out); err != nil {
				t.Errorf("the decoder rejects its own output: %v", err)
			}
		})
	}
}

// TestInvalidExamplesRejected: every *.invalid.json example is rejected by its strict decoder, with an error of
// at most 256 bytes. None is exempt.
func TestInvalidExamplesRejected(t *testing.T) {
	n := 0
	for _, ex := range loadExamples(t) {
		if ex.valid {
			continue
		}
		n++
		t.Run(ex.name, func(t *testing.T) {
			expectReject(t, decoderFor(t, ex.schema), ex.data(t), "an invalid example ("+ex.why+")")
		})
	}
	if n == 0 {
		t.Fatal("no invalid examples")
	}
}

// TestPayloadsDecodeByKind: the payload of every valid event and command example decodes with the payload decoder
// of its kind (`kind` with dots as underscores) and round-trips. The store validates payload_json
// columns with these (db/migrations/0001_init.sql `-- schema:` comments). A payload in the unknown form is history a
// store migration kept whole because today's payload schema refuses it: the envelope reads it, its kind's payload
// decoder does not.
func TestPayloadsDecodeByKind(t *testing.T) {
	defaults := schemaDefaults(t)
	n := 0
	for _, ex := range loadExamples(t) {
		if !ex.valid || (ex.schema != "faro/event.v1" && ex.schema != "faro/command.v1") {
			continue
		}
		kind, _ := dig(ex.instance, "kind").(string)
		payload := dig(ex.instance, "payload")
		if _, unknownForm := object(payload)["unknown_form"]; unknownForm {
			continue
		}
		key := ex.schema + "#/$defs/payload/" + strings.ReplaceAll(kind, ".", "_")
		n++
		t.Run(ex.name, func(t *testing.T) {
			dec := decoderFor(t, key)
			v, err := dec(mustMarshal(t, payload))
			if err != nil {
				t.Fatalf("%s rejects the payload of a valid example: %v", key, err)
			}
			checkGeneratedType(t, v)
			got := mustParseJSON(t, "output", mustMarshal(t, v))
			if diff := jsonDiff("", payload, got, defaults); diff != "" {
				t.Errorf("payload does not round-trip: %s", diff)
			}
		})
	}
	if n == 0 {
		t.Fatal("no event or command examples")
	}
}

// TestFaroSchemasOwnTheirVocabulary keeps hostres schema identities at the adapter.
func TestFaroSchemasOwnTheirVocabulary(t *testing.T) {
	for name, doc := range loadSchemas(t) {
		walkSchema(doc, "", func(path, key string, value any) {
			if ref, ok := value.(string); ok && key == "$ref" && strings.HasPrefix(ref, hostresIDBase) {
				t.Errorf("%s%s refers to adapter schema %s", name, path, ref)
			}
		})
	}
}

// checkGeneratedType returns the Faro-owned named type behind a decoded value.
func checkGeneratedType(t *testing.T, v any) reflect.Type {
	t.Helper()
	if v == nil {
		t.Errorf("the decoder returned nil and no error")
		return nil
	}
	rv := reflect.ValueOf(v)
	rt := rv.Type()
	if rt.Kind() == reflect.Pointer {
		if rv.IsNil() {
			t.Errorf("the decoder returned a nil %s and no error", rt)
			return nil
		}
		rt = rt.Elem()
	}
	if rt.Name() == "" || rt.PkgPath() != contractPkg {
		t.Errorf("decoded value has type %s (package %q); want a named type of %s", rt, rt.PkgPath(), contractPkg)
		return nil
	}
	return rt
}

func derefType(rt reflect.Type) reflect.Type {
	for rt != nil && rt.Kind() == reflect.Pointer {
		rt = rt.Elem()
	}
	return rt
}

// hostresFixture is one file of the pinned hostres module's contracts/examples/<dir>/.
type hostresFixture struct {
	dir, name string
	data      []byte
	invalid   bool
}

// hostresFixtures lists the fixtures of one hostres examples directory ("" = all), read from the module cache copy
// of the pinned hostres module (hostresModuleDir).
func hostresFixtures(t *testing.T, dir string) []hostresFixture {
	t.Helper()
	root := filepath.Join(hostresModuleDir(t), "contracts", "examples")
	dirs, err := os.ReadDir(root)
	if err != nil {
		t.Fatalf("read hostres fixtures: %v", err)
	}
	var out []hostresFixture
	for _, d := range dirs {
		if !d.IsDir() || (dir != "" && d.Name() != dir) {
			continue
		}
		files, err := os.ReadDir(filepath.Join(root, d.Name()))
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range files {
			if f.IsDir() || !strings.HasSuffix(f.Name(), ".json") {
				continue
			}
			data, err := os.ReadFile(filepath.Join(root, d.Name(), f.Name()))
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, hostresFixture{d.Name(), f.Name(), data, strings.HasPrefix(f.Name(), "invalid-")})
		}
	}
	return out
}
