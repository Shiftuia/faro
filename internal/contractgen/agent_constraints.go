package main

import (
	"bytes"
	"errors"
	"fmt"
	"go/format"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

type textControlPolicy int

const (
	textControlsSingleLine textControlPolicy = iota
	textControlsMultiline
)

type schemaBoundRef struct {
	SchemaFile string
	Path       []string
}

type agentFieldConstraint struct {
	Field           string
	ValidatorName   string
	WirePath        []string
	BaseDescription string
	Controls        textControlPolicy
	KeyRule         bool
	MinRunes        int
	MaxRunes        int
	BoundRef        *schemaBoundRef
	ForbidReserved  bool
	DecisionDefault bool
}

// researchAgentFieldConstraints is the single source of truth for every value constraint
// core/task enforces on agent-supplied string fields of faro/result.research.v1 (step 3l, Rule 1').
// From this table contractgen generates both:
//   - core/task/research_constraints_gen.go (the core validators); and
//   - the field descriptions in contracts/wire/result.research.v1.json.
var researchAgentFieldConstraints = []agentFieldConstraint{
	{
		Field:         "title",
		ValidatorName: "validResearchTitle",
		WirePath:      []string{"properties", "title"},
		Controls:      textControlsSingleLine,
	},
	{
		Field:           "summary",
		ValidatorName:   "validResearchSummary",
		WirePath:        []string{"properties", "summary"},
		BaseDescription: "Two to five sentences; used in notifications.",
		Controls:        textControlsMultiline,
	},
	{
		Field:           "document_md",
		ValidatorName:   "validResearchDocumentMD",
		WirePath:        []string{"properties", "document_md"},
		BaseDescription: "The full document body in markdown, without front-matter.",
		Controls:        textControlsMultiline,
	},
	{
		Field:         "sources[].ref",
		ValidatorName: "validResearchSourceRef",
		WirePath:      []string{"properties", "sources", "items", "properties", "ref"},
		Controls:      textControlsMultiline,
	},
	{
		Field:         "sources[].note",
		ValidatorName: "validResearchSourceNote",
		WirePath:      []string{"properties", "sources", "items", "properties", "note"},
		Controls:      textControlsMultiline,
	},
	{
		Field:         "findings[].finding",
		ValidatorName: "validResearchFinding",
		WirePath:      []string{"properties", "findings", "items", "properties", "finding"},
		Controls:      textControlsMultiline,
	},
	{
		Field:         "findings[].evidence",
		ValidatorName: "validResearchFindingEvidence",
		WirePath:      []string{"properties", "findings", "items", "properties", "evidence"},
		Controls:      textControlsMultiline,
	},
	{
		Field:         "open_questions[]",
		ValidatorName: "validResearchOpenQuestion",
		WirePath:      []string{"properties", "open_questions", "items"},
		Controls:      textControlsMultiline,
	},
	{
		Field:         "question.text",
		ValidatorName: "validResearchQuestionText",
		WirePath:      []string{"$defs", "question", "properties", "text"},
		Controls:      textControlsMultiline,
		MinRunes:      1,
		MaxRunes:      4000,
		BoundRef:      &schemaBoundRef{SchemaFile: "gate.v1.json", Path: []string{"properties", "question"}},
	},
	{
		Field:           "question.options[].id",
		ValidatorName:   "validResearchQuestionOptionID",
		WirePath:        []string{"$defs", "question", "properties", "options", "items", "properties", "id"},
		BaseDescription: "Opaque option id.",
		Controls:        textControlsSingleLine,
		KeyRule:         true,
		MinRunes:        1,
		MaxRunes:        64,
		BoundRef:        &schemaBoundRef{SchemaFile: "common.v1.json", Path: []string{"$defs", "key"}},
		ForbidReserved:  true,
	},
	{
		Field:         "question.options[].label",
		ValidatorName: "validResearchQuestionOptionLabel",
		WirePath:      []string{"$defs", "question", "properties", "options", "items", "properties", "label"},
		Controls:      textControlsSingleLine,
		MinRunes:      1,
		MaxRunes:      200,
		BoundRef:      &schemaBoundRef{SchemaFile: "common.v1.json", Path: []string{"$defs", "label"}},
	},
	{
		Field:           "question.default_option",
		ValidatorName:   "validResearchQuestionDefaultOption",
		WirePath:        []string{"$defs", "question", "properties", "default_option"},
		Controls:        textControlsSingleLine,
		DecisionDefault: true,
	},
}

func findDecisionGateSpec(gateSpecs []gateKindSpec) (gateKindSpec, error) {
	for _, sp := range gateSpecs {
		if sp.Kind == "decision" {
			return sp, nil
		}
	}
	return gateKindSpec{}, errors.New("missing decision gate spec in gate.v1.json")
}

func decisionReservedIDs(decisionSpec gateKindSpec) []string {
	ids := make([]string, 0, len(decisionSpec.FixedOptions))
	for _, fo := range decisionSpec.FixedOptions {
		ids = append(ids, fo.ID)
	}
	return ids
}

func decisionAutoDefaultIDs(decisionSpec gateKindSpec, autoDefaultOptions map[string]bool) []string {
	ids := make([]string, 0, len(decisionSpec.FixedOptions))
	for _, fo := range decisionSpec.FixedOptions {
		if autoDefaultOptions[fo.ID] && fo.Effect == "cancel" && len(fo.Requires) == 0 {
			ids = append(ids, fo.ID)
		}
	}
	return ids
}

func renderAgentFieldDescription(c agentFieldConstraint, decisionSpec gateKindSpec, autoDefaultOptions map[string]bool) string {
	var parts []string
	if c.BaseDescription != "" {
		parts = append(parts, c.BaseDescription)
	}
	if c.DecisionDefault {
		autoIDs := decisionAutoDefaultIDs(decisionSpec, autoDefaultOptions)
		if decisionSpec.AgentDefault && len(autoIDs) > 0 {
			joined := strings.Join(autoIDs, ", ")
			parts = append(parts, "Must be one of options[].id, or "+joined+" (without listing "+joined+" in options) when decision_auto_default is enabled.")
		} else {
			parts = append(parts, "Must be one of options[].id.")
		}
	}
	if c.MinRunes > 0 || c.MaxRunes > 0 {
		parts = append(parts, fmt.Sprintf("Length %d..%d Unicode characters.", c.MinRunes, c.MaxRunes))
	}
	switch {
	case c.KeyRule:
		parts = append(parts, "Valid UTF-8 with no control characters (NUL, C0, DEL, C1) or ASCII whitespace.")
	case c.Controls == textControlsMultiline:
		parts = append(parts, `Valid UTF-8 with no control characters (NUL, C0, DEL, C1) except tab (\t), newline (\n), and carriage return (\r).`)
	default:
		parts = append(parts, "Valid UTF-8 with no control characters (NUL, C0, DEL, C1; no tab, newline, or carriage return).")
	}
	if c.ForbidReserved {
		fixedIDs := decisionReservedIDs(decisionSpec)
		if len(fixedIDs) > 0 {
			parts = append(parts, "Must be unique and must not use reserved fixed gate option ids ("+strings.Join(fixedIDs, ", ")+").")
		} else {
			parts = append(parts, "Must be unique.")
		}
	}
	return strings.Join(parts, " ")
}

func validateResearchConstraintTable(schemas map[string]map[string]any) error {
	const researchFile = "result.research.v1.json"
	researchDoc, ok := schemas[researchFile]
	if !ok {
		return errors.New("missing schema result.research.v1.json")
	}

	// Keep the full research schema and backing contract definitions in sync with the table.
	for _, c := range researchAgentFieldConstraints {
		if c.BoundRef == nil {
			continue
		}
		for _, ref := range []schemaBoundRef{*c.BoundRef, {SchemaFile: researchFile, Path: c.WirePath}} {
			refDoc, ok := schemas[ref.SchemaFile]
			if !ok {
				return fmt.Errorf("agent constraint %s: missing schema %s", c.Field, ref.SchemaFile)
			}
			node, err := navigateSchemaPath(refDoc, ref.Path)
			if err != nil {
				return fmt.Errorf("agent constraint %s: schema %s: %w", c.Field, ref.SchemaFile, err)
			}
			gotMin, okMin := schemaIntField(node, "minLength")
			gotMax, okMax := schemaIntField(node, "maxLength")
			if !okMin || !okMax || gotMin != c.MinRunes || gotMax != c.MaxRunes {
				return fmt.Errorf("agent constraint %s: table bounds %d..%d disagree with %s/%s (%d..%d)",
					c.Field, c.MinRunes, c.MaxRunes, ref.SchemaFile, strings.Join(ref.Path, "/"), gotMin, gotMax)
			}
		}
	}

	// Verify every non-enum string leaf in result.research.v1.json is covered by the table.
	leafPaths := collectFreeStringPaths(researchDoc)
	tablePaths := make(map[string]bool, len(researchAgentFieldConstraints))
	for _, c := range researchAgentFieldConstraints {
		key := strings.Join(c.WirePath, "/")
		if tablePaths[key] {
			return fmt.Errorf("duplicate agent constraint path %s", key)
		}
		tablePaths[key] = true
		if !leafPaths[key] {
			return fmt.Errorf("agent constraint %s: path %s is not a non-enum string field in result.research.v1.json", c.Field, key)
		}
	}
	for _, path := range slices.Sorted(maps.Keys(leafPaths)) {
		if !tablePaths[path] {
			return fmt.Errorf("result.research.v1.json string field %s has no entry in researchAgentFieldConstraints", path)
		}
	}
	return nil
}

func collectFreeStringPaths(doc map[string]any) map[string]bool {
	out := make(map[string]bool)
	var visit func(node any, path []string, mapLevel bool)
	visit = func(node any, path []string, mapLevel bool) {
		m, ok := node.(map[string]any)
		if !ok {
			return
		}
		if mapLevel {
			for _, k := range slices.Sorted(maps.Keys(m)) {
				visit(m[k], append(slices.Clone(path), k), false)
			}
			return
		}
		if m["type"] == "string" {
			if _, hasEnum := m["enum"]; !hasEnum {
				out[strings.Join(path, "/")] = true
			}
		}
		for _, k := range []string{"properties", "$defs"} {
			if child, ok := m[k]; ok {
				visit(child, append(slices.Clone(path), k), true)
			}
		}
		if items, ok := m["items"]; ok {
			visit(items, append(slices.Clone(path), "items"), false)
		}
	}
	visit(doc, nil, false)
	return out
}

func navigateSchemaPath(root map[string]any, path []string) (map[string]any, error) {
	cur := root
	for i, seg := range path {
		next, ok := cur[seg].(map[string]any)
		if !ok {
			return nil, fmt.Errorf("missing object at %s", strings.Join(path[:i+1], "/"))
		}
		cur = next
	}
	return cur, nil
}

func schemaIntField(node map[string]any, key string) (int, bool) {
	raw, ok := node[key]
	if !ok {
		return 0, false
	}
	switch v := raw.(type) {
	case interface{ Int64() (int64, error) }:
		n, err := v.Int64()
		if err != nil {
			return 0, false
		}
		return int(n), true
	case int:
		return v, true
	case float64:
		return int(v), true
	default:
		return 0, false
	}
}

func applyResearchConstraintsToWireSchema(
	stripped map[string]any,
	gateSpecs []gateKindSpec,
	autoDefaultOptions map[string]bool,
) error {
	decisionSpec, err := findDecisionGateSpec(gateSpecs)
	if err != nil {
		return err
	}
	for _, c := range researchAgentFieldConstraints {
		node, err := navigateSchemaPath(stripped, c.WirePath)
		if err != nil {
			return fmt.Errorf("result.research.v1.json wire constraint %s: %w", c.Field, err)
		}
		node["description"] = renderAgentFieldDescription(c, decisionSpec, autoDefaultOptions)
	}
	return nil
}

func writeResearchConstraintsCore(gateSpecs []gateKindSpec, autoDefaultOptions map[string]bool, dstPath string) error {
	decisionSpec, err := findDecisionGateSpec(gateSpecs)
	if err != nil {
		return err
	}
	reservedIDs := decisionReservedIDs(decisionSpec)
	autoDefaultIDs := decisionAutoDefaultIDs(decisionSpec, autoDefaultOptions)

	var buf bytes.Buffer
	buf.WriteString("// Code generated by internal/contractgen from researchAgentFieldConstraints and contracts/gate.v1.json; DO NOT EDIT.\n\n")
	buf.WriteString("package task\n\n")
	buf.WriteString("import \"unicode/utf8\"\n\n")

	if len(reservedIDs) > 0 {
		buf.WriteString("var researchReservedDecisionOptionIDs = []string{")
		for i, id := range reservedIDs {
			if i > 0 {
				buf.WriteString(", ")
			}
			fmt.Fprintf(&buf, "%q", id)
		}
		buf.WriteString("}\n\n")
	} else {
		buf.WriteString("var researchReservedDecisionOptionIDs []string\n\n")
	}

	if len(autoDefaultIDs) > 0 {
		buf.WriteString("var researchDecisionAutoDefaultIDs = []string{")
		for i, id := range autoDefaultIDs {
			if i > 0 {
				buf.WriteString(", ")
			}
			fmt.Fprintf(&buf, "%q", id)
		}
		buf.WriteString("}\n\n")
	} else {
		buf.WriteString("var researchDecisionAutoDefaultIDs []string\n\n")
	}

	buf.WriteString(`// validKey enforces common.v1 $defs/key: 1..64 valid UTF-8 runes with no ASCII whitespace
// or control bytes (0x00..0x20, 0x7F), generated from the shared key rule (review 0009 N4).
func validKey(s string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	n := utf8.RuneCountInString(s)
	if n < 1 || n > 64 {
		return false
	}
	for i := range len(s) {
		b := s[i]
		if b <= 0x20 || b == 0x7f {
			return false
		}
	}
	return true
}

func checkResearchAgentFieldConstraint(s string, allowLineBreaks, forbidASCIISpace bool, minRunes, maxRunes int, reserved []string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	runes := 0
	for _, r := range s {
		runes++
		if r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			return false
		}
		if forbidASCIISpace && r == ' ' {
			return false
		}
		if r < 0x20 {
			if allowLineBreaks && (r == '\t' || r == '\n' || r == '\r') {
				continue
			}
			return false
		}
	}
	if minRunes > 0 && runes < minRunes {
		return false
	}
	if maxRunes > 0 && runes > maxRunes {
		return false
	}
	for _, id := range reserved {
		if s == id {
			return false
		}
	}
	return true
}

// validResearchQuestionOptions validates option-id uniqueness and default_option membership
// (including the conditional fixed stopping auto-default from gate.v1 and common.v1)
// from the generated agent constraint table.
func validResearchQuestionOptions(optionIDs []string, defaultOption string, allowFixedAutoDefault bool) bool {
	if len(optionIDs) == 0 || !validResearchQuestionDefaultOption(defaultOption) {
		return false
	}
	seen := make(map[string]bool, len(optionIDs))
	for _, id := range optionIDs {
		if seen[id] || !validResearchQuestionOptionID(id) {
			return false
		}
		seen[id] = true
	}
	if seen[defaultOption] {
		return true
	}
	if allowFixedAutoDefault {
		for _, id := range researchDecisionAutoDefaultIDs {
			if defaultOption == id {
				return true
			}
		}
	}
	return false
}
`)

	for _, c := range researchAgentFieldConstraints {
		allowLineBreaks := c.Controls == textControlsMultiline
		reservedArg := "nil"
		if c.ForbidReserved {
			reservedArg = "researchReservedDecisionOptionIDs"
		}
		fmt.Fprintf(&buf, "\n// %s validates result.research.v1 field %q from the generated constraint table.\n", c.ValidatorName, c.Field)
		fmt.Fprintf(&buf, "func %s(s string) bool {\n", c.ValidatorName)
		fmt.Fprintf(&buf, "\treturn checkResearchAgentFieldConstraint(s, %t, %t, %d, %d, %s)\n",
			allowLineBreaks, c.KeyRule, c.MinRunes, c.MaxRunes, reservedArg)
		buf.WriteString("}\n")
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
