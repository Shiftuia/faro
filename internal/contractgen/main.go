// Command contractgen generates the validator-free contract models package from contracts/*.v1.json
// using the pinned go-jsonschema tool, maps hostres $ids to github.com/Shiftuia/hostres/contractv1/types,
// emits the kind->payload decoder registry in contract/decode/registry_gen.go, and writes
// agent-facing wire copies under contracts/wire/ (ADR-0003, ADR-0005).
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/printer"
	"go/token"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"
)

const (
	hostresTypesPkg     = "github.com/Shiftuia/hostres/contractv1/types"
	reqNullMarker       = "[faro:reqnull]"
	payloadMarkerPrefix = "[faro:payload="
	payloadMarkerSuffix = "]"
)

var rootTypeNames = map[string]string{
	"command.v1.json":         "CommandRecord",
	"config.v1.json":          "Config",
	"delivery.v1.json":        "DeliveryResult",
	"event.v1.json":           "EventRecord",
	"gate.v1.json":            "GateRecord",
	"job.v1.json":             "Job",
	"repo-contract.v1.json":   "RepoContract",
	"result.research.v1.json": "ResultResearch",
	"run-manifest.v1.json":    "RunManifest",
	"stage-run.v1.json":       "StageRunRecord",
	"task-spec.v1.json":       "TaskSpec",
	"work-type.v1.json":       "WorkType",
}

var capitalizations = []string{
	"ID", "URL", "HTTP", "CLI", "API", "DB", "GC", "SHA", "SHA256",
	"UUID", "GPU", "CPU", "MiB", "USD", "MD", "JSON", "AC", "P50", "P90",
}

var wireAllowedKeywords = map[string]bool{
	"type":                 true,
	"properties":           true,
	"required":             true,
	"additionalProperties": true,
	"items":                true,
	"minItems":             true,
	"enum":                 true,
	"anyOf":                true,
	"$defs":                true,
	"$ref":                 true,
	"format":               true,
	"description":          true,
}

type payloadSpec struct {
	SchemaKey string
}

const decimalModelSource = `
// Decimal preserves a schema-validated JSON number literal verbatim and marshals as a JSON number.
type Decimal string

// String returns the exact decimal literal.
func (d Decimal) String() string { return string(d) }

type decimalError string

func (e decimalError) Error() string { return string(e) }

// MarshalJSON emits the decimal literal as a JSON number without importing encoding/json.
func (d Decimal) MarshalJSON() ([]byte, error) {
	if !isValidJSONNumber(string(d)) {
		return nil, decimalError("contract.Decimal: invalid JSON number literal")
	}
	return []byte(d), nil
}

// UnmarshalJSON validates and stores a JSON number literal (canonicalising signed zero to 0) without importing encoding/json.
func (d *Decimal) UnmarshalJSON(data []byte) error {
	if d == nil {
		return decimalError("contract.Decimal: UnmarshalJSON on nil pointer")
	}
	start, end := 0, len(data)
	for start < end && isJSONWhitespace(data[start]) {
		start++
	}
	for end > start && isJSONWhitespace(data[end-1]) {
		end--
	}
	s := string(data[start:end])
	if !isValidJSONNumber(s) {
		return decimalError("contract.Decimal: invalid JSON number literal")
	}
	if isNegativeZeroDecimal(s) {
		s = "0"
	}
	*d = Decimal(s)
	return nil
}

func isNegativeZeroDecimal(s string) bool {
	if len(s) < 2 || s[0] != '-' {
		return false
	}
	hasDigit := false
	for i := 1; i < len(s); i++ {
		c := s[i]
		if c == 'e' || c == 'E' {
			break
		}
		if c == '.' {
			continue
		}
		if c != '0' {
			return false
		}
		hasDigit = true
	}
	return hasDigit
}

func isJSONWhitespace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r'
}

func isValidJSONNumber(s string) bool {
	n := len(s)
	if n == 0 {
		return false
	}
	i := 0
	if s[i] == '-' {
		i++
		if i >= n {
			return false
		}
	}
	if s[i] == '0' {
		i++
	} else if s[i] >= '1' && s[i] <= '9' {
		i++
		for i < n && s[i] >= '0' && s[i] <= '9' {
			i++
		}
	} else {
		return false
	}
	if i < n && s[i] == '.' {
		i++
		if i >= n || s[i] < '0' || s[i] > '9' {
			return false
		}
		for i < n && s[i] >= '0' && s[i] <= '9' {
			i++
		}
	}
	if i < n && (s[i] == 'e' || s[i] == 'E') {
		i++
		if i < n && (s[i] == '+' || s[i] == '-') {
			i++
		}
		if i >= n || s[i] < '0' || s[i] > '9' {
			return false
		}
		for i < n && s[i] >= '0' && s[i] <= '9' {
			i++
		}
	}
	return i == n
}
`

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "contractgen: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	schemas, err := loadFaroSchemas("contracts")
	if err != nil {
		return err
	}
	payloadSpecs, err := collectPayloadSpecs(schemas)
	if err != nil {
		return err
	}
	gateRaw, err := os.ReadFile(filepath.Join("contracts", "gate.v1.json"))
	if err != nil {
		return err
	}
	gateSpecs, autoDefaultOptions, err := collectGateKindSpecsWithAutoDefaults(schemas, gateRaw)
	if err != nil {
		return err
	}
	profileSpecs, err := collectResourceProfileSpecs(schemas)
	if err != nil {
		return err
	}
	if err := validateResearchConstraintTable(schemas); err != nil {
		return err
	}
	if err := generateWireCopies(schemas, gateSpecs, autoDefaultOptions, filepath.Join("contracts", "wire")); err != nil {
		return err
	}
	if err := writeResearchConstraintsCore(gateSpecs, autoDefaultOptions, filepath.Join("core", "task", "research_constraints_gen.go")); err != nil {
		return err
	}
	payloadTypes, err := generateModels(schemas)
	if err != nil {
		return err
	}
	if err := writeGateKindsTable(gateSpecs, filepath.Join("contract", "gate_kinds_gen.go")); err != nil {
		return err
	}
	if err := writeResourceProfilesTable(profileSpecs, filepath.Join("contract", "resource_profiles_gen.go")); err != nil {
		return err
	}
	return generatePayloadRegistry(payloadSpecs, payloadTypes, filepath.Join("contract", "decode", "registry_gen.go"))
}

func loadFaroSchemas(dir string) (map[string]map[string]any, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	out := make(map[string]map[string]any)
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".v1.json") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, err
		}
		doc, err := parseStrictJSONObject(raw)
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", e.Name(), err)
		}
		out[e.Name()] = doc
	}
	if len(out) == 0 {
		return nil, errors.New("no *.v1.json schemas found in contracts/")
	}
	return out, nil
}

// parseStrictJSONObject decodes one JSON object with UseNumber while rejecting duplicate
// member names at every nesting level and any trailing tokens (review 0010 R5-13).
func parseStrictJSONObject(raw []byte) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	val, err := parseStrictJSONValue(dec)
	if err != nil {
		return nil, err
	}
	obj, ok := val.(map[string]any)
	if !ok {
		return nil, errors.New("root JSON value must be an object")
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("trailing data after JSON object")
	}
	return obj, nil
}

func parseStrictJSONValue(dec *json.Decoder) (any, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch v := tok.(type) {
	case json.Delim:
		switch v {
		case '{':
			obj := make(map[string]any)
			for dec.More() {
				kt, err := dec.Token()
				if err != nil {
					return nil, err
				}
				key, ok := kt.(string)
				if !ok {
					return nil, errors.New("expected string object key")
				}
				if _, dup := obj[key]; dup {
					return nil, fmt.Errorf("duplicate member name %q", key)
				}
				child, err := parseStrictJSONValue(dec)
				if err != nil {
					return nil, err
				}
				obj[key] = child
			}
			end, err := dec.Token()
			if err != nil || end != json.Delim('}') {
				return nil, errors.New("expected closing '}'")
			}
			return obj, nil
		case '[':
			arr := make([]any, 0)
			for dec.More() {
				elem, err := parseStrictJSONValue(dec)
				if err != nil {
					return nil, err
				}
				arr = append(arr, elem)
			}
			end, err := dec.Token()
			if err != nil || end != json.Delim(']') {
				return nil, errors.New("expected closing ']'")
			}
			return arr, nil
		default:
			return nil, fmt.Errorf("unexpected delimiter %q", v)
		}
	default:
		return v, nil
	}
}

// collectPayloadSpecs validates exact parity between $defs/kind enum and $defs/payload
// for event.v1.json and command.v1.json (ADR-0003 §5, review 0005 R1-6).
func collectPayloadSpecs(schemas map[string]map[string]any) ([]payloadSpec, error) {
	sources := []struct {
		file     string
		idPrefix string
	}{
		{"command.v1.json", "faro/command.v1"},
		{"event.v1.json", "faro/event.v1"},
	}
	var specs []payloadSpec
	for _, src := range sources {
		doc, ok := schemas[src.file]
		if !ok {
			return nil, fmt.Errorf("missing schema %s", src.file)
		}
		defs, ok := doc["$defs"].(map[string]any)
		if !ok {
			return nil, fmt.Errorf("%s: missing $defs", src.file)
		}
		kindDef, ok := defs["kind"].(map[string]any)
		if !ok {
			return nil, fmt.Errorf("%s: missing $defs/kind", src.file)
		}
		rawEnum, ok := kindDef["enum"].([]any)
		if !ok || len(rawEnum) == 0 {
			return nil, fmt.Errorf("%s: missing or empty $defs/kind/enum", src.file)
		}
		enumSet := make(map[string]bool, len(rawEnum))
		for _, item := range rawEnum {
			s, ok := item.(string)
			if !ok || s == "" {
				return nil, fmt.Errorf("%s: non-string entry in $defs/kind/enum", src.file)
			}
			snake := strings.ReplaceAll(s, ".", "_")
			if enumSet[snake] {
				return nil, fmt.Errorf("%s: duplicate kind %q", src.file, s)
			}
			enumSet[snake] = true
		}
		payloadDefs, ok := defs["payload"].(map[string]any)
		if !ok || len(payloadDefs) == 0 {
			return nil, fmt.Errorf("%s: missing or empty $defs/payload", src.file)
		}
		for _, snake := range slices.Sorted(maps.Keys(enumSet)) {
			if _, exists := payloadDefs[snake]; !exists {
				return nil, fmt.Errorf("%s: kind %q has no matching $defs/payload/%s", src.file, snake, snake)
			}
			specs = append(specs, payloadSpec{
				SchemaKey: src.idPrefix + "#/$defs/payload/" + snake,
			})
		}
		for _, defName := range slices.Sorted(maps.Keys(payloadDefs)) {
			if !enumSet[defName] {
				return nil, fmt.Errorf("%s: $defs/payload/%s has no matching kind in $defs/kind/enum", src.file, defName)
			}
		}
	}
	slices.SortFunc(specs, func(a, b payloadSpec) int {
		return strings.Compare(a.SchemaKey, b.SchemaKey)
	})
	return specs, nil
}

// ---------------------------------------------------------------- wire copies

func generateWireCopies(
	schemas map[string]map[string]any,
	gateSpecs []gateKindSpec,
	autoDefaultOptions map[string]bool,
	wireDir string,
) error {
	if err := os.MkdirAll(wireDir, 0o755); err != nil {
		return err
	}
	keep := make(map[string]bool)
	for _, name := range slices.Sorted(maps.Keys(schemas)) {
		doc := schemas[name]
		if af, ok := doc["x-faro-agent-facing"].(bool); !ok || !af {
			continue
		}
		keep[name] = true
		stripped := stripWireSchema(doc, false).(map[string]any)
		if name == "result.research.v1.json" {
			if err := applyResearchConstraintsToWireSchema(stripped, gateSpecs, autoDefaultOptions); err != nil {
				return err
			}
		}
		data, err := json.MarshalIndent(stripped, "", "  ")
		if err != nil {
			return fmt.Errorf("marshal wire %s: %w", name, err)
		}
		data = append(data, '\n')
		if err := os.WriteFile(filepath.Join(wireDir, name), data, 0o644); err != nil {
			return err
		}
	}
	entries, err := os.ReadDir(wireDir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if !e.IsDir() && !keep[e.Name()] {
			if err := os.Remove(filepath.Join(wireDir, e.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}

func stripWireSchema(node any, mapLevel bool) any {
	switch v := node.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		if mapLevel {
			for k, val := range v {
				out[k] = stripWireSchema(val, false)
			}
			return out
		}
		for k, val := range v {
			if !wireAllowedKeywords[k] {
				continue
			}
			switch k {
			case "properties", "$defs":
				out[k] = stripWireSchema(val, true)
			case "items", "additionalProperties":
				out[k] = stripWireSchema(val, false)
			case "anyOf":
				if list, ok := val.([]any); ok {
					cp := make([]any, len(list))
					for i, item := range list {
						cp[i] = stripWireSchema(item, false)
					}
					out[k] = cp
				}
			default:
				out[k] = val
			}
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = stripWireSchema(item, false)
		}
		return out
	default:
		return node
	}
}

// ---------------------------------------------------------------- staging + go-jsonschema

func cloneJSON(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = cloneJSON(val)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = cloneJSON(val)
		}
		return out
	default:
		return v
	}
}

func prependDescriptionMarker(node map[string]any, marker string) {
	if desc, _ := node["description"].(string); desc != "" {
		node["description"] = marker + " " + desc
	} else {
		node["description"] = marker
	}
}

func stageSchema(name string, orig map[string]any) map[string]any {
	doc := cloneJSON(orig).(map[string]any)

	// Remove conditional validation blocks that only narrow runtime fields and are not model shapes.
	delete(doc, "allOf")

	switch name {
	case "common.v1.json":
		defs := doc["$defs"].(map[string]any)
		// Preserve timestamps verbatim as string (no time.Time import).
		ts := defs["timestamp"].(map[string]any)
		delete(ts, "format")
		// Placeholders rewritten in AST to hostrestypes.LeaseRequest and *hostrestypes.UsageSummary.
		defs["hostres_lease_request"] = map[string]any{
			"type":        "string",
			"description": "The pinned hostres lease-request narrowed by faro.",
		}
		defs["hostres_usage"] = map[string]any{
			"type":        "string",
			"description": "hostres usage-summary as pinned (nullable).",
		}
	case "event.v1.json":
		defs := doc["$defs"].(map[string]any)
		// Disambiguate kind vs command.v1 kind.
		if k, ok := defs["kind"]; ok {
			defs["event_kind"] = k
			delete(defs, "kind")
		}
		if dk, ok := defs["derived_kind"]; ok {
			defs["event_derived_kind"] = dk
			delete(defs, "derived_kind")
		}
		// Promote nested payload defs to top-level $defs so go-jsonschema generates a struct for each,
		// and tag each with its registry key so post-processing records the exact generated Go type.
		if payloadDefs, ok := defs["payload"].(map[string]any); ok {
			for k, v := range payloadDefs {
				if m, ok := v.(map[string]any); ok {
					delete(m, "allOf")
					prependDescriptionMarker(m, payloadMarkerPrefix+"faro/event.v1#/$defs/payload/"+k+payloadMarkerSuffix)
				}
				defs["event_payload_"+k] = v
			}
			delete(defs, "payload")
		}
		// command_finished.result is anyOf [maintenance_result, notification_result, null] -> open any.
		if cf, ok := defs["event_payload_command_finished"].(map[string]any); ok {
			props := cf["properties"].(map[string]any)
			props["result"] = map[string]any{"description": "MaintenanceResult, NotificationResult, or null."}
		}
		rewriteLocalRefs(doc, map[string]string{
			"#/$defs/kind":         "#/$defs/event_kind",
			"#/$defs/derived_kind": "#/$defs/event_derived_kind",
		})
	case "command.v1.json":
		defs := doc["$defs"].(map[string]any)
		if k, ok := defs["kind"]; ok {
			defs["command_kind"] = k
			delete(defs, "kind")
		}
		if payloadDefs, ok := defs["payload"].(map[string]any); ok {
			for k, v := range payloadDefs {
				if m, ok := v.(map[string]any); ok {
					prependDescriptionMarker(m, payloadMarkerPrefix+"faro/command.v1#/$defs/payload/"+k+payloadMarkerSuffix)
				}
				defs["command_payload_"+k] = v
			}
			delete(defs, "payload")
		}
		rewriteLocalRefs(doc, map[string]string{
			"#/$defs/kind": "#/$defs/command_kind",
		})
	case "delivery.v1.json":
		defs := doc["$defs"].(map[string]any)
		if s, ok := defs["status"]; ok {
			defs["delivery_status"] = s
			delete(defs, "status")
		}
		if r, ok := defs["rejection"]; ok {
			defs["delivery_rejection"] = r
			delete(defs, "rejection")
		}
		rewriteLocalRefs(doc, map[string]string{
			"#/$defs/status":    "#/$defs/delivery_status",
			"#/$defs/rejection": "#/$defs/delivery_rejection",
		})
	case "gate.v1.json":
		rewriteLocalRefs(doc, map[string]string{
			"delivery.v1.json#/$defs/rejection": "delivery.v1.json#/$defs/delivery_rejection",
		})
	case "api-read.v1.json":
		defs := doc["$defs"].(map[string]any)
		// Rename task -> task_record to avoid Task + state colliding with common.v1 task_state.
		if t, ok := defs["task"]; ok {
			defs["task_record"] = t
			delete(defs, "task")
		}
		rewriteLocalRefs(doc, map[string]string{
			"#/$defs/task": "#/$defs/task_record",
		})
	case "work-type.v1.json":
		defs := doc["$defs"].(map[string]any)
		// Rename stage -> work_type_stage to avoid Stage + kind colliding with common.v1 stage_kind.
		if s, ok := defs["stage"]; ok {
			defs["work_type_stage"] = s
			delete(defs, "stage")
		}
		rewriteLocalRefs(doc, map[string]string{
			"#/$defs/stage": "#/$defs/work_type_stage",
		})
	case "config.v1.json":
		// Wildcard or ref string fields in routing.table[].
		routing := doc["properties"].(map[string]any)["routing"].(map[string]any)
		tableProps := routing["properties"].(map[string]any)["table"].(map[string]any)["items"].(map[string]any)["properties"].(map[string]any)
		for _, field := range []string{"work_type", "stage", "tier"} {
			tableProps[field] = map[string]any{"type": "string"}
		}
	}

	normalizeForCodegen(doc, false)
	return doc
}

func rewriteLocalRefs(node any, mapping map[string]string) {
	switch v := node.(type) {
	case map[string]any:
		if ref, ok := v["$ref"].(string); ok {
			if repl, hit := mapping[ref]; hit {
				v["$ref"] = repl
			}
		}
		for _, val := range v {
			rewriteLocalRefs(val, mapping)
		}
	case []any:
		for _, item := range v {
			rewriteLocalRefs(item, mapping)
		}
	}
}

func isNullBranch(node any) bool {
	m, ok := node.(map[string]any)
	return ok && len(m) == 1 && m["type"] == "null"
}

func isStringEnum(node map[string]any) bool {
	list, ok := node["enum"].([]any)
	if !ok || len(list) == 0 {
		return false
	}
	for _, it := range list {
		if _, ok := it.(string); !ok {
			return false
		}
	}
	return true
}

func normalizeForCodegen(node any, mapLevel bool) {
	switch v := node.(type) {
	case map[string]any:
		if mapLevel {
			for _, val := range v {
				normalizeForCodegen(val, false)
			}
			return
		}
		// Strip redundant sibling validation keywords alongside $ref in the staged copy
		// so go-jsonschema resolves the $ref cleanly without warnings.
		if _, hasRef := v["$ref"].(string); hasRef {
			delete(v, "type")
			delete(v, "minimum")
			delete(v, "maximum")
		}
		if _, hasType := v["type"]; !hasType {
			if isStringEnum(v) {
				v["type"] = "string"
			} else if c, hasConst := v["const"]; hasConst {
				switch cv := c.(type) {
				case string:
					v["type"] = "string"
				case bool:
					v["type"] = "boolean"
				case json.Number:
					if strings.ContainsAny(string(cv), ".eE") {
						v["type"] = "number"
					} else {
						v["type"] = "integer"
					}
				}
			}
		}
		// Normalize properties that are required and nullable (anyOf: [T, null]) so go-jsonschema emits *T.
		// We remove them from required in the staged schema and tag them with reqNullMarker in description
		// so the AST pass strips ,omitzero from their json tag (marshaling nil as JSON null).
		if props, ok := v["properties"].(map[string]any); ok {
			reqSet := make(map[string]bool)
			var reqOrder []string
			if reqList, ok := v["required"].([]any); ok {
				for _, r := range reqList {
					if s, ok := r.(string); ok {
						reqSet[s] = true
						reqOrder = append(reqOrder, s)
					}
				}
			}
			var newReq []any
			removed := make(map[string]bool)
			for _, propName := range slices.Sorted(maps.Keys(props)) {
				pm, ok := props[propName].(map[string]any)
				if !ok {
					continue
				}
				branches, hasAnyOf := pm["anyOf"].([]any)
				if hasAnyOf && len(branches) == 2 {
					var inner map[string]any
					switch {
					case isNullBranch(branches[0]):
						inner, _ = branches[1].(map[string]any)
					case isNullBranch(branches[1]):
						inner, _ = branches[0].(map[string]any)
					}
					if inner != nil {
						desc, _ := pm["description"].(string)
						unwrapped := cloneJSON(inner).(map[string]any)
						if reqSet[propName] {
							removed[propName] = true
							if desc != "" {
								unwrapped["description"] = reqNullMarker + " " + desc
							} else {
								unwrapped["description"] = reqNullMarker
							}
						} else if desc != "" {
							unwrapped["description"] = desc
						}
						props[propName] = unwrapped
					}
				}
			}
			if len(removed) > 0 {
				for _, r := range reqOrder {
					if !removed[r] {
						newReq = append(newReq, r)
					}
				}
				if len(newReq) == 0 {
					delete(v, "required")
				} else {
					v["required"] = newReq
				}
			}
		}

		for k, val := range v {
			if strings.HasPrefix(k, "x-") {
				continue
			}
			switch k {
			case "properties", "$defs":
				normalizeForCodegen(val, true)
			default:
				normalizeForCodegen(val, false)
			}
		}
	case []any:
		for _, item := range v {
			normalizeForCodegen(item, false)
		}
	}
}

func generateModels(schemas map[string]map[string]any) (map[string]string, error) {
	return generateModelsTo(schemas, filepath.Join("contract", "types_gen.go"))
}

func generateModelsTo(schemas map[string]map[string]any, dstPath string) (map[string]string, error) {
	tmpDir, err := os.MkdirTemp("", "faro-contractgen-*")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	var schemaPaths []string
	var rootArgs []string
	for _, name := range slices.Sorted(maps.Keys(schemas)) {
		staged := stageSchema(name, schemas[name])
		data, err := json.MarshalIndent(staged, "", "  ")
		if err != nil {
			return nil, fmt.Errorf("marshal staged %s: %w", name, err)
		}
		p := filepath.Join(tmpDir, name)
		if err := os.WriteFile(p, data, 0o600); err != nil {
			return nil, err
		}
		schemaPaths = append(schemaPaths, p)
		if rootType, ok := rootTypeNames[name]; ok {
			id, _ := staged["$id"].(string)
			rootArgs = append(rootArgs, "--schema-root-type", id+"="+rootType)
		}
	}

	rawOut := filepath.Join(tmpDir, "types_raw.go")
	args := []string{
		"tool", "go-jsonschema",
		"-p", "contract",
		"--tags", "json",
		"--disable-omitempty",
		"--only-models",
	}
	for _, capWord := range capitalizations {
		args = append(args, "--capitalization", capWord)
	}
	args = append(args, rootArgs...)
	args = append(args, "-o", rawOut)
	args = append(args, schemaPaths...)

	cmd := exec.Command("go", args...)
	var outBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &outBuf
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("go-jsonschema failed: %w\n%s", err, outBuf.String())
	}
	if len(bytes.TrimSpace(outBuf.Bytes())) > 0 {
		return nil, fmt.Errorf("go-jsonschema produced warnings:\n%s", outBuf.String())
	}

	if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
		return nil, err
	}
	return postProcessGeneratedFile(rawOut, dstPath)
}

// ---------------------------------------------------------------- AST post-processing

func postProcessGeneratedFile(srcPath, dstPath string) (map[string]string, error) {
	src, err := os.ReadFile(srcPath)
	if err != nil {
		return nil, err
	}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, srcPath, src, parser.ParseComments)
	if err != nil {
		return nil, fmt.Errorf("parse generated Go: %w", err)
	}
	if len(file.Imports) > 0 {
		return nil, fmt.Errorf("go-jsonschema emitted %d unexpected imports (must stay zero-import before hostres leaf)", len(file.Imports))
	}

	// Build comment map before modifying AST nodes so comments stay attached to their declarations.
	cmap := ast.NewCommentMap(fset, file, file.Comments)

	payloadTypes := make(map[string]string)

	// Rewrite placeholder types to hostres leaf types, Int64 to int64, and every float64
	// (generated from schema "type": "number") to Decimal, record payload schema key -> Go type
	// mappings, and strip ,omitzero on required-nullable fields.
	for _, decl := range file.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != token.TYPE {
			continue
		}
		for _, spec := range gd.Specs {
			ts, ok := spec.(*ast.TypeSpec)
			if !ok {
				continue
			}
			for _, cg := range []*ast.CommentGroup{gd.Doc, ts.Doc} {
				if key, found := extractAndStripPayloadMarker(cg); found {
					rewrapComment(cg)
					if prev, dup := payloadTypes[key]; dup {
						return nil, fmt.Errorf("duplicate payload type for %s: %s and %s", key, prev, ts.Name.Name)
					}
					payloadTypes[key] = ts.Name.Name
				}
			}
			switch ts.Name.Name {
			case "HostresLeaseRequest":
				ts.Assign = ts.Name.End()
				ts.Type = &ast.SelectorExpr{
					X:   &ast.Ident{NamePos: ts.Name.End(), Name: "hostrestypes"},
					Sel: &ast.Ident{NamePos: ts.Name.End(), Name: "LeaseRequest"},
				}
			case "HostresUsage":
				ts.Assign = ts.Name.End()
				ts.Type = &ast.StarExpr{
					Star: ts.Name.End(),
					X: &ast.SelectorExpr{
						X:   &ast.Ident{NamePos: ts.Name.End(), Name: "hostrestypes"},
						Sel: &ast.Ident{NamePos: ts.Name.End(), Name: "UsageSummary"},
					},
				}
			case "Int64":
				ts.Type = &ast.Ident{NamePos: ts.Name.End(), Name: "int64"}
			default:
				if rewriteFloat64TypeSpec(ts) {
					continue
				}
				rewriteFloat64Type(ts.Type)
				if st, ok := ts.Type.(*ast.StructType); ok {
					cleanStructFields(st, cmap)
				}
			}
		}
	}

	// Strip any leftover [faro:reqnull] or [faro:payload=...] markers copied onto comments,
	// dropping any CommentGroup that becomes empty so CommentGroup.Pos() never panics.
	for node, groups := range cmap {
		var keptGroups []*ast.CommentGroup
		for _, cg := range groups {
			_, payload := extractAndStripPayloadMarker(cg)
			if hasAndStripReqNullMarker(cg) || payload {
				rewrapComment(cg)
			}
			if len(cg.List) > 0 {
				keptGroups = append(keptGroups, cg)
			}
		}
		if len(keptGroups) == 0 {
			delete(cmap, node)
			switch n := node.(type) {
			case *ast.GenDecl:
				n.Doc = nil
			case *ast.TypeSpec:
				n.Doc = nil
			case *ast.Field:
				n.Doc = nil
			}
		} else {
			cmap[node] = keptGroups
		}
	}
	file.Comments = cmap.Comments()

	// Insert import hostrestypes "github.com/Shiftuia/hostres/contractv1/types".
	impDecl := &ast.GenDecl{
		Tok: token.IMPORT,
		Specs: []ast.Spec{
			&ast.ImportSpec{
				Name: ast.NewIdent("hostrestypes"),
				Path: &ast.BasicLit{Kind: token.STRING, Value: `"` + hostresTypesPkg + `"`},
			},
		},
	}
	file.Decls = append([]ast.Decl{impDecl}, file.Decls...)

	// Replace generated header comment cleanly and append the zero-import Decimal model type.
	var body bytes.Buffer
	if err := printer.Fprint(&body, fset, file); err != nil {
		return nil, fmt.Errorf("print AST: %w", err)
	}
	text := body.String()
	if idx := strings.Index(text, "package contract"); idx >= 0 {
		text = "// Code generated by github.com/atombender/go-jsonschema and internal/contractgen; DO NOT EDIT.\n\n" +
			"// Package contract holds faro's validator-free generated data models and typed enums (ADR-0003, ADR-0005).\n" +
			text[idx:] + decimalModelSource
	}
	formatted, err := format.Source([]byte(text))
	if err != nil {
		return nil, fmt.Errorf("format %s: %w", dstPath, err)
	}
	if err := os.WriteFile(dstPath, formatted, 0o644); err != nil {
		return nil, err
	}
	return payloadTypes, nil
}

func generatePayloadRegistry(specs []payloadSpec, payloadTypes map[string]string, dstPath string) error {
	if len(specs) == 0 {
		return errors.New("no payload specs collected from schemas")
	}
	seenType := make(map[string]string, len(specs))
	var buf bytes.Buffer
	buf.WriteString("// Code generated by internal/contractgen; DO NOT EDIT.\n\n")
	buf.WriteString("package decode\n\n")
	buf.WriteString("import \"github.com/Shiftuia/faro/contract\"\n\n")
	buf.WriteString("var generatedPayloadDecoders = map[string]boundedDecoder{\n")
	for _, spec := range specs {
		goType, ok := payloadTypes[spec.SchemaKey]
		if !ok || goType == "" {
			return fmt.Errorf("payload schema %s has no generated Go type in contract/types_gen.go", spec.SchemaKey)
		}
		if prev, dup := seenType[goType]; dup {
			return fmt.Errorf("payload schemas %s and %s map to the same Go type contract.%s", prev, spec.SchemaKey, goType)
		}
		seenType[goType] = spec.SchemaKey
		fmt.Fprintf(&buf, "\t%q: makeBoundedDecoder[contract.%s](%q),\n", spec.SchemaKey, goType, spec.SchemaKey)
	}
	buf.WriteString("}\n")
	if len(payloadTypes) != len(specs) {
		for _, k := range slices.Sorted(maps.Keys(payloadTypes)) {
			if !slices.ContainsFunc(specs, func(s payloadSpec) bool { return s.SchemaKey == k }) {
				return fmt.Errorf("generated payload type contract.%s for %s has no matching kind in schema", payloadTypes[k], k)
			}
		}
	}
	formatted, err := format.Source(buf.Bytes())
	if err != nil {
		return fmt.Errorf("format %s: %w", dstPath, err)
	}
	if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
		return err
	}
	return os.WriteFile(dstPath, formatted, 0o644)
}

type gateKindOptionSpec struct {
	ID                 string
	Label              string
	Effect             string
	NeedsExtendBudgetS bool
	Requires           []string
}

type gateKindSpec struct {
	Kind              string
	Actors            []string
	DefaultOption     string
	AgentDefault      bool
	AgentOptionEffect string
	FixedOptions      []gateKindOptionSpec
}

// collectGateKindSpecs validates and extracts x-faro-gate-kinds from contracts/gate.v1.json
// against common.v1.json and event.v1.json using structured members only, failing closed on
// unknown members or ill-typed values (ADR-0002 §4, review 0007 R3-11, verification 0008 R4-1/R4-6).
func collectGateKindSpecs(schemas map[string]map[string]any, gateRaw []byte) ([]gateKindSpec, error) {
	specs, _, err := collectGateKindSpecsWithAutoDefaults(schemas, gateRaw)
	return specs, err
}

func collectGateKindSpecsWithAutoDefaults(schemas map[string]map[string]any, gateRaw []byte) ([]gateKindSpec, map[string]bool, error) {
	commonDoc, ok := schemas["common.v1.json"]
	if !ok {
		return nil, nil, errors.New("missing schema common.v1.json")
	}
	gateDoc, ok := schemas["gate.v1.json"]
	if !ok {
		return nil, nil, errors.New("missing schema gate.v1.json")
	}
	eventDoc, ok := schemas["event.v1.json"]
	if !ok {
		return nil, nil, errors.New("missing schema event.v1.json")
	}
	commonDefs, ok := commonDoc["$defs"].(map[string]any)
	if !ok {
		return nil, nil, errors.New("common.v1.json: missing $defs")
	}
	gateKindsEnum, err := stringEnumSet(commonDefs, "gate_kind")
	if err != nil {
		return nil, nil, fmt.Errorf("common.v1.json: %w", err)
	}
	gateEffectsEnum, err := stringEnumSet(commonDefs, "gate_effect")
	if err != nil {
		return nil, nil, fmt.Errorf("common.v1.json: %w", err)
	}
	actorKindsEnum, err := stringEnumSet(commonDefs, "actor_kind")
	if err != nil {
		return nil, nil, fmt.Errorf("common.v1.json: %w", err)
	}
	autoDefaultOptions, err := stringEnumSet(commonDefs, "auto_default_option")
	if err != nil {
		return nil, nil, fmt.Errorf("common.v1.json: %w", err)
	}
	allowedGateActors, err := gateAllowedActorSet(gateDoc)
	if err != nil {
		return nil, nil, fmt.Errorf("gate.v1.json: %w", err)
	}
	allowedRequires, err := gateAnswerValueFields(eventDoc)
	if err != nil {
		return nil, nil, fmt.Errorf("event.v1.json: %w", err)
	}
	docOptionOrder, err := extractGateKindOptionOrder(gateRaw)
	if err != nil {
		return nil, nil, fmt.Errorf("gate.v1.json: %w", err)
	}

	rawKinds, ok := gateDoc["x-faro-gate-kinds"].(map[string]any)
	if !ok || len(rawKinds) == 0 {
		return nil, nil, errors.New("gate.v1.json: missing or empty x-faro-gate-kinds")
	}
	for _, kind := range slices.Sorted(maps.Keys(gateKindsEnum)) {
		if _, exists := rawKinds[kind]; !exists {
			return nil, nil, fmt.Errorf("gate.v1.json: x-faro-gate-kinds missing gate kind %q", kind)
		}
	}
	gateDefs, _ := gateDoc["$defs"].(map[string]any)

	allowedKindMembers := map[string]bool{
		"actors":        true,
		"agent_default": true,
		"agent_options": true,
		"deadline":      true,
		"default":       true,
		"options":       true,
	}
	allowedAgentMembers := map[string]bool{
		"effect": true,
		"note":   true,
	}
	allowedOptionMembers := map[string]bool{
		"effect":   true,
		"label":    true,
		"note":     true,
		"requires": true,
	}

	var specs []gateKindSpec
	for _, kind := range slices.Sorted(maps.Keys(rawKinds)) {
		if !gateKindsEnum[kind] {
			return nil, nil, fmt.Errorf("gate.v1.json: x-faro-gate-kinds has unknown gate kind %q", kind)
		}
		entry, ok := rawKinds[kind].(map[string]any)
		if !ok {
			return nil, nil, fmt.Errorf("gate.v1.json: x-faro-gate-kinds.%s is not an object", kind)
		}
		for k := range entry {
			if !allowedKindMembers[k] {
				return nil, nil, fmt.Errorf("gate.v1.json: x-faro-gate-kinds.%s has unknown member %q", kind, k)
			}
		}
		if dl, hasDL := entry["deadline"]; hasDL {
			if _, ok := dl.(string); !ok {
				return nil, nil, fmt.Errorf("gate.v1.json: x-faro-gate-kinds.%s.deadline must be a string", kind)
			}
		}
		rawActors, ok := entry["actors"].([]any)
		if !ok || len(rawActors) == 0 {
			return nil, nil, fmt.Errorf("gate.v1.json: x-faro-gate-kinds.%s missing actors", kind)
		}
		actors := make([]string, 0, len(rawActors))
		seenActors := make(map[string]bool, len(rawActors))
		for _, item := range rawActors {
			a, ok := item.(string)
			if !ok || !actorKindsEnum[a] || !allowedGateActors[a] {
				return nil, nil, fmt.Errorf("gate.v1.json: x-faro-gate-kinds.%s has unknown or disallowed actor %v", kind, item)
			}
			if seenActors[a] {
				return nil, nil, fmt.Errorf("gate.v1.json: x-faro-gate-kinds.%s has duplicate actor %q", kind, a)
			}
			seenActors[a] = true
			actors = append(actors, a)
		}

		agentDefaultRaw, hasAgentDefault := entry["agent_default"]
		agentDefault, ok := agentDefaultRaw.(bool)
		if !hasAgentDefault || !ok {
			return nil, nil, fmt.Errorf("gate.v1.json: x-faro-gate-kinds.%s.agent_default must be a boolean", kind)
		}

		spec := gateKindSpec{
			Kind:         kind,
			Actors:       actors,
			AgentDefault: agentDefault,
		}

		defaultRaw, hasDefault := entry["default"]
		if agentDefault {
			if hasDefault {
				return nil, nil, fmt.Errorf("gate.v1.json: x-faro-gate-kinds.%s forbids default when agent_default is true", kind)
			}
		} else {
			defStr, ok := defaultRaw.(string)
			if !hasDefault || !ok || !validContractKey(defStr) {
				return nil, nil, fmt.Errorf("gate.v1.json: x-faro-gate-kinds.%s.default must be an option id", kind)
			}
			spec.DefaultOption = defStr
		}

		agentOptsRaw, hasAgentOpts := entry["agent_options"]
		if agentDefault {
			if !hasAgentOpts {
				return nil, nil, fmt.Errorf("gate.v1.json: x-faro-gate-kinds.%s requires agent_options when agent_default is true", kind)
			}
			ao, ok := agentOptsRaw.(map[string]any)
			if !ok {
				return nil, nil, fmt.Errorf("gate.v1.json: x-faro-gate-kinds.%s.agent_options must be an object", kind)
			}
			for k := range ao {
				if !allowedAgentMembers[k] {
					return nil, nil, fmt.Errorf("gate.v1.json: x-faro-gate-kinds.%s.agent_options has unknown member %q", kind, k)
				}
			}
			if note, hasNote := ao["note"]; hasNote {
				if _, ok := note.(string); !ok {
					return nil, nil, fmt.Errorf("gate.v1.json: x-faro-gate-kinds.%s.agent_options.note must be a string", kind)
				}
			}
			eff, ok := ao["effect"].(string)
			if !ok || !gateEffectsEnum[eff] {
				return nil, nil, fmt.Errorf("gate.v1.json: x-faro-gate-kinds.%s.agent_options has unknown effect %v", kind, ao["effect"])
			}
			spec.AgentOptionEffect = eff
		} else if hasAgentOpts {
			return nil, nil, fmt.Errorf("gate.v1.json: x-faro-gate-kinds.%s forbids agent_options when agent_default is false", kind)
		}

		rawOpts, ok := entry["options"].(map[string]any)
		if !ok || len(rawOpts) == 0 {
			return nil, nil, fmt.Errorf("gate.v1.json: x-faro-gate-kinds.%s missing options", kind)
		}
		optIDs, err := resolveOptionOrder(kind, rawOpts, gateDefs, docOptionOrder)
		if err != nil {
			return nil, nil, fmt.Errorf("gate.v1.json: x-faro-gate-kinds.%s: %w", kind, err)
		}
		for _, optID := range optIDs {
			if !validContractKey(optID) {
				return nil, nil, fmt.Errorf("gate.v1.json: x-faro-gate-kinds.%s.options.%q is not a valid option key", kind, optID)
			}
			optObj, ok := rawOpts[optID].(map[string]any)
			if !ok {
				return nil, nil, fmt.Errorf("gate.v1.json: x-faro-gate-kinds.%s.options.%s is not an object", kind, optID)
			}
			for k := range optObj {
				if !allowedOptionMembers[k] {
					return nil, nil, fmt.Errorf("gate.v1.json: x-faro-gate-kinds.%s.options.%s has unknown member %q", kind, optID, k)
				}
			}
			if note, hasNote := optObj["note"]; hasNote {
				if _, ok := note.(string); !ok {
					return nil, nil, fmt.Errorf("gate.v1.json: x-faro-gate-kinds.%s.options.%s.note must be a string", kind, optID)
				}
			}
			eff, ok := optObj["effect"].(string)
			if !ok || !gateEffectsEnum[eff] {
				return nil, nil, fmt.Errorf("gate.v1.json: x-faro-gate-kinds.%s.options.%s has unknown effect %v", kind, optID, optObj["effect"])
			}
			label, ok := optObj["label"].(string)
			if !ok || !utf8.ValidString(label) || utf8.RuneCountInString(label) < 1 || utf8.RuneCountInString(label) > 200 {
				return nil, nil, fmt.Errorf("gate.v1.json: x-faro-gate-kinds.%s.options.%s.label must be 1..200 characters", kind, optID)
			}
			needsExtendBudget := false
			var requires []string
			if reqRaw, hasReq := optObj["requires"]; hasReq {
				reqList, ok := reqRaw.([]any)
				if !ok {
					return nil, nil, fmt.Errorf("gate.v1.json: x-faro-gate-kinds.%s.options.%s.requires must be an array", kind, optID)
				}
				seenReq := make(map[string]bool, len(reqList))
				for _, item := range reqList {
					field, ok := item.(string)
					if !ok || !allowedRequires[field] {
						return nil, nil, fmt.Errorf("gate.v1.json: x-faro-gate-kinds.%s.options.%s.requires has unknown member %v", kind, optID, item)
					}
					if seenReq[field] {
						return nil, nil, fmt.Errorf("gate.v1.json: x-faro-gate-kinds.%s.options.%s.requires duplicates %q", kind, optID, field)
					}
					seenReq[field] = true
					requires = append(requires, field)
					switch field {
					case "extend_budget_s":
						needsExtendBudget = true
					default:
						return nil, nil, fmt.Errorf("gate.v1.json: x-faro-gate-kinds.%s.options.%s.requires field %q has no generated flag", kind, optID, field)
					}
				}
			}
			// Step 3j (review 0012): any option eligible as a timed auto-default must stop
			// (effect "cancel") and must not require any human-supplied answer value.
			if autoDefaultOptions[optID] {
				if eff != "cancel" {
					return nil, nil, fmt.Errorf("gate.v1.json: x-faro-gate-kinds.%s.options.%s is a timed auto-default option and must have effect %q, got %q", kind, optID, "cancel", eff)
				}
				if len(requires) > 0 {
					return nil, nil, fmt.Errorf("gate.v1.json: x-faro-gate-kinds.%s.options.%s is a timed auto-default option and cannot require human answer values %v", kind, optID, requires)
				}
			}
			spec.FixedOptions = append(spec.FixedOptions, gateKindOptionSpec{
				ID:                 optID,
				Label:              label,
				Effect:             eff,
				NeedsExtendBudgetS: needsExtendBudget,
				Requires:           requires,
			})
		}
		if !spec.AgentDefault {
			var defOpt *gateKindOptionSpec
			for i := range spec.FixedOptions {
				if spec.FixedOptions[i].ID == spec.DefaultOption {
					defOpt = &spec.FixedOptions[i]
					break
				}
			}
			if defOpt == nil {
				return nil, nil, fmt.Errorf("gate.v1.json: x-faro-gate-kinds.%s default %q is not a fixed option", kind, spec.DefaultOption)
			}
			if kind == "failure" && !autoDefaultOptions[defOpt.ID] {
				return nil, nil, fmt.Errorf("gate.v1.json: x-faro-gate-kinds.%s default %q must be an auto_default_option", kind, defOpt.ID)
			}
			if autoDefaultOptions[defOpt.ID] {
				if defOpt.Effect != "cancel" || len(defOpt.Requires) > 0 {
					return nil, nil, fmt.Errorf("gate.v1.json: x-faro-gate-kinds.%s timed default %q must stop with no required values", kind, defOpt.ID)
				}
			}
		}
		specs = append(specs, spec)
	}
	return specs, autoDefaultOptions, nil
}

// validContractKey is the shared key rule (keyrule.go, which is also emitted into core/task) plus a ban on '<'
// and '>', so the retired `<…>` gate sentinel cannot come back (review 0009 R4-1; one rule since K-7).
func validContractKey(s string) bool {
	return validKey(s) && !strings.ContainsAny(s, "<>")
}

func gateAllowedActorSet(gateDoc map[string]any) (map[string]bool, error) {
	props, ok := gateDoc["properties"].(map[string]any)
	if !ok {
		return nil, errors.New("missing properties")
	}
	aa, ok := props["allowed_actors"].(map[string]any)
	if !ok {
		return nil, errors.New("missing properties.allowed_actors")
	}
	items, ok := aa["items"].(map[string]any)
	if !ok {
		return nil, errors.New("missing properties.allowed_actors.items")
	}
	rawEnum, ok := items["enum"].([]any)
	if !ok || len(rawEnum) == 0 {
		return nil, errors.New("missing properties.allowed_actors.items.enum")
	}
	out := make(map[string]bool, len(rawEnum))
	for _, v := range rawEnum {
		s, ok := v.(string)
		if !ok || s == "" {
			return nil, errors.New("non-string value in properties.allowed_actors.items.enum")
		}
		out[s] = true
	}
	return out, nil
}

func gateAnswerValueFields(eventDoc map[string]any) (map[string]bool, error) {
	defs, ok := eventDoc["$defs"].(map[string]any)
	if !ok {
		return nil, errors.New("missing $defs")
	}
	payloads, ok := defs["payload"].(map[string]any)
	if !ok {
		return nil, errors.New("missing $defs/payload")
	}
	ga, ok := payloads["gate_answered"].(map[string]any)
	if !ok {
		return nil, errors.New("missing $defs/payload/gate_answered")
	}
	props, ok := ga["properties"].(map[string]any)
	if !ok {
		return nil, errors.New("missing $defs/payload/gate_answered/properties")
	}
	out := make(map[string]bool)
	for name := range props {
		if name == "gate_id" || name == "option" || name == "reason" {
			continue
		}
		out[name] = true
	}
	return out, nil
}

func resolveOptionOrder(kind string, rawOpts map[string]any, gateDefs map[string]any, docOrder map[string][]string) ([]string, error) {
	ids := docOrder[kind]
	if len(ids) != len(rawOpts) {
		return nil, errors.New("cannot determine document option order")
	}
	for _, id := range ids {
		if _, exists := rawOpts[id]; !exists {
			return nil, fmt.Errorf("document option %q is missing from the options table", id)
		}
	}
	if def, exists := gateDefs["options_"+kind]; exists {
		defObj, _ := def.(map[string]any)
		rawEnum, ok := defObj["enum"].([]any)
		if !ok || len(rawEnum) != len(ids) {
			return nil, fmt.Errorf("$defs/options_%s must enumerate all fixed options", kind)
		}
		for i, id := range ids {
			if rawEnum[i] != id {
				return nil, fmt.Errorf("$defs/options_%s enum order differs from document option order at entry %d (want %q)", kind, i+1, id)
			}
		}
	}
	return ids, nil
}

func extractGateKindOptionOrder(gateRaw []byte) (map[string][]string, error) {
	if len(gateRaw) == 0 {
		return nil, nil
	}
	root, err := parseRawObject(gateRaw)
	if err != nil {
		return nil, err
	}
	rawKinds, ok := root["x-faro-gate-kinds"]
	if !ok {
		return nil, nil
	}
	kinds, err := parseRawObject(rawKinds)
	if err != nil {
		return nil, err
	}
	out := make(map[string][]string, len(kinds))
	for kind, rawKind := range kinds {
		km, err := parseRawObject(rawKind)
		if err != nil {
			return nil, err
		}
		rawOpts, ok := km["options"]
		if !ok {
			continue
		}
		keys, err := orderedObjectKeys(rawOpts)
		if err != nil {
			return nil, err
		}
		out[kind] = keys
	}
	return out, nil
}

func parseRawObject(raw []byte) (map[string]json.RawMessage, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if tok != json.Delim('{') {
		return nil, errors.New("expected JSON object")
	}
	m := make(map[string]json.RawMessage)
	for dec.More() {
		kt, err := dec.Token()
		if err != nil {
			return nil, err
		}
		key, ok := kt.(string)
		if !ok {
			return nil, errors.New("expected JSON object key")
		}
		if _, dup := m[key]; dup {
			return nil, fmt.Errorf("duplicate member name %q", key)
		}
		var val json.RawMessage
		if err := dec.Decode(&val); err != nil {
			return nil, err
		}
		m[key] = val
	}
	if end, err := dec.Token(); err != nil || end != json.Delim('}') {
		return nil, errors.New("expected closing '}'")
	}
	return m, nil
}

func orderedObjectKeys(raw []byte) ([]string, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if tok != json.Delim('{') {
		return nil, errors.New("expected JSON object")
	}
	var keys []string
	seen := make(map[string]bool)
	for dec.More() {
		kt, err := dec.Token()
		if err != nil {
			return nil, err
		}
		ks, ok := kt.(string)
		if !ok {
			return nil, errors.New("expected JSON object key")
		}
		if seen[ks] {
			return nil, fmt.Errorf("duplicate member name %q", ks)
		}
		seen[ks] = true
		keys = append(keys, ks)
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			return nil, err
		}
	}
	if end, err := dec.Token(); err != nil || end != json.Delim('}') {
		return nil, errors.New("expected closing '}'")
	}
	return keys, nil
}

func stringEnumSet(defs map[string]any, name string) (map[string]bool, error) {
	def, ok := defs[name].(map[string]any)
	if !ok {
		return nil, fmt.Errorf("missing $defs/%s", name)
	}
	raw, ok := def["enum"].([]any)
	if !ok || len(raw) == 0 {
		return nil, fmt.Errorf("missing or empty $defs/%s/enum", name)
	}
	out := make(map[string]bool, len(raw))
	for _, item := range raw {
		s, ok := item.(string)
		if !ok || s == "" {
			return nil, fmt.Errorf("non-string value in $defs/%s/enum", name)
		}
		out[s] = true
	}
	return out, nil
}

func enumConstName(prefix, val string) string {
	var b strings.Builder
	b.WriteString(prefix)
	for part := range strings.SplitSeq(val, "_") {
		if part == "" {
			continue
		}
		b.WriteString(strings.ToUpper(part[:1]))
		b.WriteString(part[1:])
	}
	return b.String()
}

func generateGateKindsTable(schemas map[string]map[string]any, gateRaw []byte, dstPath string) error {
	specs, err := collectGateKindSpecs(schemas, gateRaw)
	if err != nil {
		return err
	}
	return writeGateKindsTable(specs, dstPath)
}

func writeGateKindsTable(specs []gateKindSpec, dstPath string) error {
	var buf bytes.Buffer
	buf.WriteString("// Code generated by internal/contractgen from contracts/gate.v1.json (x-faro-gate-kinds); DO NOT EDIT.\n\n")
	buf.WriteString("package contract\n\n")
	buf.WriteString("// GateKindOptionSpec defines one fixed option of a gate kind generated from gate.v1 x-faro-gate-kinds.\n")
	buf.WriteString("type GateKindOptionSpec struct {\n")
	buf.WriteString("\tID                 Key\n")
	buf.WriteString("\tLabel              Label\n")
	buf.WriteString("\tEffect             GateEffect\n")
	buf.WriteString("\tNeedsExtendBudgetS bool\n")
	buf.WriteString("}\n\n")
	buf.WriteString("// GateKindSpec defines the contract metadata for one gate kind generated from gate.v1 x-faro-gate-kinds.\n")
	buf.WriteString("type GateKindSpec struct {\n")
	buf.WriteString("\tKind              GateKind\n")
	buf.WriteString("\tActors            []ActorKind\n")
	buf.WriteString("\tDefaultOption     Key\n")
	buf.WriteString("\tAgentDefault      bool\n")
	buf.WriteString("\tAgentOptionEffect GateEffect\n")
	buf.WriteString("\tFixedOptions      []GateKindOptionSpec\n")
	buf.WriteString("}\n\n")
	buf.WriteString("// GateKindTable returns a fresh GateKindSpec derived from gate.v1 x-faro-gate-kinds for kind.\n")
	buf.WriteString("func GateKindTable(kind GateKind) (GateKindSpec, bool) {\n")
	buf.WriteString("\tswitch kind {\n")
	for _, sp := range specs {
		kindConst := enumConstName("GateKind", sp.Kind)
		fmt.Fprintf(&buf, "\tcase %s:\n", kindConst)
		buf.WriteString("\t\treturn GateKindSpec{\n")
		fmt.Fprintf(&buf, "\t\t\tKind: %s,\n", kindConst)
		buf.WriteString("\t\t\tActors: []ActorKind{")
		for i, a := range sp.Actors {
			if i > 0 {
				buf.WriteString(", ")
			}
			buf.WriteString(enumConstName("ActorKind", a))
		}
		buf.WriteString("},\n")
		if sp.DefaultOption != "" {
			fmt.Fprintf(&buf, "\t\t\tDefaultOption: Key(%q),\n", sp.DefaultOption)
		}
		if sp.AgentDefault {
			buf.WriteString("\t\t\tAgentDefault: true,\n")
		}
		if sp.AgentOptionEffect != "" {
			fmt.Fprintf(&buf, "\t\t\tAgentOptionEffect: %s,\n", enumConstName("GateEffect", sp.AgentOptionEffect))
		}
		buf.WriteString("\t\t\tFixedOptions: []GateKindOptionSpec{\n")
		for _, fo := range sp.FixedOptions {
			fmt.Fprintf(&buf, "\t\t\t\t{ID: Key(%q), Label: Label(%q), Effect: %s, NeedsExtendBudgetS: %t},\n",
				fo.ID, fo.Label, enumConstName("GateEffect", fo.Effect), fo.NeedsExtendBudgetS)
		}
		buf.WriteString("\t\t\t},\n")
		buf.WriteString("\t\t}, true\n")
	}
	buf.WriteString("\tdefault:\n")
	buf.WriteString("\t\treturn GateKindSpec{}, false\n")
	buf.WriteString("\t}\n")
	buf.WriteString("}\n")

	formatted, err := format.Source(buf.Bytes())
	if err != nil {
		return fmt.Errorf("format %s: %w", dstPath, err)
	}
	if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
		return err
	}
	return os.WriteFile(dstPath, formatted, 0o644)
}

type resourceProfileSpec struct {
	Profile   string
	Class     string
	CPUTokens int
	MemMiB    int
	GPU       string
}

func collectResourceProfileSpecs(schemas map[string]map[string]any) ([]resourceProfileSpec, error) {
	commonDoc, ok := schemas["common.v1.json"]
	if !ok {
		return nil, errors.New("missing schema common.v1.json")
	}
	wtDoc, ok := schemas["work-type.v1.json"]
	if !ok {
		return nil, errors.New("missing schema work-type.v1.json")
	}
	commonDefs, ok := commonDoc["$defs"].(map[string]any)
	if !ok {
		return nil, errors.New("common.v1.json: missing $defs")
	}
	resourceClasses, err := stringEnumSet(commonDefs, "resource_class")
	if err != nil {
		return nil, fmt.Errorf("common.v1.json: %w", err)
	}
	rawProfiles, ok := wtDoc["x-faro-resource-profiles"].(map[string]any)
	if !ok || len(rawProfiles) == 0 {
		return nil, errors.New("work-type.v1.json: missing or empty x-faro-resource-profiles")
	}
	for _, name := range slices.Sorted(maps.Keys(resourceClasses)) {
		if _, exists := rawProfiles[name]; !exists {
			return nil, fmt.Errorf("work-type.v1.json: x-faro-resource-profiles missing resource_class %q", name)
		}
	}
	allowedFields := map[string]bool{
		"class":      true,
		"cpu_tokens": true,
		"mem_mib":    true,
		"gpu":        true,
	}
	specs := make([]resourceProfileSpec, 0, len(rawProfiles))
	for _, name := range slices.Sorted(maps.Keys(rawProfiles)) {
		if !resourceClasses[name] {
			return nil, fmt.Errorf("work-type.v1.json: x-faro-resource-profiles has unknown profile %q", name)
		}
		entry, ok := rawProfiles[name].(map[string]any)
		if !ok {
			return nil, fmt.Errorf("work-type.v1.json: x-faro-resource-profiles.%s is not an object", name)
		}
		for k := range entry {
			if !allowedFields[k] {
				return nil, fmt.Errorf("work-type.v1.json: x-faro-resource-profiles.%s has unknown member %q", name, k)
			}
		}
		classStr, ok := entry["class"].(string)
		if !ok || classStr != "work" {
			return nil, fmt.Errorf("work-type.v1.json: x-faro-resource-profiles.%s.class must be \"work\", got %v", name, entry["class"])
		}
		cpuTokens, ok := schemaIntField(entry, "cpu_tokens")
		if !ok || cpuTokens < 1 {
			return nil, fmt.Errorf("work-type.v1.json: x-faro-resource-profiles.%s.cpu_tokens must be >= 1", name)
		}
		memMiB, ok := schemaIntField(entry, "mem_mib")
		if !ok || memMiB < 1 {
			return nil, fmt.Errorf("work-type.v1.json: x-faro-resource-profiles.%s.mem_mib must be >= 1", name)
		}
		gpuStr, ok := entry["gpu"].(string)
		if !ok || (gpuStr != "none" && gpuStr != "exclusive") {
			return nil, fmt.Errorf("work-type.v1.json: x-faro-resource-profiles.%s.gpu must be \"none\" or \"exclusive\", got %v", name, entry["gpu"])
		}
		specs = append(specs, resourceProfileSpec{
			Profile:   name,
			Class:     classStr,
			CPUTokens: cpuTokens,
			MemMiB:    memMiB,
			GPU:       gpuStr,
		})
	}
	return specs, nil
}

func writeResourceProfilesTable(specs []resourceProfileSpec, dstPath string) error {
	var buf bytes.Buffer
	buf.WriteString("// Code generated by internal/contractgen from contracts/work-type.v1.json (x-faro-resource-profiles); DO NOT EDIT.\n\n")
	buf.WriteString("package contract\n\n")
	fmt.Fprintf(&buf, "import (\n\thostrestypes %q\n)\n\n", hostresTypesPkg)
	buf.WriteString("// ResourceProfileSpec defines one hostres resource profile generated from work-type.v1 x-faro-resource-profiles.\n")
	buf.WriteString("type ResourceProfileSpec struct {\n")
	buf.WriteString("\tProfile   ResourceClass\n")
	buf.WriteString("\tClass     hostrestypes.Class\n")
	buf.WriteString("\tCPUTokens int\n")
	buf.WriteString("\tMemMiB    int\n")
	buf.WriteString("\tGPU       hostrestypes.GPU\n")
	buf.WriteString("}\n\n")
	buf.WriteString("// LeaseRequest constructs a hostres LeaseRequest from this resource profile.\n")
	buf.WriteString("func (p ResourceProfileSpec) LeaseRequest(requestID UUID, maxHoldS int, holderLabel string) HostresLeaseRequest {\n")
	buf.WriteString("\thold := maxHoldS\n")
	buf.WriteString("\tlabel := hostrestypes.Label(holderLabel)\n")
	buf.WriteString("\treturn HostresLeaseRequest{\n")
	buf.WriteString("\t\tRequestID:   hostrestypes.RequestID(requestID),\n")
	buf.WriteString("\t\tClass:       p.Class,\n")
	buf.WriteString("\t\tCPUTokens:   p.CPUTokens,\n")
	buf.WriteString("\t\tMemMiB:      p.MemMiB,\n")
	buf.WriteString("\t\tGPU:         p.GPU,\n")
	buf.WriteString("\t\tMaxHoldS:    &hold,\n")
	buf.WriteString("\t\tHolderLabel: &label,\n")
	buf.WriteString("\t}\n")
	buf.WriteString("}\n\n")
	buf.WriteString("// ResourceProfileTable returns the ResourceProfileSpec generated from work-type.v1 x-faro-resource-profiles.\n")
	buf.WriteString("func ResourceProfileTable(profile ResourceClass) (ResourceProfileSpec, bool) {\n")
	buf.WriteString("\tswitch profile {\n")
	for _, sp := range specs {
		profileConst := enumConstName("ResourceClass", sp.Profile)
		fmt.Fprintf(&buf, "\tcase %s:\n", profileConst)
		buf.WriteString("\t\treturn ResourceProfileSpec{\n")
		fmt.Fprintf(&buf, "\t\t\tProfile:   %s,\n", profileConst)
		fmt.Fprintf(&buf, "\t\t\tClass:     hostrestypes.Class(%q),\n", sp.Class)
		fmt.Fprintf(&buf, "\t\t\tCPUTokens: %d,\n", sp.CPUTokens)
		fmt.Fprintf(&buf, "\t\t\tMemMiB:    %d,\n", sp.MemMiB)
		fmt.Fprintf(&buf, "\t\t\tGPU:       hostrestypes.GPU(%q),\n", sp.GPU)
		buf.WriteString("\t\t}, true\n")
	}
	buf.WriteString("\tdefault:\n")
	buf.WriteString("\t\treturn ResourceProfileSpec{}, false\n")
	buf.WriteString("\t}\n")
	buf.WriteString("}\n")

	formatted, err := format.Source(buf.Bytes())
	if err != nil {
		return fmt.Errorf("format %s: %w", dstPath, err)
	}
	if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
		return err
	}
	return os.WriteFile(dstPath, formatted, 0o644)
}

// rewriteFloat64TypeSpec turns any top-level type derived from a schema "type": "number"
// (float64 or *float64) into a type alias to Decimal or *Decimal, driven purely by the
// schema type rather than Go identifiers (review 0006 R2-4).
func rewriteFloat64TypeSpec(ts *ast.TypeSpec) bool {
	if id, ok := ts.Type.(*ast.Ident); ok && id.Name == "float64" {
		ts.Assign = ts.Name.End()
		ts.Type = &ast.Ident{NamePos: ts.Name.End(), Name: "Decimal"}
		return true
	}
	if star, ok := ts.Type.(*ast.StarExpr); ok {
		if id, ok := star.X.(*ast.Ident); ok && id.Name == "float64" {
			ts.Assign = ts.Name.End()
			ts.Type = &ast.StarExpr{
				Star: ts.Name.End(),
				X:    &ast.Ident{NamePos: ts.Name.End(), Name: "Decimal"},
			}
			return true
		}
	}
	return false
}

// rewriteFloat64Type replaces every float64 type reference in expr (struct fields, slices,
// maps, pointers) with Decimal so every schema "type": "number" maps to contract.Decimal.
func rewriteFloat64Type(expr ast.Expr) {
	switch t := expr.(type) {
	case *ast.Ident:
		if t.Name == "float64" {
			t.Name = "Decimal"
		}
	case *ast.StarExpr:
		rewriteFloat64Type(t.X)
	case *ast.ArrayType:
		rewriteFloat64Type(t.Elt)
	case *ast.MapType:
		rewriteFloat64Type(t.Key)
		rewriteFloat64Type(t.Value)
	case *ast.StructType:
		if t.Fields != nil {
			for _, f := range t.Fields.List {
				rewriteFloat64Type(f.Type)
			}
		}
	case *ast.ParenExpr:
		rewriteFloat64Type(t.X)
	}
}

func cleanStructFields(st *ast.StructType, cmap ast.CommentMap) {
	for _, field := range st.Fields.List {
		// Unwrap *HostresUsage -> HostresUsage (already *hostrestypes.UsageSummary).
		if star, ok := field.Type.(*ast.StarExpr); ok {
			if id, ok := star.X.(*ast.Ident); ok && id.Name == "HostresUsage" {
				field.Type = &ast.Ident{NamePos: star.Pos(), Name: "HostresUsage"}
			}
		}
		if hasAndStripReqNullMarker(field.Doc) {
			rewrapComment(field.Doc)
			stripOmitZeroTag(field)
			if len(field.Doc.List) == 0 {
				field.Doc = nil
				delete(cmap, field)
			}
		}
	}
}

func extractAndStripPayloadMarker(cg *ast.CommentGroup) (string, bool) {
	if cg == nil {
		return "", false
	}
	key := ""
	found := false
	var kept []*ast.Comment
	for _, c := range cg.List {
		start := strings.Index(c.Text, payloadMarkerPrefix)
		if start < 0 {
			kept = append(kept, c)
			continue
		}
		rest := c.Text[start+len(payloadMarkerPrefix):]
		end := strings.Index(rest, payloadMarkerSuffix)
		if end < 0 {
			kept = append(kept, c)
			continue
		}
		key = rest[:end]
		found = true
		marker := c.Text[start : start+len(payloadMarkerPrefix)+end+len(payloadMarkerSuffix)]
		cleaned := strings.ReplaceAll(c.Text, marker+" ", "")
		cleaned = strings.ReplaceAll(cleaned, marker, "")
		if strings.TrimSpace(strings.TrimPrefix(cleaned, "//")) != "" {
			c.Text = cleaned
			kept = append(kept, c)
		}
	}
	if found {
		cg.List = kept
	}
	return key, found
}

func hasAndStripReqNullMarker(cg *ast.CommentGroup) bool {
	if cg == nil {
		return false
	}
	found := false
	var kept []*ast.Comment
	for _, c := range cg.List {
		if strings.Contains(c.Text, reqNullMarker) {
			found = true
			cleaned := strings.ReplaceAll(c.Text, reqNullMarker+" ", "")
			cleaned = strings.ReplaceAll(cleaned, reqNullMarker, "")
			if strings.TrimSpace(strings.TrimPrefix(cleaned, "//")) != "" {
				c.Text = cleaned
				kept = append(kept, c)
			}
		} else {
			kept = append(kept, c)
		}
	}
	if found {
		cg.List = kept
	}
	return found
}

// commentWrap is the width, in runes and including the leading //, that refilled comments wrap to.
const commentWrap = 80

// rewrapComment refills a // comment group after a marker was stripped from it, so the first line is no
// longer cut short where the marker stood (K-9). Blank // lines stay as paragraph breaks.
func rewrapComment(cg *ast.CommentGroup) {
	if cg == nil || len(cg.List) == 0 {
		return
	}
	var paragraphs [][]string
	var words []string
	for _, c := range cg.List {
		text, ok := strings.CutPrefix(c.Text, "//")
		if !ok {
			return // a /* */ comment: leave the group as it is
		}
		if strings.HasPrefix(text, "  ") || strings.HasPrefix(text, "\t") || strings.HasPrefix(strings.TrimSpace(text), "- ") {
			return // indented text or a list: refilling would flatten it
		}
		fields := strings.Fields(text)
		if len(fields) == 0 {
			paragraphs = append(paragraphs, words)
			words = nil
			continue
		}
		words = append(words, fields...)
	}
	paragraphs = append(paragraphs, words)
	var out []*ast.Comment
	emit := func(line string) {
		out = append(out, &ast.Comment{Text: line})
	}
	for i, para := range paragraphs {
		if i > 0 {
			emit("//")
		}
		line := "//"
		for _, w := range para {
			if line != "//" && utf8.RuneCountInString(line)+1+utf8.RuneCountInString(w) > commentWrap {
				emit(line)
				line = "//"
			}
			line += " " + w
		}
		if line != "//" {
			emit(line)
		}
	}
	// Reuse the original positions, ending on the original last line, so the printer keeps the group
	// attached to its declaration. A refill that needs more lines than the original keeps it unchanged.
	orig := cg.List
	if len(out) > len(orig) {
		return
	}
	for i := range out {
		out[i].Slash = orig[len(orig)-len(out)+i].Slash
	}
	cg.List = out
}

func stripOmitZeroTag(field *ast.Field) {
	if field.Tag == nil {
		return
	}
	val := field.Tag.Value
	val = strings.ReplaceAll(val, ",omitzero", "")
	val = strings.ReplaceAll(val, ",omitempty", "")
	field.Tag.Value = val
}
