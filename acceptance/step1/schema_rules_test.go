package acceptance_test

// Schema-level rules that replace checks 1, 2, 5 and 8 of scripts/validate_contracts.py, plus the hostres lessons
// that bind faro (brief f3-01a): formats by structure, `uuidv7` for identities, `maximum` on every integer.
// These tests read repository files only; they do not depend on the implementation.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"gopkg.in/yaml.v3"
)

const testIDBase = "https://faro.invalid/" // absolute base the tests give faro's relative $ids when compiling

// refusingRegexp is the regexp engine of every compiler in these tests: any regex keyword fails the compile.
func refusingRegexp(string) (jsonschema.Regexp, error) {
	return nil, errors.New("regex keyword forbidden (NFR-19)")
}

// absolutise rewrites a faro document's relative `$id` ("faro/event.v1") to an absolute URL
// ("https://faro.invalid/faro/event.v1.json") so that cross-file $refs by file name resolve the way
// contracts/README.md describes. The schema itself is unchanged.
func absolutise(t *testing.T, file string, doc any) (string, any) {
	t.Helper()
	cp := deepCopy(doc)
	url := testIDBase + faroIDPrefix + file
	if m := object(cp); m != nil {
		m["$id"] = url
	}
	return url, cp
}

// toSchemaValue converts a parsed document into the representation jsonschema/v6 expects.
func toSchemaValue(t *testing.T, v any) any {
	t.Helper()
	out, err := jsonschema.UnmarshalJSON(bytes.NewReader(mustMarshal(t, v)))
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// faroCompiler returns a draft 2020-12 compiler holding every faro schema and every vendored hostres schema, with a
// refusing regexp engine.
func faroCompiler(t *testing.T) (*jsonschema.Compiler, map[string]string) {
	t.Helper()
	c := jsonschema.NewCompiler()
	c.DefaultDraft(jsonschema.Draft2020)
	c.UseRegexpEngine(refusingRegexp)
	for name, doc := range loadVendored(t) {
		id, _ := dig(doc, "$id").(string)
		if err := c.AddResource(id, toSchemaValue(t, doc)); err != nil {
			t.Fatalf("add vendored %s: %v", name, err)
		}
	}
	urls := map[string]string{}
	for name, doc := range loadSchemas(t) {
		url, abs := absolutise(t, name, doc)
		if err := c.AddResource(url, toSchemaValue(t, abs)); err != nil {
			t.Fatalf("add %s: %v", name, err)
		}
		urls[name] = url
	}
	return c, urls
}

// TestSchemasCompile: every faro schema has `$schema` draft 2020-12 and `$id` faro/<file stem>, and compiles (which
// validates it against the 2020-12 meta-schema and resolves what it references) together with the vendored hostres
// schemas, with a regexp engine that refuses every regex.
func TestSchemasCompile(t *testing.T) {
	c, urls := faroCompiler(t)
	for name, doc := range loadSchemas(t) {
		if got := dig(doc, "$schema"); got != "https://json-schema.org/draft/2020-12/schema" {
			t.Errorf("%s: $schema = %v, want draft 2020-12", name, got)
		}
		if got, want := dig(doc, "$id"), faroIDPrefix+strings.TrimSuffix(name, ".json"); got != want {
			t.Errorf("%s: $id = %v, want %s", name, got, want)
		}
		if _, err := c.Compile(urls[name]); err != nil {
			t.Errorf("%s does not compile: %v", name, err)
		}
	}
	for name, doc := range loadVendored(t) {
		id, _ := dig(doc, "$id").(string)
		if id != hostresIDBase+name {
			t.Errorf("vendored %s: $id = %q, want %s", name, id, hostresIDBase+name)
		}
		if _, err := c.Compile(id); err != nil {
			t.Errorf("vendored %s does not compile: %v", name, err)
		}
	}
}

// TestEveryRefResolves: every $ref in faro's schemas and in the vendored hostres schemas names an existing node
// (local, another faro file by name, or a hostres $id).
func TestEveryRefResolves(t *testing.T) {
	schemas, vendored := loadSchemas(t), loadVendored(t)
	n := 0
	check := func(file string, doc any, vendoredFile bool) {
		walkSchema(doc, "", func(ptr, key string, value any) {
			ref, isString := value.(string)
			if key != "$ref" || !isString || isPropertyName(ptr) {
				return
			}
			n++
			var err error
			if vendoredFile {
				_, _, err = resolveRef(vendored, vendored, file, vendoredRef(ref))
			} else {
				_, _, err = resolveRef(schemas, vendored, file, ref)
			}
			if err != nil {
				t.Errorf("%s%s: $ref %s does not resolve: %v", file, ptr, ref, err)
			}
		})
	}
	for name, doc := range schemas {
		check(name, doc, false)
	}
	for name, doc := range vendored {
		check(name, doc, true)
	}
	if n < 100 {
		t.Errorf("only %d $refs found; the walk is broken", n)
	}
}

// vendoredRef turns a ref inside a hostres file into the local or same-directory form resolveRef understands.
func vendoredRef(ref string) string {
	return strings.TrimPrefix(ref, hostresIDBase)
}

// jsonFilesUnder lists every .json file below a repo directory, recursively (examples, vendored and wire copies
// included).
func jsonFilesUnder(t *testing.T, rel string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(filepath.Join(repoRoot, filepath.FromSlash(rel)), func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(p, ".json") {
			out = append(out, p)
		}
		return err
	})
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return out
}

// TestNoRegexKeyword: no JSON file anywhere under contracts/ (recursively: schemas, vendored hostres, wire copies and
// examples) or config/ uses `pattern` or `patternProperties` (a property that happens to be named so is fine), and
// no mapping of contracts/api.v1.yaml has such a key.
// INV-2
func TestNoRegexKeyword(t *testing.T) {
	files := append(jsonFilesUnder(t, "contracts"), jsonFilesUnder(t, "config")...)
	examples := 0
	for _, p := range files {
		if strings.Contains(filepath.ToSlash(p), "/contracts/examples/") {
			examples++
		}
		walkSchema(mustReadJSONFile(t, p), "", func(ptr, key string, _ any) {
			if (key == "pattern" || key == "patternProperties") && !isPropertyName(ptr) {
				t.Errorf("%s%s: regex keyword %s", p, ptr, key)
			}
		})
	}
	if len(files) < 110 || examples < 70 {
		t.Fatalf("found only %d JSON files (%d examples); the recursive walk is broken", len(files), examples)
	}
	doc := mustParseOpenAPI(t)
	walkYAML(doc, "", func(path string, key, _ *yaml.Node) {
		if (key.Value == "pattern" || key.Value == "patternProperties") && !strings.HasSuffix(path, " > properties") {
			t.Errorf("contracts/api.v1.yaml:%d: regex keyword %s at %s", key.Line, key.Value, path)
		}
	})
}

// knownFormats are the formats the decoders assert, each checked by structure without regex.
// faro-endpoint is faro's own: `unix:///abs/path` or `http://host:port` (common.v1 $defs/endpoint; review 0005 R1-4,
// review 0006 R2-1: declared in the schema on disk, never patched in at runtime).
var knownFormats = map[string]bool{"date-time": true, "uuid": true, "uuidv7": true, "hostname": true, "uri": true, "faro-endpoint": true, "actor-name": true}

// TestSchemaFormatsAreKnown: every `format` in faro's and the vendored schemas is a known structural format.
func TestSchemaFormatsAreKnown(t *testing.T) {
	all := loadSchemas(t)
	maps.Copy(all, loadVendored(t))
	for name, doc := range all {
		walkSchema(doc, "", func(ptr, key string, value any) {
			if key != "format" || isPropertyName(ptr) {
				return
			}
			if f, isString := value.(string); !isString || !knownFormats[f] {
				t.Errorf("%s%s: format %v has no structural check", name, ptr, value)
			}
		})
	}
}

// TestIdentitiesAreUUIDv7InTheSchema: common.v1 $defs/uuid (every Faro id) is
// `format: uuidv7`, and the only `format: uuid` left is a property named boot_id (the kernel's, not minted by faro).
func TestIdentitiesAreUUIDv7InTheSchema(t *testing.T) {
	schemas := loadSchemas(t)
	if f := dig(schemas["common.v1.json"], "$defs", "uuid", "format"); f != "uuidv7" {
		t.Errorf("common.v1.json#/$defs/uuid has format %v, want uuidv7", f)
	}
	for name, doc := range schemas {
		walkSchema(doc, "", func(ptr, key string, value any) {
			if key == "format" && value == "uuid" && !isPropertyName(ptr) && lastPart(ptr) != "boot_id" {
				t.Errorf("%s%s: format uuid; a faro identity is uuidv7 (only boot_id stays uuid)", name, ptr)
			}
		})
	}
}

var maxInt64 = new(big.Int).SetInt64(1<<63 - 1)

func hasType(node map[string]any, typ string) bool {
	switch v := node["type"].(type) {
	case string:
		return v == typ
	case []any:
		return slices.Contains(v, any(typ))
	}
	return false
}

func intValue(v any) (*big.Int, bool) {
	n, ok := v.(json.Number)
	if !ok || !isIntegerNumber(n) {
		return nil, false
	}
	return new(big.Int).SetString(n.String(), 10)
}

// TestEveryIntegerHasMaximum: every schema node whose type includes integer, in faro's and the vendored schemas,
// has an integer `maximum` ≤ 2^63−1, and not below its `minimum`. So every integer fits int64 and SQLite INTEGER.
func TestEveryIntegerHasMaximum(t *testing.T) {
	all := loadSchemas(t)
	maps.Copy(all, loadVendored(t))
	n := 0
	for name, doc := range all {
		var visit func(node any, ptr string)
		visit = func(node any, ptr string) {
			switch v := node.(type) {
			case map[string]any:
				if hasType(v, "integer") && !isPropertyName(ptr) {
					n++
					mx, ok := intValue(v["maximum"])
					switch {
					case !ok:
						t.Errorf("%s%s: integer without an integer maximum", name, ptr)
					case mx.Cmp(maxInt64) > 0:
						t.Errorf("%s%s: maximum %s > 2^63-1", name, ptr, mx)
					default:
						if mn, ok := intValue(v["minimum"]); ok && mn.Cmp(mx) > 0 {
							t.Errorf("%s%s: minimum %s > maximum %s", name, ptr, mn, mx)
						}
					}
				}
				for _, k := range slices.Sorted(maps.Keys(v)) {
					visit(v[k], ptr+"/"+k)
				}
			case []any:
				for i, x := range v {
					visit(x, fmt.Sprintf("%s/%d", ptr, i))
				}
			}
		}
		visit(doc, "")
	}
	if n < 100 {
		t.Errorf("found only %d integer nodes; the walk is broken", n)
	}
}

// TestNoFuturePhaseMachinery: contracts, declarations and DDL hold only the current phase: no contracts/next,
// db/queries/next or config/work-types/next, and db/migrations holds forward migrations numbered 0001, 0002, ...
// without a gap. Phases are retired: an applied migration's bytes never change, so none may declare one.
func TestNoFuturePhaseMachinery(t *testing.T) {
	for _, d := range []string{"contracts/next", "db/queries/next", "config/work-types/next"} {
		if _, err := os.Stat(filepath.Join(repoRoot, d)); err == nil {
			t.Errorf("%s exists (future-phase machinery, G-16)", d)
		}
	}
	for i, rel := range migrationFiles(t) {
		name := filepath.Base(rel)
		if prefix := fmt.Sprintf("%04d_", i+1); !strings.HasPrefix(name, prefix) {
			t.Errorf("migration %d is %s, want a name starting %s", i+1, name, prefix)
		}
		for line := range strings.SplitSeq(string(readRepoFile(t, rel)), "\n") {
			if strings.HasPrefix(line, "-- phase:") {
				t.Errorf("%s declares a retired phase: %q", name, line)
			}
		}
	}
}

// citesProcessID reports the first process id in comment: an AC-n or K-n token, a retired ADR-n id (decisions are
// cited as "ADR NNNN"), or the id of an open change. sqlc copies query comments into Go, and an applied
// migration's bytes can never change, so neither may carry an id that is gone once the change merges.
func citesProcessID(comment string, changes []string) string {
	for _, prefix := range []string{"AC-", "K-", "ADR-"} {
		for from := 0; ; {
			at := strings.Index(comment[from:], prefix)
			if at < 0 {
				break
			}
			at += from
			from = at + len(prefix)
			before := at == 0 || !isIdentByte(comment[at-1])
			if before && from < len(comment) && comment[from] >= '0' && comment[from] <= '9' {
				return prefix + string(comment[from])
			}
		}
	}
	for _, change := range changes {
		if strings.Contains(comment, change) {
			return change
		}
	}
	return ""
}

// TestSQLCommentsCiteNoProcessIDs: no comment in db/migrations or db/queries cites a criterion (AC-n), a known
// defect (K-n), a retired ADR-n or an open change id; doccheck reads only Go and Markdown, so this is the SQL side of its rule.
func TestSQLCommentsCiteNoProcessIDs(t *testing.T) {
	var changes []string
	entries, err := os.ReadDir(filepath.Join(repoRoot, "openspec", "changes"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.IsDir() && e.Name() != "archive" {
			changes = append(changes, e.Name())
		}
	}
	files := migrationFiles(t)
	queries, err := filepath.Glob(filepath.Join(repoRoot, "db", "queries", "*.sql"))
	if err != nil || len(queries) == 0 {
		t.Fatalf("no db/queries/*.sql (%v)", err)
	}
	for _, q := range queries {
		files = append(files, "db/queries/"+filepath.Base(q))
	}
	for _, rel := range files {
		for n, line := range strings.Split(string(readRepoFile(t, rel)), "\n") {
			_, comment, found := strings.Cut(line, "--")
			if !found {
				continue
			}
			if id := citesProcessID(comment, changes); id != "" {
				t.Errorf("%s:%d: comment cites %s; say what the schema or query does instead", rel, n+1, id)
			}
		}
	}
	for comment, want := range map[string]string{
		"x (AC-7).": "AC-7", "K-12 race": "K-1", "TRACK-2 and AC-x": "", "read-only-ui: adds": "read-only-ui",
		"(ADR-0001 §2)": "ADR-0", "ADR 0028": "",
	} {
		if got := citesProcessID(comment, []string{"read-only-ui"}); got != want {
			t.Errorf("citesProcessID(%q) = %q, want %q", comment, got, want)
		}
	}
}

// The OpenAPI checks (validate_contracts.py check 8) are in openapi_test.go.

// ---------------------------------------------------------------- agent-facing profile and wire copy

var profileForbidden = []string{"allOf", "oneOf", "not", "if", "then", "else", "dependentRequired", "dependentSchemas",
	"propertyNames", "unevaluatedProperties", "unevaluatedItems", "prefixItems", "contains", "minContains", "maxContains",
	"minLength", "maxLength", "minimum", "maximum", "exclusiveMinimum", "exclusiveMaximum", "multipleOf", "maxItems",
	"uniqueItems", "minProperties", "maxProperties", "const", "default", "$dynamicRef", "$anchor", "$dynamicAnchor",
	"pattern", "patternProperties"}

var profileFormats = []string{"date-time", "time", "date", "duration", "email", "hostname", "ipv4", "ipv6", "uuid"}

// profileErrors is the agent-facing profile of contracts/README.md (the intersection of the Claude and OpenAI
// structured-output subsets), as validate_contracts.py check 5 implements it.
func profileErrors(doc any) []string {
	var errs []string
	unions, depthMax := 0, 0
	if dig(doc, "type") != "object" || dig(doc, "anyOf") != nil {
		errs = append(errs, "root must be type object without anyOf")
	}
	var visit func(node any, path string, depth int)
	visit = func(node any, path string, depth int) {
		m := object(node)
		if m == nil {
			return
		}
		depthMax = max(depthMax, depth)
		for _, k := range slices.Sorted(maps.Keys(m)) {
			if slices.Contains(profileForbidden, k) {
				errs = append(errs, path+": keyword "+k)
			}
		}
		_, typeIsList := m["type"].([]any)
		_, hasAnyOf := m["anyOf"]
		if typeIsList {
			unions++
		}
		if hasAnyOf {
			unions++
			if _, ok := m["type"]; ok {
				errs = append(errs, path+": anyOf next to type")
			}
			if _, ok := m["properties"]; ok {
				errs = append(errs, path+": anyOf next to properties")
			}
		}
		if hasType(m, "object") {
			if m["additionalProperties"] != false {
				errs = append(errs, path+": object without additionalProperties:false")
			}
			req, _ := stringList(m["required"])
			props := slices.Sorted(maps.Keys(object(m["properties"])))
			slices.Sort(req)
			if !slices.Equal(req, props) {
				errs = append(errs, path+": required != properties")
			}
		}
		if mi, ok := intValue(m["minItems"]); ok && mi.Cmp(big.NewInt(1)) > 0 {
			errs = append(errs, path+": minItems "+mi.String())
		}
		if f, ok := m["format"].(string); ok && !slices.Contains(profileFormats, f) {
			errs = append(errs, path+": format "+f)
		}
		if items, ok := m["enum"].([]any); ok {
			for _, it := range items {
				if object(it) != nil || func() bool { _, l := it.([]any); return l }() {
					errs = append(errs, path+": complex enum value")
				}
			}
		}
		if ref, ok := m["$ref"].(string); ok && !strings.HasPrefix(ref, "#/$defs/") {
			errs = append(errs, path+": non-local $ref "+ref)
		}
		for _, k := range slices.Sorted(maps.Keys(m)) {
			switch k {
			case "properties", "$defs":
				for _, pk := range slices.Sorted(maps.Keys(object(m[k]))) {
					d := depth
					if k == "properties" {
						d++
					}
					visit(object(m[k])[pk], path+"/"+k+"/"+pk, d)
				}
			case "items":
				visit(m[k], path+"/items", depth)
			case "anyOf":
				list, _ := m[k].([]any)
				for i, b := range list {
					visit(b, fmt.Sprintf("%s/anyOf/%d", path, i), depth)
				}
			}
		}
	}
	visit(doc, "", 0)
	if unions > 16 {
		errs = append(errs, fmt.Sprintf("%d union-typed parameters > 16 (Claude limit)", unions))
	}
	if depthMax > 10 {
		errs = append(errs, fmt.Sprintf("nesting depth %d > 10 (OpenAI limit)", depthMax))
	}
	return errs
}

func agentFacing(t *testing.T) []string {
	t.Helper()
	var out []string
	for name, doc := range loadSchemas(t) {
		if dig(doc, "x-faro-agent-facing") == true {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

// TestAgentFacingProfile: each wire copy stays inside the profile, and only agent outputs are marked
// x-faro-agent-facing (Ф3: result.research; delivery is faro-produced).
func TestAgentFacingProfile(t *testing.T) {
	names := agentFacing(t)
	if !slices.Equal(names, []string{"result.research.v1.json"}) {
		t.Errorf("agent-facing schemas = %v, want [result.research.v1.json]", names)
	}
	for _, n := range names {
		wire := mustReadJSONFile(t, filepath.Join(wireDir, n))
		for _, e := range profileErrors(wire) {
			t.Errorf("wire/%s: agent-facing profile: %s", n, e)
		}
	}
}

const researchSchemaName = "result.research.v1.json"

var wireOmittableKeywords = []string{"description", "title", "$comment", "examples", "$schema", "$id", "deprecated", "readOnly", "writeOnly"}
var wirePointerEscaper = strings.NewReplacer("~", "~0", "/", "~1")

// researchBoundPaths reads the generator's table so the test follows its BoundRef entries.
func researchBoundPaths(t *testing.T) map[string]bool {
	t.Helper()
	path := filepath.Join(repoRoot, "internal", "contractgen", "agent_constraints.go")
	file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	var table *ast.CompositeLit
	for node := range ast.Preorder(file) {
		if spec, ok := node.(*ast.ValueSpec); ok && len(spec.Names) == 1 &&
			spec.Names[0].Name == "researchAgentFieldConstraints" && len(spec.Values) == 1 {
			table, _ = spec.Values[0].(*ast.CompositeLit)
			break
		}
	}
	if table == nil {
		t.Fatal("cannot read researchAgentFieldConstraints table")
	}

	paths := map[string]bool{}
	for _, expr := range table.Elts {
		entry, ok := expr.(*ast.CompositeLit)
		if !ok {
			t.Fatal("expected a literal entry in researchAgentFieldConstraints")
		}
		var boundRef ast.Expr
		var wirePath *ast.CompositeLit
		for _, field := range entry.Elts {
			keyValue, ok := field.(*ast.KeyValueExpr)
			if !ok {
				t.Fatal("expected a named field in researchAgentFieldConstraints")
			}
			key, ok := keyValue.Key.(*ast.Ident)
			if !ok {
				t.Fatal("expected a field name in researchAgentFieldConstraints")
			}
			switch key.Name {
			case "BoundRef":
				boundRef = keyValue.Value
			case "WirePath":
				wirePath, _ = keyValue.Value.(*ast.CompositeLit)
			}
		}
		if id, ok := boundRef.(*ast.Ident); boundRef == nil || (ok && id.Name == "nil") {
			continue
		}
		if ref, ok := boundRef.(*ast.UnaryExpr); !ok || ref.Op != token.AND {
			t.Fatal("expected an address expression for BoundRef")
		}
		if wirePath == nil || len(wirePath.Elts) == 0 {
			t.Fatal("expected a literal WirePath for a research constraint with BoundRef")
		}
		parts := make([]string, 0, len(wirePath.Elts))
		for _, expr := range wirePath.Elts {
			lit, ok := expr.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				t.Fatal("expected a string literal in WirePath")
			}
			part, err := strconv.Unquote(lit.Value)
			if err != nil {
				t.Fatal(err)
			}
			parts = append(parts, wirePointerEscaper.Replace(part))
		}
		paths["/"+strings.Join(parts, "/")] = true
	}
	return paths
}

// wireDiff compares a wire copy with its source. It allows the wire strip to drop x-* keywords and the listed
// omissions. It also allows dropping length bounds at backed paths with a wire description (H2-AC-10).
// mapLevel is true for properties and $defs maps.
func wireDiff(src, wire any, ptr string, mapLevel bool, boundPaths map[string]bool) []string {
	s, w := object(src), object(wire)
	if s == nil || w == nil {
		if d := jsonDiff(ptr, src, wire, nil); d != "" {
			return []string{d}
		}
		return nil
	}
	var errs []string
	if mapLevel {
		if !slices.Equal(slices.Sorted(maps.Keys(s)), slices.Sorted(maps.Keys(w))) {
			return []string{ptrOrRoot(ptr) + ": member names differ from the source"}
		}
		for _, k := range slices.Sorted(maps.Keys(s)) {
			errs = append(errs, wireDiff(s[k], w[k], ptr+"/"+wirePointerEscaper.Replace(k), false, boundPaths)...)
		}
		return errs
	}
	for _, k := range slices.Sorted(maps.Keys(w)) {
		if _, ok := s[k]; !ok {
			errs = append(errs, ptrOrRoot(ptr)+": keyword "+k+" is not in the source")
		}
		if strings.HasPrefix(k, "x-") {
			errs = append(errs, ptrOrRoot(ptr)+": keeps faro annotation "+k)
		}
	}
	for _, k := range slices.Sorted(maps.Keys(s)) {
		wv, kept := w[k]
		if !kept {
			if (k == "minLength" || k == "maxLength") && boundPaths[ptr] {
				if description, _ := w["description"].(string); description == "" {
					errs = append(errs, ptrOrRoot(ptr)+": wire description missing for "+k)
				}
			} else if !strings.HasPrefix(k, "x-") && !slices.Contains(wireOmittableKeywords, k) {
				errs = append(errs, ptrOrRoot(ptr)+": drops keyword "+k)
			}
			continue
		}
		switch k {
		case "properties", "$defs":
			errs = append(errs, wireDiff(s[k], wv, ptr+"/"+k, true, boundPaths)...)
		case "items", "additionalProperties":
			errs = append(errs, wireDiff(s[k], wv, ptr+"/"+k, false, boundPaths)...)
		case "anyOf":
			sl, _ := s[k].([]any)
			wl, _ := wv.([]any)
			if len(sl) != len(wl) {
				errs = append(errs, ptr+"/anyOf: branch count differs")
				continue
			}
			for i := range sl {
				errs = append(errs, wireDiff(sl[i], wl[i], fmt.Sprintf("%s/anyOf/%d", ptr, i), false, boundPaths)...)
			}
		default:
			if d := jsonDiff(ptr+"/"+k, s[k], wv, nil); d != "" {
				errs = append(errs, d)
			}
		}
	}
	return errs
}

func TestWireDiffRejectsUnbackedLengthBounds(t *testing.T) {
	boundPaths := researchBoundPaths(t)
	wire := mustReadJSONFile(t, filepath.Join(wireDir, researchSchemaName))
	for _, keyword := range []string{"minLength", "maxLength"} {
		t.Run(keyword, func(t *testing.T) {
			source := mustReadJSONFile(t, filepath.Join(contractsDir, researchSchemaName))
			object(dig(source, "properties", "title"))[keyword] = json.Number("10")
			want := "/properties/title: drops keyword " + keyword
			if errs := wireDiff(source, wire, "", false, boundPaths); !slices.Contains(errs, want) {
				t.Errorf("wireDiff errors = %v, want %q", errs, want)
			}
		})
	}
}

// TestWireCopies checks that each agent-facing wire schema preserves source constraints, with backed length bounds
// carried in descriptions. It checks profile compliance, compilation with a refusing regexp engine, and example
// validation where the wire profile can express the relevant constraints.
func TestWireCopies(t *testing.T) {
	entries, err := os.ReadDir(wireDir)
	if err != nil {
		t.Fatalf("read contracts/wire: %v", err)
	}
	var files []string
	for _, e := range entries {
		files = append(files, e.Name())
	}
	slices.Sort(files)
	if want := agentFacing(t); !slices.Equal(files, want) {
		t.Fatalf("contracts/wire holds %v, want exactly the agent-facing schemas %v", files, want)
	}
	schemas := loadSchemas(t)
	for _, name := range files {
		wire := mustReadJSONFile(t, filepath.Join(wireDir, name))
		var boundPaths map[string]bool
		if name == researchSchemaName {
			boundPaths = researchBoundPaths(t)
		}
		for _, e := range wireDiff(schemas[name], wire, "", false, boundPaths) {
			t.Errorf("wire/%s vs %s: %s", name, name, e)
		}
		for _, e := range profileErrors(wire) {
			t.Errorf("wire/%s: agent-facing profile: %s", name, e)
		}
		c := jsonschema.NewCompiler()
		c.DefaultDraft(jsonschema.Draft2020)
		c.UseRegexpEngine(refusingRegexp)
		url := testIDBase + "wire/" + name
		w := deepCopy(wire)
		delete(object(w), "$id")
		if err := c.AddResource(url, toSchemaValue(t, w)); err != nil {
			t.Fatal(err)
		}
		sch, err := c.Compile(url)
		if err != nil {
			t.Fatalf("wire/%s does not compile: %v", name, err)
		}
		key := faroIDPrefix + strings.TrimSuffix(name, ".json")
		n := 0
		for _, ex := range loadExamples(t) {
			if ex.schema != key {
				continue
			}
			n++
			err := sch.Validate(toSchemaValue(t, ex.instance))
			if ex.valid && err != nil {
				t.Errorf("wire/%s rejects valid example %s: %v", name, ex.name, err)
			}
			if !ex.valid && ex.name == "result.research.bad-status.invalid.json" && err == nil {
				t.Errorf("wire/%s accepts %s (an enum the profile keeps)", name, ex.name)
			}
		}
		if n == 0 {
			t.Errorf("no example of %s", key)
		}
	}
}
