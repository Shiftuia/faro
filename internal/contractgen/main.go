// Command contractgen generates the validator-free contract models package from contracts/*.v1.json
// using the pinned go-jsonschema tool, maps hostres $ids to github.com/Shiftuia/hostres/contractv1/types,
// and emits agent-facing wire copies under contracts/wire/ (ADR-0003, ADR-0005).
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
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

const (
	hostresTypesPkg = "github.com/Shiftuia/hostres/contractv1/types"
	reqNullMarker   = "[faro:reqnull]"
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
	if err := generateWireCopies(schemas, filepath.Join("contracts", "wire")); err != nil {
		return err
	}
	if err := generateModels(schemas); err != nil {
		return err
	}
	return nil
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
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			return nil, fmt.Errorf("parse %s: %w", e.Name(), err)
		}
		out[e.Name()] = doc
	}
	if len(out) == 0 {
		return nil, errors.New("no *.v1.json schemas found in contracts/")
	}
	return out, nil
}

// ---------------------------------------------------------------- wire copies

func generateWireCopies(schemas map[string]map[string]any, wireDir string) error {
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
		stripped := stripWireSchema(doc, false)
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
		// Promote nested payload defs to top-level $defs so go-jsonschema generates a struct for each.
		if payloadDefs, ok := defs["payload"].(map[string]any); ok {
			for k, v := range payloadDefs {
				if m, ok := v.(map[string]any); ok {
					delete(m, "allOf")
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
		if _, hasType := v["type"]; !hasType {
			if isStringEnum(v) {
				v["type"] = "string"
			} else if c, hasConst := v["const"]; hasConst {
				switch c.(type) {
				case string:
					v["type"] = "string"
				case bool:
					v["type"] = "boolean"
				case float64:
					v["type"] = "integer"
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

func generateModels(schemas map[string]map[string]any) error {
	tmpDir, err := os.MkdirTemp("", "faro-contractgen-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	var schemaPaths []string
	var rootArgs []string
	for _, name := range slices.Sorted(maps.Keys(schemas)) {
		staged := stageSchema(name, schemas[name])
		data, err := json.MarshalIndent(staged, "", "  ")
		if err != nil {
			return fmt.Errorf("marshal staged %s: %w", name, err)
		}
		p := filepath.Join(tmpDir, name)
		if err := os.WriteFile(p, data, 0o600); err != nil {
			return err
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
		return fmt.Errorf("go-jsonschema failed: %w\n%s", err, outBuf.String())
	}
	if len(bytes.TrimSpace(outBuf.Bytes())) > 0 {
		return fmt.Errorf("go-jsonschema produced warnings:\n%s", outBuf.String())
	}

	if err := os.MkdirAll("contract", 0o755); err != nil {
		return err
	}
	return postProcessGeneratedFile(rawOut, filepath.Join("contract", "types_gen.go"))
}

// ---------------------------------------------------------------- AST post-processing

func postProcessGeneratedFile(srcPath, dstPath string) error {
	src, err := os.ReadFile(srcPath)
	if err != nil {
		return err
	}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, srcPath, src, parser.ParseComments)
	if err != nil {
		return fmt.Errorf("parse generated Go: %w", err)
	}
	if len(file.Imports) > 0 {
		return fmt.Errorf("go-jsonschema emitted %d unexpected imports (must stay zero-import before hostres leaf)", len(file.Imports))
	}

	// Build comment map before modifying AST nodes so comments stay attached to their declarations.
	cmap := ast.NewCommentMap(fset, file, file.Comments)

	// Rewrite placeholder types to hostres leaf types and strip ,omitzero on required-nullable fields.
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
			default:
				if st, ok := ts.Type.(*ast.StructType); ok {
					cleanStructFields(st, cmap)
				}
			}
		}
	}

	// Strip any leftover [faro:reqnull] markers copied onto type-level or free comments,
	// dropping any CommentGroup that becomes empty so CommentGroup.Pos() never panics.
	for node, groups := range cmap {
		var keptGroups []*ast.CommentGroup
		for _, cg := range groups {
			hasAndStripReqNullMarker(cg)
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

	// Replace generated header comment cleanly.
	var body bytes.Buffer
	if err := printer.Fprint(&body, fset, file); err != nil {
		return fmt.Errorf("print AST: %w", err)
	}
	// Strip go-jsonschema's top header line and replace with a clear header.
	text := body.String()
	if idx := strings.Index(text, "package contract"); idx >= 0 {
		text = "// Code generated by github.com/atombender/go-jsonschema and internal/contractgen; DO NOT EDIT.\n\n" +
			"// Package contract holds faro's validator-free generated data models and typed enums (ADR-0003, ADR-0005).\n" +
			text[idx:]
	}
	formatted, err := format.Source([]byte(text))
	if err != nil {
		return fmt.Errorf("format %s: %w", dstPath, err)
	}
	return os.WriteFile(dstPath, formatted, 0o644)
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
			stripOmitZeroTag(field)
			if len(field.Doc.List) == 0 {
				field.Doc = nil
				delete(cmap, field)
			}
		}
	}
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

func stripOmitZeroTag(field *ast.Field) {
	if field.Tag == nil {
		return
	}
	val := field.Tag.Value
	val = strings.ReplaceAll(val, ",omitzero", "")
	val = strings.ReplaceAll(val, ",omitempty", "")
	field.Tag.Value = val
}
