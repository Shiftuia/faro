package acceptance_test

// Amendment 1e: findings of docs/archive/reviews/0006-f3-step1-fix-verification.md that need a test (R2-1, R2-2, R2-4).
// R2-3 is in source_test.go (coreTimeSymbols), R2-11 in tooling_test.go (check.sh exempts untracked tests).

import (
	"go/ast"
	"go/token"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract/decode"
	"gopkg.in/yaml.v3"
)

// TestEndpointFormatOnDisk: the endpoint rule lives in the single-source schema, not in the decoder:
// common.v1.json#/$defs/endpoint carries `"format": "faro-endpoint"` on disk. Spec: review 0006 R2-1; NFR-2.
func TestEndpointFormatOnDisk(t *testing.T) {
	if f := dig(loadSchemas(t)["common.v1.json"], "$defs", "endpoint", "format"); f != "faro-endpoint" {
		t.Errorf("common.v1.json#/$defs/endpoint format = %v, want faro-endpoint", f)
	}
}

// TestDecoderCompilesTheSchemasOnDisk: the decoder compiles exactly the schemas on disk, without rewriting them in
// memory (review 0006 R2-1: a format patched in by def name made the schema and the decoder disagree).
//   - decode.SchemaDocuments() returns, for every faro schema file ("common.v1.json") and every vendored hostres file
//     ("hostres/v1/<name>"), the document value the compiler received. Each equals the file on disk; for faro files
//     the root `$id` alone may differ (absolutised so file-name $refs resolve, as these tests do too).
//   - No non-test file of contract/decode assigns to, or deletes, a map member named by a string literal other than
//     "$id".
//
// Spec: review 0006 R2-1; NFR-2 (one source); ADR-0003 §7.
func TestDecoderCompilesTheSchemasOnDisk(t *testing.T) {
	docs := decode.SchemaDocuments()
	want := map[string]any{}
	for name, doc := range loadSchemas(t) {
		want[name] = doc
	}
	for name, doc := range loadVendored(t) {
		want["hostres/v1/"+name] = doc
	}
	if got, exp := slices.Sorted(maps.Keys(docs)), slices.Sorted(maps.Keys(want)); !slices.Equal(got, exp) {
		t.Errorf("decode.SchemaDocuments() files\n got %v\nwant %v", got, exp)
	}
	for _, name := range slices.Sorted(maps.Keys(want)) {
		got, ok := docs[name]
		if !ok {
			continue
		}
		exp := want[name]
		if !strings.HasPrefix(name, "hostres/") {
			exp = deepCopy(exp)
			g := deepCopy(got)
			delete(object(exp), "$id")
			delete(object(g), "$id")
			got = g
		}
		if d := jsonDiff("", exp, got, nil); d != "" {
			t.Errorf("the decoder compiles %s differently from the file on disk: %s", name, d)
		}
	}
	for rel, f := range goFiles(t, "contract/decode", false) {
		ast.Inspect(f, func(n ast.Node) bool {
			var keys []ast.Expr
			switch x := n.(type) {
			case *ast.AssignStmt:
				for _, l := range x.Lhs {
					if ix, ok := l.(*ast.IndexExpr); ok {
						keys = append(keys, ix.Index)
					}
				}
			case *ast.CallExpr:
				if id, ok := x.Fun.(*ast.Ident); ok && id.Name == "delete" && len(x.Args) == 2 {
					keys = append(keys, x.Args[1])
				}
			}
			for _, k := range keys {
				if lit, ok := k.(*ast.BasicLit); ok && lit.Kind == token.STRING {
					if s, _ := strconv.Unquote(lit.Value); s != "$id" {
						t.Errorf("%s writes map member %q; the decoder must compile the schemas as they are on disk", rel, s)
					}
				}
			}
			return true
		})
	}
}

// regexLintKeys are golangci-lint keys whose values are regular expressions.
var regexLintKeys = []string{"path", "path-except", "paths", "paths-except", "text", "source", "exclude", "exclude-rules"}

// TestLintConfigHasNoRegexExclusions: .golangci.yml (parsed as YAML) has no exclusion rule with a regex value: no
// path, path-except, paths, paths-except, text or source key below `exclusions` or `issues`, and no `exclude` or
// `exclude-rules`. NFR-19 holds for the lint config too; an acceptance defect is fixed in acceptance, not excluded.
// Spec: review 0006 R2-2; AGENTS.md (no regex anywhere); NFR-19.
func TestLintConfigHasNoRegexExclusions(t *testing.T) {
	var name string
	var data []byte
	for _, c := range []string{".golangci.yml", ".golangci.yaml"} {
		if b, err := os.ReadFile(filepath.Join(repoRoot, c)); err == nil {
			name, data = c, b
			break
		}
	}
	if name == "" {
		t.Fatal("no .golangci.yml or .golangci.yaml at the module root")
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		t.Fatalf("%s does not parse: %v", name, err)
	}
	walkYAML(&doc, "", func(path string, k, _ *yaml.Node) {
		inExclusions := strings.Contains(path, " > exclusions") || strings.HasPrefix(path, " > issues")
		if slices.Contains(regexLintKeys, k.Value) && (inExclusions || k.Value == "exclude-rules" || k.Value == "exclude") {
			t.Errorf("%s:%d: %s > %s takes a regular expression (NFR-19)", name, k.Line, path, k.Value)
		}
	})
}

// isDecimal reports whether rt (after pointers) is contract.Decimal, found by package path and name (the brief
// fixes that type; which fields use it is computed from the schemas).
func isDecimal(rt reflect.Type) bool {
	rt = derefType(rt)
	return rt != nil && rt.PkgPath() == contractPkg && rt.Name() == "Decimal"
}

// numberWalk pairs a schema node with the Go type that decodes it and checks that every `type: number` node maps to
// contract.Decimal. It follows faro $refs, non-null anyOf/oneOf branches, properties (by JSON member name),
// items and additionalProperties; hostres $ids are skipped (hostres types). loc is "<file>#<pointer>" of node.
type numberWalk struct {
	t                 *testing.T
	schemas, vendored map[string]any
	seen, reached     map[string]bool
}

func (w *numberWalk) walk(file, loc string, node any, rt reflect.Type) {
	m := object(node)
	if m == nil || rt == nil {
		return
	}
	seenKey := loc + "|" + rt.String()
	if w.seen[seenKey] {
		return
	}
	w.seen[seenKey] = true
	if ref, ok := m["$ref"].(string); ok {
		if strings.HasPrefix(ref, hostresIDBase) {
			return
		}
		key, target, err := resolveRef(w.schemas, w.vendored, file, ref)
		if err != nil {
			w.t.Errorf("%s: %v", loc, err)
			return
		}
		f, _, _ := strings.Cut(key, "#")
		w.walk(f, key, target, rt)
	}
	for _, union := range []string{"anyOf", "oneOf"} {
		list, _ := m[union].([]any)
		for i, b := range list {
			if dig(b, "type") != "null" {
				w.walk(file, loc+"/"+union+"/"+strconv.Itoa(i), b, rt)
			}
		}
	}
	if hasType(m, "number") {
		w.reached[loc] = true
		if !isDecimal(rt) {
			w.t.Errorf("%s is `type: number` but decodes into %s, not contract.Decimal", loc, rt)
		}
	}
	d := derefType(rt)
	if d == nil {
		return
	}
	if props := object(m["properties"]); props != nil && d.Kind() == reflect.Struct {
		fields := map[string]reflect.Type{}
		for i := range d.NumField() {
			f := d.Field(i)
			name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			if name == "" {
				name = f.Name
			}
			fields[name] = f.Type
		}
		for _, p := range slices.Sorted(maps.Keys(props)) {
			if ft, ok := fields[p]; ok {
				w.walk(file, loc+"/properties/"+p, props[p], ft)
			}
		}
	}
	if items := object(m["items"]); items != nil && (d.Kind() == reflect.Slice || d.Kind() == reflect.Array) {
		w.walk(file, loc+"/items", items, d.Elem())
	}
	if ap := object(m["additionalProperties"]); ap != nil && d.Kind() == reflect.Map {
		w.walk(file, loc+"/additionalProperties", ap, d.Elem())
	}
}

// TestNumberFieldsAreDecimal: every `type: number` node of faro's schemas, found from the schemas (not from Go names),
// decodes into contract.Decimal, which keeps the validated literal exactly. The walk pairs each registry key's schema
// node with the type its decoder returns for every valid document and payload example, and every number node must be
// reached by at least one example. So a new number field becomes Decimal or fails here. Spec: review 0006 R2-4;
// review 0005 R1-1; brief f3-01a ("one representation").
func TestNumberFieldsAreDecimal(t *testing.T) {
	schemas, vendored := loadSchemas(t), loadVendored(t)
	numbers := map[string]bool{}
	for name, doc := range schemas {
		var visit func(node any, ptr string)
		visit = func(node any, ptr string) {
			switch v := node.(type) {
			case map[string]any:
				if hasType(v, "number") && !isPropertyName(ptr) {
					numbers[name+"#"+ptr] = true
				}
				for _, k := range slices.Sorted(maps.Keys(v)) {
					if !strings.HasPrefix(k, "x-") {
						visit(v[k], ptr+"/"+k)
					}
				}
			case []any:
				for i, x := range v {
					visit(x, ptr+"/"+strconv.Itoa(i))
				}
			}
		}
		visit(doc, "")
	}
	if len(numbers) == 0 {
		t.Fatal("no `type: number` node in faro's schemas; the walk is broken")
	}
	w := &numberWalk{t: t, schemas: schemas, vendored: vendored, seen: map[string]bool{}, reached: map[string]bool{}}
	start := func(key string, data []byte) {
		dec, ok := decode.Decoders[key]
		if !ok {
			return
		}
		v, err := dec(data)
		if err != nil || v == nil {
			return // reported by the round-trip tests
		}
		file, ptr, _ := schemaKeyFile(key)
		node, err := resolveKey(schemas, key)
		if err != nil {
			return
		}
		w.walk(file, file+"#"+ptr, node, reflect.TypeOf(v))
	}
	for _, d := range validDocuments(t) {
		start(d.schema, mustMarshal(t, d.instance))
		if d.schema == "faro/event.v1" || d.schema == "faro/command.v1" {
			kind, _ := dig(d.instance, "kind").(string)
			start(d.schema+"#/$defs/payload/"+strings.ReplaceAll(kind, ".", "_"), mustMarshal(t, dig(d.instance, "payload")))
		}
	}
	for _, loc := range slices.Sorted(maps.Keys(numbers)) {
		if !w.reached[loc] {
			t.Errorf("%s is `type: number` but no valid example reaches it; add one so its Go type is checked", loc)
		}
	}
}
