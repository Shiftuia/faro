package acceptance_test

// The contract test (ADR-0003 §8; NFR-2): every example under contracts/examples/ and every work-type declaration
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
	"github.com/Shiftuia/hostres/contractv1"
)

// projectionDefs are the common.v1 $defs faro sends to or stores from hostres (contracts/README.md "hostres.v1").
var projectionDefs = []string{"hostres_lease_request", "hostres_lease_ref", "hostres_lease", "hostres_wait", "hostres_event_ref"}

// requiredKeys computes the registry keys the contract needs, from the repository files:
//  1. the $id of every contracts/*.json whose root is `type: object` (a message or record);
//  2. the `schema` of every example;
//  3. every request and response body schema of contracts/api.v1.yaml;
//  4. every event and command payload def (`$defs/payload/<kind>`, ADR-0003 §5);
//  5. the hostres projections and the narrowed request in common.v1 (projectionDefs).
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
	for _, def := range projectionDefs {
		out["faro/common.v1#/$defs/"+def] = "hostres projection (contracts/README.md)"
	}
	return out
}

// TestRegistryCoversTheContract: decode.Decoders has a non-nil decoder for every required key, and every key it
// has names an existing schema node. Spec: ADR-0003 §8 (codegen check), §5 (one type per payload); NFR-2; brief
// f3-01a ("a strict decoder registry like hostres's").
func TestRegistryCoversTheContract(t *testing.T) {
	want := requiredKeys(t)
	if len(want) < 40 {
		t.Fatalf("computed only %d required keys; the key computation is broken", len(want))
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
// non-variant example; the schema key names a schema node. Spec: contracts/README.md (examples);
// validate_contracts.py check 3.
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
// decoder accepts its own output. Spec: ADR-0003 §8 ("round-trip every example"); NFR-2; NFR-4; brief f3-01a
// ("every example round-trips").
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
// at most 256 bytes. None is exempt. Spec: ADR-0003 §8; NFR-4 (fail closed); validate_contracts.py check 3.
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
// of its kind (`kind` with dots as underscores, ADR-0003 §5, F-27) and round-trips. The store validates payload_json
// columns with these (db/migrations/0001_init.sql `-- schema:` comments).
func TestPayloadsDecodeByKind(t *testing.T) {
	defaults := schemaDefaults(t)
	n := 0
	for _, ex := range loadExamples(t) {
		if !ex.valid || (ex.schema != "faro/event.v1" && ex.schema != "faro/command.v1") {
			continue
		}
		kind, _ := dig(ex.instance, "kind").(string)
		payload := dig(ex.instance, "payload")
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

// TestHostresIDsMapToTypesLeaf: every hostres $id that a faro schema references decodes into the hostres model of
// that schema in the validator-free leaf contractv1/types, not a faro copy (X-10: vendored, never mirrored). For each
// referenced hostres schema, the type contractv1.Decoders returns for it (an alias of the leaf type, so its package
// is contractv1/types) is reachable from a type some faro decoder returns; no struct type of the faro contract
// packages has exactly its JSON member names; and no reachable type lives in the validator package contractv1
// itself. Spec: brief f3-01a2 ("faro's hostres $ids map to contractv1/types"); hostres ADR-0003 §1 (models leaf);
// ADR-0003 §8, §11; NFR-6.
func TestHostresIDsMapToTypesLeaf(t *testing.T) {
	refs := map[string]bool{} // hostres schema file names faro references
	for _, doc := range loadSchemas(t) {
		walkSchema(doc, "", func(_, key string, value any) {
			if s, ok := value.(string); ok && key == "$ref" && strings.HasPrefix(s, hostresIDBase) {
				name, _, _ := strings.Cut(strings.TrimPrefix(s, hostresIDBase), "#")
				refs[name] = true
			}
		})
	}
	if len(refs) == 0 {
		t.Fatal("no faro schema references a hostres $id")
	}
	reach := map[reflect.Type]bool{}
	for _, d := range validDocuments(t) {
		if v, err := decoderFor(t, d.schema)(mustMarshal(t, d.instance)); err == nil && v != nil {
			reachableTypes(reflect.TypeOf(v), reach)
		}
	}
	for rt := range reach {
		if rt.PkgPath() == hostresValidator {
			t.Errorf("faro decodes into %s from the validator package %s; map hostres $ids to %s", rt, hostresValidator, hostresTypes)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(refs)) {
		hdec, ok := contractv1.Decoders[name]
		if !ok {
			t.Errorf("hostres contractv1.Decoders has no %s", name)
			continue
		}
		var want reflect.Type
		for _, fx := range hostresFixtures(t, strings.TrimSuffix(name, ".schema.json")) {
			if v, err := hdec(fx.data); err == nil {
				want = derefType(reflect.TypeOf(v))
				break
			}
		}
		if want == nil {
			t.Errorf("no hostres fixture of %s decodes; cannot find its model type", name)
			continue
		}
		if want.PkgPath() != hostresTypes {
			t.Errorf("hostres decodes %s into %s (package %s), not into the leaf %s; the pin lacks the types leaf", name, want, want.PkgPath(), hostresTypes)
		}
		if !reach[want] {
			t.Errorf("hostres %s is $ref'd by faro, but no faro decoder yields its leaf type %s", name, want)
		}
		fields := jsonFieldNames(want)
		for rt := range reach {
			if strings.HasPrefix(rt.PkgPath(), contractPkg) && rt.Kind() == reflect.Struct && slices.Equal(jsonFieldNames(rt), fields) {
				t.Errorf("faro type %s mirrors hostres %s (same members %v); map the $id to %s instead", rt, want, fields, hostresTypes)
			}
		}
	}
}

// checkGeneratedType asserts that a decoded value is a non-nil value of a named type declared in the faro contract
// package (or, for a hostres $id, in the hostres leaf contractv1/types); a pointer to one is fine. It returns that type.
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
	if rt.Name() == "" || (rt.PkgPath() != contractPkg && rt.PkgPath() != hostresTypes) {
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

// reachableTypes adds rt and every named type reachable through its fields, elements and pointers.
func reachableTypes(rt reflect.Type, seen map[reflect.Type]bool) {
	rt = derefType(rt)
	if rt == nil || seen[rt] {
		return
	}
	seen[rt] = true
	k := rt.Kind() // if-chain, not a switch: reflect.Kind is an enum for the exhaustive linter
	if k == reflect.Slice || k == reflect.Array {
		reachableTypes(rt.Elem(), seen)
	}
	if k == reflect.Map {
		reachableTypes(rt.Key(), seen)
		reachableTypes(rt.Elem(), seen)
	}
	if k == reflect.Struct {
		for i := range rt.NumField() {
			reachableTypes(rt.Field(i).Type, seen)
		}
	}
}

// jsonFieldNames returns the sorted JSON member names of a struct type (json tag name, else the field name).
func jsonFieldNames(rt reflect.Type) []string {
	if rt.Kind() != reflect.Struct {
		return nil
	}
	var out []string
	for i := range rt.NumField() {
		f := rt.Field(i)
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name == "-" {
			continue
		}
		if name == "" {
			name = f.Name
		}
		out = append(out, name)
	}
	slices.Sort(out)
	return out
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
