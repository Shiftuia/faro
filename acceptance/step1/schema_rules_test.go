package acceptance_test

// Schema-level rules that replace checks 1, 2, 5 and 8 of scripts/validate_contracts.py, plus the hostres lessons
// that bind faro (brief f3-01a): formats by structure, `uuidv7` for identities, `maximum` on every integer.
// These tests read repository files only; they do not depend on the implementation.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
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
// schemas, with a regexp engine that refuses every regex. Spec: validate_contracts.py check 1; contracts/README.md
// (naming); ADR-0003 §1; NFR-19.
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
// (local, another faro file by name, or a hostres $id). Spec: validate_contracts.py check 2; contracts/README.md.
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

// schemaLikeFiles lists every JSON file that is a schema or a declaration: contracts/*.json, contracts/hostres/v1,
// contracts/wire and config/**.
func schemaLikeFiles(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, dir := range []string{contractsDir, vendoredDir, wireDir} {
		entries, err := os.ReadDir(dir)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".json") {
				out = append(out, filepath.Join(dir, e.Name()))
			}
		}
	}
	err := filepath.WalkDir(filepath.Join(repoRoot, "config"), func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(p, ".json") {
			out = append(out, p)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// TestNoRegexKeyword: no schema, vendored schema, wire copy or declaration uses `pattern` or `patternProperties`
// (a property that happens to be named so is fine), and contracts/api.v1.yaml has no `pattern:` either.
// Spec: NFR-19; AGENTS.md (no regex anywhere); validate_contracts.py check 1.
func TestNoRegexKeyword(t *testing.T) {
	files := schemaLikeFiles(t)
	if len(files) < 37 {
		t.Fatalf("found only %d schema files; the walk is broken", len(files))
	}
	for _, p := range files {
		walkSchema(mustReadJSONFile(t, p), "", func(ptr, key string, _ any) {
			if (key == "pattern" || key == "patternProperties") && !isPropertyName(ptr) {
				t.Errorf("%s%s: regex keyword %s", p, ptr, key)
			}
		})
	}
	for i, line := range strings.Split(string(readRepoFile(t, "contracts/api.v1.yaml")), "\n") {
		if s := strings.TrimSpace(line); !strings.HasPrefix(s, "#") && (strings.Contains(s, "pattern:") || strings.Contains(s, "patternProperties:")) {
			t.Errorf("contracts/api.v1.yaml:%d: regex keyword: %s", i+1, s)
		}
	}
}

// knownFormats are the formats the decoders assert, each checked by structure without regex (hostres ADR-0003 §2).
var knownFormats = map[string]bool{"date-time": true, "uuid": true, "uuidv7": true, "hostname": true, "uri": true}

// TestSchemaFormatsAreKnown: every `format` in faro's and the vendored schemas is a known structural format.
// Spec: contracts/README.md; validate_contracts.py check 3 (formats checked structurally); NFR-19.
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

// TestIdentitiesAreUUIDv7InTheSchema: common.v1 $defs/uuid (every faro id and every hostres id faro keeps) is
// `format: uuidv7`, and the only `format: uuid` left is a property named boot_id (the kernel's, not minted by faro).
// Spec: NFR-20; AGENTS.md (identity ids are UUIDv7); brief f3-01a (`uuidv7` for faro ids); hostres review 0005 R-3.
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
// Spec: brief f3-01a (hostres lessons: `maximum` on every integer); hostres ADR-0003 §2; NFR-4.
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
// db/queries/next or config/work-types/next, and db/migrations holds only 0001_init.sql.
// Spec: NFR-23; ADR-0003 §2 (G-16); validate_contracts.py check 1.
func TestNoFuturePhaseMachinery(t *testing.T) {
	for _, d := range []string{"contracts/next", "db/queries/next", "config/work-types/next"} {
		if _, err := os.Stat(filepath.Join(repoRoot, d)); err == nil {
			t.Errorf("%s exists (future-phase machinery, G-16)", d)
		}
	}
	entries, err := os.ReadDir(filepath.Join(repoRoot, "db", "migrations"))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if !slices.Equal(names, []string{"0001_init.sql"}) {
		t.Errorf("db/migrations = %v, want only 0001_init.sql", names)
	}
}

// openAPIRef is one external $ref of contracts/api.v1.yaml.
type openAPIRef struct {
	key  string // registry key form, e.g. "faro/api-read.v1#/$defs/task_list"
	raw  string
	line string
	body bool // the ref is a request or response body (its line holds application/json)
}

// openAPIRefs scans api.v1.yaml line by line (no YAML library, no regex) for `$ref:` values that point into a
// schema file.
func openAPIRefs(t *testing.T) []openAPIRef {
	t.Helper()
	var out []openAPIRef
	for i, line := range strings.Split(string(readRepoFile(t, "contracts/api.v1.yaml")), "\n") {
		rest := line
		for {
			_, after, found := strings.Cut(rest, "$ref:")
			if !found {
				break
			}
			v := strings.TrimSpace(after)
			end := len(v)
			if len(v) > 0 && (v[0] == '\'' || v[0] == '"') {
				if j := strings.IndexByte(v[1:], v[0]); j >= 0 {
					end = j + 2
				}
			} else if j := strings.IndexAny(v, ",} "); j >= 0 {
				end = j
			}
			raw := strings.Trim(v[:end], `'"`)
			rest = v[end:]
			if strings.HasPrefix(raw, "#") {
				continue
			}
			file, frag, _ := strings.Cut(strings.TrimPrefix(raw, "./"), "#")
			key := faroIDPrefix + strings.TrimSuffix(file, ".json")
			if frag != "" {
				key += "#" + frag
			}
			out = append(out, openAPIRef{key, raw, fmt.Sprint(i + 1), strings.Contains(line, "application/json")})
		}
	}
	return out
}

// phase3Operations are the 11 API operations of docs/phase-3-slice.md.
var phase3Operations = []string{
	"GET /v1/events", "GET /v1/health", "GET /v1/insights/{name}", "GET /v1/queue", "GET /v1/stage-runs/{id}",
	"GET /v1/tasks", "GET /v1/tasks/{id}", "POST /v1/gates/{id}/answer", "POST /v1/switches", "POST /v1/tasks",
	"POST /v1/tasks/{id}/cancel",
}

// TestOpenAPIRefsResolve: every external $ref of contracts/api.v1.yaml resolves to a node of a faro schema, there are
// body refs, and the paths hold exactly the 11 Ф3 operations. Spec: validate_contracts.py check 8; ADR-0002 §6;
// docs/phase-3-slice.md (API operations).
func TestOpenAPIRefsResolve(t *testing.T) {
	schemas := loadSchemas(t)
	refs := openAPIRefs(t)
	bodies := 0
	for _, r := range refs {
		if _, err := resolveKey(schemas, r.key); err != nil {
			t.Errorf("api.v1.yaml:%s: $ref %s does not resolve: %v", r.line, r.raw, err)
		}
		if r.body {
			bodies++
		}
	}
	if len(refs) < 20 || bodies < 10 {
		t.Errorf("found %d refs (%d bodies); the scan is broken", len(refs), bodies)
	}
	var ops []string
	inPaths, path := false, ""
	for _, line := range strings.Split(string(readRepoFile(t, "contracts/api.v1.yaml")), "\n") {
		indent := len(line) - len(strings.TrimLeft(line, " "))
		s := strings.TrimSpace(line)
		switch {
		case indent == 0 && s != "":
			inPaths = s == "paths:"
		case inPaths && indent == 2 && strings.HasPrefix(s, "/") && strings.HasSuffix(s, ":"):
			path = strings.TrimSuffix(s, ":")
		case inPaths && indent == 4 && path != "":
			for _, m := range []string{"get", "post", "put", "patch", "delete"} {
				if s == m+":" || strings.HasPrefix(s, m+": ") {
					ops = append(ops, strings.ToUpper(m)+" "+path)
				}
			}
		}
	}
	slices.Sort(ops)
	if !slices.Equal(ops, phase3Operations) {
		t.Errorf("api.v1.yaml operations\n got %v\nwant %v", ops, phase3Operations)
	}
}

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

// TestAgentFacingProfile: every schema marked x-faro-agent-facing (Ф3: result.research) stays inside the profile,
// and only agent outputs are marked (delivery is faro-produced, F-25). Spec: validate_contracts.py check 5;
// contracts/README.md (agent-facing profile); ADR-0003 §4.
func TestAgentFacingProfile(t *testing.T) {
	names := agentFacing(t)
	if !slices.Equal(names, []string{"result.research.v1.json"}) {
		t.Errorf("agent-facing schemas = %v, want [result.research.v1.json]", names)
	}
	schemas := loadSchemas(t)
	for _, n := range names {
		for _, e := range profileErrors(schemas[n]) {
			t.Errorf("%s: agent-facing profile: %s", n, e)
		}
	}
}

// annotationKeywords may be dropped by the wire strip; every other keyword is kept exactly.
var annotationKeywords = []string{"description", "title", "$comment", "examples", "$schema", "$id", "deprecated", "readOnly", "writeOnly"}

// wireDiff compares a wire copy with its source: the wire copy is the source with some annotation keywords (and every
// x-* keyword) removed, and nothing added or changed. mapLevel is true for the member maps of properties and $defs.
func wireDiff(src, wire any, ptr string, mapLevel bool) []string {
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
			errs = append(errs, wireDiff(s[k], w[k], ptr+"/"+k, false)...)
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
			if !strings.HasPrefix(k, "x-") && !slices.Contains(annotationKeywords, k) {
				errs = append(errs, ptrOrRoot(ptr)+": drops keyword "+k)
			}
			continue
		}
		switch k {
		case "properties", "$defs":
			errs = append(errs, wireDiff(s[k], wv, ptr+"/"+k, true)...)
		case "items", "additionalProperties":
			errs = append(errs, wireDiff(s[k], wv, ptr+"/"+k, false)...)
		case "anyOf":
			sl, _ := s[k].([]any)
			wl, _ := wv.([]any)
			if len(sl) != len(wl) {
				errs = append(errs, ptr+"/anyOf: branch count differs")
				continue
			}
			for i := range sl {
				errs = append(errs, wireDiff(sl[i], wl[i], fmt.Sprintf("%s/anyOf/%d", ptr, i), false)...)
			}
		default:
			if d := jsonDiff(ptr+"/"+k, s[k], wv, nil); d != "" {
				errs = append(errs, d)
			}
		}
	}
	return errs
}

// TestWireCopies: `make contracts` writes contracts/wire/<file> for exactly the agent-facing schemas; each wire copy
// is its source minus annotations (no x-faro-*), stays inside the agent-facing profile, compiles with a refusing
// regexp engine, accepts every valid example of the source and rejects the invalid ones that the profile can express
// (result.research.bad-status). Spec: brief f3-01a ("the wire copy of result.research"); contracts/README.md
// (agent-facing profile); ADR-0003 §4; ADR-0004 (claude --json-schema).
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
		for _, e := range wireDiff(schemas[name], wire, "", false) {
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
