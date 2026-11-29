package acceptance_test

// Shared helpers for the Ф3 step 1 acceptance tests (docs/ARCHITECTURE.md §2, §8).
// Everything here reads repository files only and uses no regular expressions (NFR-19).

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract/decode"
)

// repoRoot is the module root, relative to this package directory (go test runs in acceptance/step1).
const repoRoot = "../.."

const (
	modulePath    = "github.com/Shiftuia/faro"
	contractPkg   = modulePath + "/contract"        // generated types and typed enums
	decodePkg     = modulePath + "/contract/decode" // the strict decoder registry
	hostresModule = "github.com/Shiftuia/hostres"
	// hostresValidator is hostres's decoding package (jsonschema/v6, os, regexp ...); faro's contract/decode may use
	// it, the faro types and the core may not.
	hostresValidator = hostresModule + "/contractv1"
	// hostresTypes is the validator-free models leaf (closure: contractv1/enum and itself, no std); faro's hostres
	// $ids map here (brief f3-01a2). contractv1 aliases every type of it, so reflect reports this package path.
	hostresTypes = hostresModule + "/contractv1/types"
	hostresEnum  = hostresModule + "/contractv1/enum"
	// hostresPin is the hostres commit faro step 1 pins: 397845d, tagged v0.6.0 (decision D-130; before it, 9b0b43d). It
	// carries the contractv1/types leaf and explicit null members. The v0.6.0 re-pin changed 11 schemas (hostres
	// D-109: free tenant names, clock_rebased and clock_monotonic removed); PIN.json sha256s were updated (D-130).
	hostresPin = "397845db22b7d20b1702f0225838380ba3aa39a5"
	// hostresPinTag is the release tag go.mod requires and PIN.json records for hostresPin.
	hostresPinTag = "v0.6.0"
	// hostresPinSum is the go.sum line for the tag: the sumdb-style content hash of the module zip, so it is
	// machine-independent. TestVendoredEqualsPinnedModule checks the content itself.
	hostresPinSum = hostresModule + " " + hostresPinTag + " h1:GU0Cu2xA54udSFxoOkx+bHW7lCVsp3PB4pPISW1k7lA="
	hostresIDBase = "https://hostres.invalid/contracts/v1/"
	faroIDPrefix  = "faro/"
	maxErrorBytes = 256 // every decoder error message is at most this long (hostres ADR-0003 §3; review 0006)
)

var (
	contractsDir = filepath.Join(repoRoot, "contracts")
	examplesDir  = filepath.Join(contractsDir, "examples")
	vendoredDir  = filepath.Join(contractsDir, "hostres", "v1")
	wireDir      = filepath.Join(contractsDir, "wire")
	workTypesDir = filepath.Join(repoRoot, "config", "work-types")
)

// ---------------------------------------------------------------- JSON values

// parseJSON decodes exactly one JSON value, keeping numbers exact (json.Number).
func parseJSON(data []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("data after the JSON value")
	}
	return v, nil
}

func mustParseJSON(t *testing.T, what string, data []byte) any {
	t.Helper()
	v, err := parseJSON(data)
	if err != nil {
		t.Fatalf("%s is not JSON: %v", what, err)
	}
	return v
}

func mustMarshal(t *testing.T, v any) []byte {
	t.Helper()
	out, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return out
}

func readRepoFile(t *testing.T, rel string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repoRoot, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatalf("read %s: %v", rel, err)
	}
	return data
}

func mustReadJSONFile(t *testing.T, path string) any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return mustParseJSON(t, path, data)
}

// deepCopy copies a parsed JSON value.
func deepCopy(v any) any {
	switch n := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(n))
		for k, x := range n {
			out[k] = deepCopy(x)
		}
		return out
	case []any:
		out := make([]any, len(n))
		for i, x := range n {
			out[i] = deepCopy(x)
		}
		return out
	default:
		return v
	}
}

// mergePatch applies an RFC 7386 JSON merge patch: objects merge, null deletes, anything else replaces.
func mergePatch(target, patch any) any {
	p, isObject := patch.(map[string]any)
	if !isObject {
		return deepCopy(patch)
	}
	out, _ := deepCopy(target).(map[string]any)
	if out == nil {
		out = map[string]any{}
	}
	for k, v := range p {
		if v == nil {
			delete(out, k)
			continue
		}
		out[k] = mergePatch(out[k], v)
	}
	return out
}

func object(node any) map[string]any {
	m, _ := node.(map[string]any)
	return m
}

func dig(node any, keys ...string) any {
	for _, k := range keys {
		m := object(node)
		if m == nil {
			return nil
		}
		node = m[k]
	}
	return node
}

func stringList(node any) ([]string, bool) {
	items, isList := node.([]any)
	if !isList {
		return nil, false
	}
	out := make([]string, 0, len(items))
	for _, it := range items {
		s, isString := it.(string)
		if !isString {
			return nil, false
		}
		out = append(out, s)
	}
	return out, true
}

func pointerParts(ptr string) []string {
	ptr = strings.TrimPrefix(ptr, "#")
	if ptr == "" {
		return nil
	}
	parts := strings.Split(strings.TrimPrefix(ptr, "/"), "/")
	for i, p := range parts {
		parts[i] = strings.ReplaceAll(strings.ReplaceAll(p, "~1", "/"), "~0", "~")
	}
	return parts
}

// getPointer returns the value at a JSON Pointer ("" or "#" is the root; "#/a" and "/a" are the same).
func getPointer(doc any, ptr string) (any, error) {
	cur := doc
	for _, part := range pointerParts(ptr) {
		switch c := cur.(type) {
		case map[string]any:
			next, ok := c[part]
			if !ok {
				return nil, fmt.Errorf("%s: no member %q", ptr, part)
			}
			cur = next
		case []any:
			i, err := strconv.Atoi(part)
			if err != nil || i < 0 || i >= len(c) {
				return nil, fmt.Errorf("%s: no item %q", ptr, part)
			}
			cur = c[i]
		default:
			return nil, fmt.Errorf("%s: %q is inside a %s", ptr, part, kindOf(cur))
		}
	}
	return cur, nil
}

// setPointer sets the value at a JSON Pointer, adding the last object member if it is missing.
func setPointer(doc any, ptr string, val any) (any, error) {
	parts := pointerParts(ptr)
	if len(parts) == 0 {
		return val, nil
	}
	parent, err := getPointer(doc, "/"+strings.Join(parts[:len(parts)-1], "/"))
	if len(parts) == 1 {
		parent, err = doc, nil
	}
	if err != nil {
		return nil, err
	}
	last := parts[len(parts)-1]
	switch p := parent.(type) {
	case map[string]any:
		p[last] = val
	case []any:
		i, err := strconv.Atoi(last)
		if err != nil || i < 0 || i >= len(p) {
			return nil, fmt.Errorf("%s: no item %q", ptr, last)
		}
		p[i] = val
	default:
		return nil, fmt.Errorf("%s: parent is a %s", ptr, kindOf(parent))
	}
	return doc, nil
}

// objectPointers lists the JSON Pointer of every object in a parsed document, the root ("") included.
func objectPointers(node any, ptr string, out *[]string) {
	switch n := node.(type) {
	case map[string]any:
		*out = append(*out, ptr)
		for _, k := range slices.Sorted(maps.Keys(n)) {
			objectPointers(n[k], ptr+"/"+k, out)
		}
	case []any:
		for i, v := range n {
			objectPointers(v, ptr+"/"+strconv.Itoa(i), out)
		}
	}
}

// leaf is a scalar (string, number, boolean, null) at a JSON Pointer.
type leaf struct {
	ptr string
	val any
}

func leaves(node any, ptr string, out *[]leaf) {
	switch n := node.(type) {
	case map[string]any:
		for _, k := range slices.Sorted(maps.Keys(n)) {
			leaves(n[k], ptr+"/"+k, out)
		}
	case []any:
		for i, v := range n {
			leaves(v, ptr+"/"+strconv.Itoa(i), out)
		}
	default:
		*out = append(*out, leaf{ptr, node})
	}
}

func lastPart(ptr string) string {
	parts := pointerParts(ptr)
	if len(parts) == 0 {
		return ""
	}
	return parts[len(parts)-1]
}

func ptrOrRoot(ptr string) string {
	if ptr == "" {
		return "(root)"
	}
	return ptr
}

func kindOf(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case map[string]any:
		return "object"
	case []any:
		return "array"
	case json.Number:
		return "number"
	case string:
		return "string"
	case bool:
		return "boolean"
	default:
		return fmt.Sprintf("%T", v)
	}
}

// isIntegerNumber reports whether a leaf is a JSON number spelled as an integer (no fraction, no exponent).
func isIntegerNumber(v any) bool {
	n, ok := v.(json.Number)
	if !ok {
		return false
	}
	s := strings.TrimPrefix(n.String(), "-")
	if s == "" {
		return false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// encodeJSON serialises a parsed JSON value with sorted members. hook may replace the bytes of the value at a
// pointer (it returns ok=false to keep the default encoding); this builds inputs that json.Marshal cannot
// produce: duplicate members, invalid UTF-8, lone surrogate escapes, long number literals.
func encodeJSON(v any, ptr string, hook func(ptr string, v any) ([]byte, bool)) []byte {
	if hook != nil {
		if b, ok := hook(ptr, v); ok {
			return b
		}
	}
	var buf bytes.Buffer
	switch n := v.(type) {
	case map[string]any:
		buf.WriteByte('{')
		for i, k := range slices.Sorted(maps.Keys(n)) {
			if i > 0 {
				buf.WriteByte(',')
			}
			kb, _ := json.Marshal(k)
			buf.Write(kb)
			buf.WriteByte(':')
			buf.Write(encodeJSON(n[k], ptr+"/"+k, hook))
		}
		buf.WriteByte('}')
	case []any:
		buf.WriteByte('[')
		for i, x := range n {
			if i > 0 {
				buf.WriteByte(',')
			}
			buf.Write(encodeJSON(x, ptr+"/"+strconv.Itoa(i), hook))
		}
		buf.WriteByte(']')
	case json.Number:
		buf.WriteString(n.String())
	default:
		b, _ := json.Marshal(n)
		buf.Write(b)
	}
	return buf.Bytes()
}

// jsonDiff compares two parsed JSON values semantically and returns "" when they are equal, else the JSON Pointer
// of the first difference and why. Semantic equality (acceptance/step1/README.md):
//   - member order, whitespace and number spelling do not matter (numbers compare as exact decimals);
//   - a member absent on one side equals the member on the other side when that member is null, or when it equals
//     the schema `default` of a property of that name (schemaDefaults: reject_if_paused false, session_ttl_s 300);
//   - everything else must match exactly: `0`, `false`, `""` and `[]` are not "absent".
func jsonDiff(ptr string, a, b any, defaults map[string]any) string {
	switch av := a.(type) {
	case map[string]any:
		bv, ok := b.(map[string]any)
		if !ok {
			return fmt.Sprintf("%s: object vs %s", ptrOrRoot(ptr), kindOf(b))
		}
		keys := map[string]bool{}
		for k := range av {
			keys[k] = true
		}
		for k := range bv {
			keys[k] = true
		}
		for _, k := range slices.Sorted(maps.Keys(keys)) {
			x, inA := av[k]
			y, inB := bv[k]
			if !inA {
				x = absentValue(k, y, defaults)
			}
			if !inB {
				y = absentValue(k, x, defaults)
			}
			if d := jsonDiff(ptr+"/"+k, x, y, defaults); d != "" {
				if !inA || !inB {
					return d + fmt.Sprintf(" (member absent on one side: input has it %v, output has it %v)", inA, inB)
				}
				return d
			}
		}
		return ""
	case []any:
		bv, ok := b.([]any)
		if !ok {
			return fmt.Sprintf("%s: array vs %s", ptrOrRoot(ptr), kindOf(b))
		}
		if len(av) != len(bv) {
			return fmt.Sprintf("%s: array of %d vs %d items", ptrOrRoot(ptr), len(av), len(bv))
		}
		for i := range av {
			if d := jsonDiff(ptr+"/"+strconv.Itoa(i), av[i], bv[i], defaults); d != "" {
				return d
			}
		}
		return ""
	case json.Number:
		bv, ok := b.(json.Number)
		if !ok {
			return fmt.Sprintf("%s: number %s vs %s", ptrOrRoot(ptr), av, kindOf(b))
		}
		x, okx := new(big.Rat).SetString(av.String())
		y, oky := new(big.Rat).SetString(bv.String())
		if !okx || !oky || x.Cmp(y) != 0 {
			return fmt.Sprintf("%s: number %s vs %s", ptrOrRoot(ptr), av, bv)
		}
		return ""
	default:
		if a != b {
			return fmt.Sprintf("%s: %s %v vs %s %v", ptrOrRoot(ptr), kindOf(a), a, kindOf(b), b)
		}
		return ""
	}
}

// absentValue is what an absent member stands for: the schema default of that property name when the other side
// holds exactly that default, else null.
func absentValue(name string, other any, defaults map[string]any) any {
	if d, ok := defaults[name]; ok && jsonDiff("", d, other, nil) == "" {
		return d
	}
	return nil
}

// ---------------------------------------------------------------- schemas

// schemaFiles lists contracts/*.json (faro's own schemas; not the vendored, wire or example files), sorted.
func schemaFiles(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(contractsDir)
	if err != nil {
		t.Fatalf("read %s: %v", contractsDir, err)
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".json") {
			out = append(out, e.Name())
		}
	}
	if len(out) == 0 {
		t.Fatalf("no schemas in %s", contractsDir)
	}
	slices.Sort(out)
	return out
}

// loadSchemas parses faro's schemas, keyed by file name ("event.v1.json").
func loadSchemas(t *testing.T) map[string]any {
	t.Helper()
	out := map[string]any{}
	for _, name := range schemaFiles(t) {
		out[name] = mustReadJSONFile(t, filepath.Join(contractsDir, name))
	}
	return out
}

// loadVendored parses contracts/hostres/v1/*.schema.json, keyed by file name.
func loadVendored(t *testing.T) map[string]any {
	t.Helper()
	entries, err := os.ReadDir(vendoredDir)
	if err != nil {
		t.Fatalf("read %s: %v", vendoredDir, err)
	}
	out := map[string]any{}
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".json") {
			out[e.Name()] = mustReadJSONFile(t, filepath.Join(vendoredDir, e.Name()))
		}
	}
	return out
}

// schemaDefaults collects the `default` of every named property in faro's schemas (for jsonDiff).
func schemaDefaults(t *testing.T) map[string]any {
	t.Helper()
	out := map[string]any{}
	for _, doc := range loadSchemas(t) {
		walkSchema(doc, "", func(ptr, key string, value any) {
			if key != "properties" {
				return
			}
			for name, prop := range object(value) {
				if d, ok := object(prop)["default"]; ok {
					out[name] = d
				}
			}
		})
	}
	return out
}

// walkSchema calls visit for every member of every object in a parsed document, with the pointer of the object.
func walkSchema(node any, ptr string, visit func(ptr, key string, value any)) {
	switch n := node.(type) {
	case map[string]any:
		for _, k := range slices.Sorted(maps.Keys(n)) {
			visit(ptr, k, n[k])
			walkSchema(n[k], ptr+"/"+k, visit)
		}
	case []any:
		for i, v := range n {
			walkSchema(v, ptr+"/"+strconv.Itoa(i), visit)
		}
	}
}

// isPropertyName reports whether a member at ptr is a property name (a child of properties, $defs and the like)
// rather than a schema keyword.
func isPropertyName(ptr string) bool {
	last := lastPart(ptr)
	return last == "properties" || last == "$defs" || last == "dependentRequired" || last == "dependentSchemas" ||
		last == "patternProperties"
}

// schemaKeyFile splits a registry key ("faro/api-read.v1#/$defs/health") into the schema file name
// ("api-read.v1.json") and the JSON Pointer ("/$defs/health").
func schemaKeyFile(key string) (file, ptr string, ok bool) {
	base, frag, _ := strings.Cut(key, "#")
	if !strings.HasPrefix(base, faroIDPrefix) {
		return "", "", false
	}
	return strings.TrimPrefix(base, faroIDPrefix) + ".json", frag, true
}

// resolveKey returns the schema node a registry key names.
func resolveKey(schemas map[string]any, key string) (any, error) {
	file, ptr, ok := schemaKeyFile(key)
	if !ok {
		return nil, fmt.Errorf("%q is not of the form faro/<name>.v1[#/pointer]", key)
	}
	doc, ok := schemas[file]
	if !ok {
		return nil, fmt.Errorf("%q: no schema file %s", key, file)
	}
	return getPointer(doc, ptr)
}

// resolveRef resolves a $ref found in a faro schema file. It returns "<file>#<pointer>" of the target and the
// target node. Forms: "#/..." (local), "<name>.v1.json#/..." (another faro file), and a hostres $id
// ("https://hostres.invalid/contracts/v1/<file>[#/...]"), whose file is reported as "hostres/<file>".
func resolveRef(schemas, vendored map[string]any, file, ref string) (string, any, error) {
	target, frag, _ := strings.Cut(ref, "#")
	switch {
	case target == "":
		node, err := getPointer(schemas[file], frag)
		return file + "#" + frag, node, err
	case strings.HasPrefix(target, hostresIDBase):
		name := strings.TrimPrefix(target, hostresIDBase)
		doc, ok := vendored[name]
		if !ok {
			return "", nil, fmt.Errorf("$ref %s: no vendored hostres schema %s", ref, name)
		}
		node, err := getPointer(doc, frag)
		return "hostres/" + name + "#" + frag, node, err
	default:
		name := strings.TrimPrefix(target, "./")
		doc, ok := schemas[name]
		if !ok {
			return "", nil, fmt.Errorf("$ref %s: no schema file %s", ref, name)
		}
		node, err := getPointer(doc, frag)
		return name + "#" + frag, node, err
	}
}

// ---------------------------------------------------------------- examples

// example is one contracts/examples/*.json document with its instance resolved (a variant's merge patch applied).
type example struct {
	name     string // file name
	schema   string // registry key, e.g. "faro/event.v1" or "faro/common.v1#/$defs/hostres_lease"
	valid    bool
	why      string
	base     string // base example of a variant, or ""
	doc      map[string]any
	instance any
}

func (e example) data(t *testing.T) []byte { t.Helper(); return mustMarshal(t, e.instance) }

// loadExamples reads every example, valid and invalid, sorted by file name.
func loadExamples(t *testing.T) []example {
	t.Helper()
	entries, err := os.ReadDir(examplesDir)
	if err != nil {
		t.Fatalf("read %s: %v", examplesDir, err)
	}
	raw := map[string]map[string]any{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		doc := object(mustReadJSONFile(t, filepath.Join(examplesDir, e.Name())))
		if doc == nil {
			t.Fatalf("examples/%s is not a JSON object", e.Name())
		}
		raw[e.Name()] = doc
	}
	var out []example
	for _, name := range slices.Sorted(maps.Keys(raw)) {
		doc := raw[name]
		ex := example{name: name, doc: doc}
		ex.schema, _ = doc["schema"].(string)
		ex.valid, _ = doc["valid"].(bool)
		ex.why, _ = doc["why"].(string)
		ex.base, _ = doc["base"].(string)
		if ex.base != "" {
			base := raw[ex.base]
			if base == nil {
				t.Fatalf("examples/%s: base %s does not exist", name, ex.base)
			}
			ex.instance = mergePatch(base["instance"], doc["patch"])
		} else {
			ex.instance = deepCopy(doc["instance"])
		}
		out = append(out, ex)
	}
	if len(out) == 0 {
		t.Fatalf("no examples in %s", examplesDir)
	}
	return out
}

// document is a valid instance that a decoder must accept: a valid example or a work-type declaration.
type document struct {
	id       string // "examples/<file>" or "config/work-types/<file>"
	schema   string // registry key
	instance any
}

// validDocuments returns every valid example and every work-type declaration.
func validDocuments(t *testing.T) []document {
	t.Helper()
	var out []document
	for _, ex := range loadExamples(t) {
		if ex.valid {
			out = append(out, document{"examples/" + ex.name, ex.schema, ex.instance})
		}
	}
	for _, name := range workTypeFiles(t) {
		out = append(out, document{"config/work-types/" + name, "faro/work-type.v1", mustReadJSONFile(t, filepath.Join(workTypesDir, name))})
	}
	return out
}

func workTypeFiles(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(workTypesDir)
	if err != nil {
		t.Fatalf("read %s: %v", workTypesDir, err)
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".json") {
			out = append(out, e.Name())
		}
	}
	if len(out) == 0 {
		t.Fatal("no work-type declarations in config/work-types")
	}
	return out
}

func exampleNamed(t *testing.T, name string) example {
	t.Helper()
	for _, ex := range loadExamples(t) {
		if ex.name == name {
			return ex
		}
	}
	t.Fatalf("no example %s", name)
	return example{}
}

// ---------------------------------------------------------------- decoders

// decoderFor returns the strict decoder that decode.Decoders registers for a key.
func decoderFor(t *testing.T, key string) func([]byte) (any, error) {
	t.Helper()
	dec, ok := decode.Decoders[key]
	if !ok || dec == nil {
		t.Fatalf("decode.Decoders has no decoder for %q", key)
	}
	return dec
}

// expectReject fails unless dec rejects data with an error message of at most maxErrorBytes bytes.
func expectReject(t *testing.T, dec func([]byte) (any, error), data []byte, what string) {
	t.Helper()
	v, err := dec(data)
	if err == nil {
		t.Errorf("accepted %s; decoded %T", what, v)
		return
	}
	if n := len(err.Error()); n > maxErrorBytes {
		t.Errorf("rejected %s, but the error message is %d bytes (at most %d): %.120s...", what, n, maxErrorBytes, err.Error())
	}
}

func truncate(s string) string {
	if len(s) > 80 {
		return s[:80] + "..."
	}
	return s
}
