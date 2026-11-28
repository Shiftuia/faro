package main

import (
	"bytes"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadAndStagePreservesExactInt64Bounds(t *testing.T) {
	schemas, err := loadFaroSchemas(filepath.Join("..", "..", "contracts"))
	if err != nil {
		t.Fatalf("loadFaroSchemas: %v", err)
	}
	staged := stageSchema("common.v1.json", schemas["common.v1.json"])
	raw, err := json.MarshalIndent(staged, "", "  ")
	if err != nil {
		t.Fatalf("marshal staged common.v1.json: %v", err)
	}
	text := string(raw)
	if !strings.Contains(text, "9223372036854775807") {
		t.Error("staged common.v1.json lost exact maximum 9223372036854775807 (UseNumber regression)")
	}
	if !strings.Contains(text, "-9223372036854775808") {
		t.Error("staged common.v1.json lost exact minimum -9223372036854775808 (UseNumber regression)")
	}
	if strings.Contains(text, "9223372036854776000") || strings.Contains(text, "9.223372036854776e+18") {
		t.Error("staged common.v1.json rounded int64 bound through float64")
	}

	// Verify numeric const handling with json.Number.
	cfgStaged := stageSchema("config.v1.json", schemas["config.v1.json"])
	props := cfgStaged["properties"].(map[string]any)
	cv := props["config_version"].(map[string]any)
	if cv["type"] != "integer" {
		t.Errorf("config_version const type = %v, want integer", cv["type"])
	}
}

func TestCollectPayloadSpecsAndMismatchFailure(t *testing.T) {
	schemas, err := loadFaroSchemas(filepath.Join("..", "..", "contracts"))
	if err != nil {
		t.Fatalf("loadFaroSchemas: %v", err)
	}
	specs, err := collectPayloadSpecs(schemas)
	if err != nil {
		t.Fatalf("collectPayloadSpecs: %v", err)
	}
	if len(specs) != 23 {
		t.Fatalf("got %d payload specs, want 23 (19 event + 4 command)", len(specs))
	}

	// Missing payload def for a kind must fail.
	missingDef := map[string]map[string]any{
		"command.v1.json": cloneJSON(schemas["command.v1.json"]).(map[string]any),
		"event.v1.json":   cloneJSON(schemas["event.v1.json"]).(map[string]any),
	}
	delete(missingDef["event.v1.json"]["$defs"].(map[string]any)["payload"].(map[string]any), "stage_run_ended")
	if _, err := collectPayloadSpecs(missingDef); err == nil {
		t.Error("collectPayloadSpecs accepted event kind without matching $defs/payload entry")
	}

	// Extra payload def without a matching kind must fail.
	extraDef := map[string]map[string]any{
		"command.v1.json": cloneJSON(schemas["command.v1.json"]).(map[string]any),
		"event.v1.json":   cloneJSON(schemas["event.v1.json"]).(map[string]any),
	}
	extraDef["command.v1.json"]["$defs"].(map[string]any)["payload"].(map[string]any)["ghost_cmd"] = map[string]any{"type": "object"}
	if _, err := collectPayloadSpecs(extraDef); err == nil {
		t.Error("collectPayloadSpecs accepted $defs/payload entry without matching kind")
	}

	// Missing generated Go type in generatePayloadRegistry must fail.
	dst := filepath.Join(t.TempDir(), "registry_gen.go")
	if err := generatePayloadRegistry(specs, map[string]string{}, dst); err == nil {
		t.Error("generatePayloadRegistry accepted missing generated Go types")
	}
}

func TestNumberSchemaFieldsMapToDecimalWithoutNameMatching(t *testing.T) {
	// R2-4: synthetic schema with arbitrary field/def names carrying "type": "number" in
	// required, optional, ["number", "null"], anyOf, array, map, and $defs positions.
	synthetic := map[string]map[string]any{
		"synthetic.v1.json": {
			"$schema": "https://json-schema.org/draft/2020-12/schema",
			"$id":     "faro/synthetic.v1",
			"type":    "object",
			"required": []any{
				"rate",
				"nullable_fee",
				"anyof_tax",
				"weights",
				"scores",
				"ratio",
			},
			"properties": map[string]any{
				"rate":     map[string]any{"type": "number"},
				"discount": map[string]any{"type": "number"},
				"nullable_fee": map[string]any{
					"type": []any{"number", "null"},
				},
				"anyof_tax": map[string]any{
					"anyOf": []any{
						map[string]any{"type": "number"},
						map[string]any{"type": "null"},
					},
				},
				"weights": map[string]any{
					"type":  "array",
					"items": map[string]any{"type": "number"},
				},
				"scores": map[string]any{
					"type":                 "object",
					"additionalProperties": map[string]any{"type": "number"},
				},
				"ratio": map[string]any{"$ref": "#/$defs/unit_ratio"},
			},
			"$defs": map[string]any{
				"unit_ratio": map[string]any{"type": "number"},
			},
		},
	}

	dst := filepath.Join(t.TempDir(), "types_gen.go")
	if _, err := generateModelsTo(synthetic, dst); err != nil {
		t.Fatalf("generateModelsTo synthetic: %v", err)
	}
	raw, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("read generated synthetic types: %v", err)
	}
	text := string(raw)
	if strings.Contains(text, "float64") {
		t.Errorf("generated synthetic models still contain float64:\n%s", text)
	}
	for _, want := range []string{
		"Rate Decimal",
		"Discount *Decimal",
		"AnyofTax *Decimal",
		"Weights []Decimal",
		"Scores map[string]Decimal",
		"type UnitRatio = Decimal",
		"= *Decimal",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("generated synthetic models missing %q:\n%s", want, text)
		}
	}
}

func TestCollectAndGenerateGateKindsTable(t *testing.T) {
	contractsDir := filepath.Join("..", "..", "contracts")
	schemas, err := loadFaroSchemas(contractsDir)
	if err != nil {
		t.Fatalf("loadFaroSchemas: %v", err)
	}
	gateRaw, err := os.ReadFile(filepath.Join(contractsDir, "gate.v1.json"))
	if err != nil {
		t.Fatalf("read gate.v1.json: %v", err)
	}
	specs, err := collectGateKindSpecs(schemas, gateRaw)
	if err != nil {
		t.Fatalf("collectGateKindSpecs: %v", err)
	}
	if len(specs) != 2 {
		t.Fatalf("got %d gate kind specs, want 2 (decision, failure)", len(specs))
	}
	// R4-6: failure options follow contract order (cancel, retry, extend_budget).
	var failIDs []string
	for _, sp := range specs {
		if sp.Kind == "failure" {
			for _, fo := range sp.FixedOptions {
				failIDs = append(failIDs, fo.ID)
			}
		}
	}
	if strings.Join(failIDs, ",") != "cancel,retry,extend_budget" {
		t.Fatalf("failure fixed options order = %v, want [cancel retry extend_budget]", failIDs)
	}

	dst := filepath.Join(t.TempDir(), "gate_kinds_gen.go")
	if err := generateGateKindsTable(schemas, gateRaw, dst); err != nil {
		t.Fatalf("generateGateKindsTable: %v", err)
	}
	raw, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("read generated gate kinds: %v", err)
	}
	text := string(raw)
	for _, want := range []string{
		"// Code generated",
		"x-faro-gate-kinds",
		"func GateKindTable",
		"NeedsExtendBudgetS: true",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("generated gate_kinds_gen.go missing %q:\n%s", want, text)
		}
	}

	cloneSchemas := func() map[string]map[string]any {
		return map[string]map[string]any{
			"common.v1.json": cloneJSON(schemas["common.v1.json"]).(map[string]any),
			"gate.v1.json":   cloneJSON(schemas["gate.v1.json"]).(map[string]any),
			"event.v1.json":  cloneJSON(schemas["event.v1.json"]).(map[string]any),
		}
	}

	// Missing gate kind entry must fail.
	missing := cloneSchemas()
	delete(missing["gate.v1.json"]["x-faro-gate-kinds"].(map[string]any), "decision")
	if _, err := collectGateKindSpecs(missing, gateRaw); err == nil {
		t.Error("collectGateKindSpecs accepted missing gate kind")
	}

	// Unknown effect must fail.
	badEff := cloneSchemas()
	badEff["gate.v1.json"]["x-faro-gate-kinds"].(map[string]any)["failure"].(map[string]any)["options"].(map[string]any)["retry"].(map[string]any)["effect"] = "explode"
	if _, err := collectGateKindSpecs(badEff, gateRaw); err == nil {
		t.Error("collectGateKindSpecs accepted unknown gate option effect")
	}

	// R4-1: unknown member must fail closed.
	badMember := cloneSchemas()
	badMember["gate.v1.json"]["x-faro-gate-kinds"].(map[string]any)["failure"].(map[string]any)["options"].(map[string]any)["retry"].(map[string]any)["needs"] = []any{"extend_budget_s"}
	if _, err := collectGateKindSpecs(badMember, gateRaw); err == nil {
		t.Error("collectGateKindSpecs accepted unknown option member")
	}

	// R5-13: duplicate JSON members must fail during schema ingestion.
	for name, raw := range map[string]string{
		"duplicate option member": `{"effect": 17, "effect": "resume", "label": "Retry"}`,
		"escaped duplicate key":   `{"\u0024id": "faro/gate.v1", "$id": "faro/gate.v1"}`,
	} {
		if _, err := parseStrictJSONObject([]byte(raw)); err == nil {
			t.Errorf("%s: parseStrictJSONObject accepted duplicate JSON member", name)
		}
	}

	// Step 3j (review 0012): timed auto-defaults must stop (effect "cancel") and require no human answer values.
	fixedDecision := func(effect string, requires []any) map[string]map[string]any {
		sc := cloneSchemas()
		dec := sc["gate.v1.json"]["x-faro-gate-kinds"].(map[string]any)["decision"].(map[string]any)
		dec["agent_default"] = false
		dec["default"] = "cancel"
		delete(dec, "agent_options")
		cancelOpt := dec["options"].(map[string]any)["cancel"].(map[string]any)
		cancelOpt["effect"] = effect
		if requires != nil {
			cancelOpt["requires"] = requires
		}
		return sc
	}
	// These mutations preserve the option keys and their source document order.
	if _, err := collectGateKindSpecs(fixedDecision("cancel", nil), gateRaw); err != nil {
		t.Errorf("collectGateKindSpecs rejected safe fixed stopping default: %v", err)
	}
	if _, err := collectGateKindSpecs(fixedDecision("resume", nil), gateRaw); err == nil {
		t.Error("collectGateKindSpecs accepted timed default with resume effect")
	}
	if _, err := collectGateKindSpecs(fixedDecision("cancel", []any{"extend_budget_s"}), gateRaw); err == nil {
		t.Error("collectGateKindSpecs accepted timed default requiring extend_budget_s")
	}
	badFailDefault := cloneSchemas()
	badFailDefault["gate.v1.json"]["x-faro-gate-kinds"].(map[string]any)["failure"].(map[string]any)["default"] = "retry"
	if _, err := collectGateKindSpecs(badFailDefault, gateRaw); err == nil {
		t.Error("collectGateKindSpecs accepted failure gate default outside auto_default_option")
	}

	// Step 3l (Rule 1'): generateWireCopies synthesizes the wire descriptions directly from
	// researchAgentFieldConstraints + gate.v1 decision policy, even if the input schema copy had stale prose.
	wireSpecs, autoOpts, err := collectGateKindSpecsWithAutoDefaults(schemas, gateRaw)
	if err != nil {
		t.Fatalf("collectGateKindSpecsWithAutoDefaults: %v", err)
	}
	wireDir := t.TempDir()
	if err := generateWireCopies(schemas, wireSpecs, autoOpts, wireDir); err != nil {
		t.Fatalf("generateWireCopies failed on shipped contracts: %v", err)
	}
	drifted := map[string]map[string]any{
		"result.research.v1.json": cloneJSON(schemas["result.research.v1.json"]).(map[string]any),
	}
	qProps := drifted["result.research.v1.json"]["$defs"].(map[string]any)["question"].(map[string]any)["properties"].(map[string]any)
	qProps["default_option"].(map[string]any)["description"] = "stale"
	driftedWireDir := t.TempDir()
	if err := generateWireCopies(drifted, wireSpecs, autoOpts, driftedWireDir); err != nil {
		t.Fatalf("generateWireCopies on drifted input: %v", err)
	}
	wireA, err := os.ReadFile(filepath.Join(wireDir, "result.research.v1.json"))
	if err != nil {
		t.Fatal(err)
	}
	wireB, err := os.ReadFile(filepath.Join(driftedWireDir, "result.research.v1.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(wireA, wireB) {
		t.Error("generateWireCopies did not overwrite stale field descriptions from researchAgentFieldConstraints")
	}
}

func TestResearchAgentConstraintTableParity(t *testing.T) {
	contractsDir := filepath.Join("..", "..", "contracts")
	schemas, err := loadFaroSchemas(contractsDir)
	if err != nil {
		t.Fatalf("loadFaroSchemas: %v", err)
	}
	gateRaw, err := os.ReadFile(filepath.Join(contractsDir, "gate.v1.json"))
	if err != nil {
		t.Fatalf("read gate.v1.json: %v", err)
	}
	if err := validateResearchConstraintTable(schemas); err != nil {
		t.Fatalf("validateResearchConstraintTable failed on shipped contracts: %v", err)
	}

	// Negative 1: adding a new non-enum string field to result.research.v1.json without a table entry must fail.
	extraField := map[string]map[string]any{
		"common.v1.json":          cloneJSON(schemas["common.v1.json"]).(map[string]any),
		"gate.v1.json":            cloneJSON(schemas["gate.v1.json"]).(map[string]any),
		"result.research.v1.json": cloneJSON(schemas["result.research.v1.json"]).(map[string]any),
	}
	extraField["result.research.v1.json"]["properties"].(map[string]any)["subtitle"] = map[string]any{"type": "string"}
	if err := validateResearchConstraintTable(extraField); err == nil {
		t.Error("validateResearchConstraintTable accepted an undocumented string field in result.research.v1.json")
	}

	// Negative 2: drifting a backing length bound in common.v1.json must fail.
	driftedBound := map[string]map[string]any{
		"common.v1.json":          cloneJSON(schemas["common.v1.json"]).(map[string]any),
		"gate.v1.json":            cloneJSON(schemas["gate.v1.json"]).(map[string]any),
		"result.research.v1.json": cloneJSON(schemas["result.research.v1.json"]).(map[string]any),
	}
	driftedBound["common.v1.json"]["$defs"].(map[string]any)["key"].(map[string]any)["maxLength"] = json.Number("32")
	if err := validateResearchConstraintTable(driftedBound); err == nil {
		t.Error("validateResearchConstraintTable accepted a table bound disagreeing with common.v1.json#/$defs/key")
	}
	questionText := driftedBound["result.research.v1.json"]["$defs"].(map[string]any)["question"].(map[string]any)["properties"].(map[string]any)["text"].(map[string]any)
	driftedBound["common.v1.json"] = schemas["common.v1.json"]
	questionText["maxLength"] = json.Number("4001")
	if err := validateResearchConstraintTable(driftedBound); err == nil {
		t.Error("validateResearchConstraintTable accepted a table bound disagreeing with result.research.v1.json question text")
	}

	gateSpecs, autoOpts, err := collectGateKindSpecsWithAutoDefaults(schemas, gateRaw)
	if err != nil {
		t.Fatalf("collectGateKindSpecsWithAutoDefaults: %v", err)
	}
	decisionSpec, err := findDecisionGateSpec(gateSpecs)
	if err != nil {
		t.Fatalf("findDecisionGateSpec: %v", err)
	}

	// (a) Every table entry appears in the generated wire description and matches result.research.v1.json.
	wireDir := t.TempDir()
	if err := generateWireCopies(schemas, gateSpecs, autoOpts, wireDir); err != nil {
		t.Fatalf("generateWireCopies: %v", err)
	}
	wireRaw, err := os.ReadFile(filepath.Join(wireDir, "result.research.v1.json"))
	if err != nil {
		t.Fatalf("read generated wire schema: %v", err)
	}
	wireDoc, err := parseStrictJSONObject(wireRaw)
	if err != nil {
		t.Fatalf("parse generated wire schema: %v", err)
	}
	for _, c := range researchAgentFieldConstraints {
		wantDesc := renderAgentFieldDescription(c, decisionSpec, autoOpts)
		wireNode, err := navigateSchemaPath(wireDoc, c.WirePath)
		if err != nil {
			t.Fatalf("wire node for %s: %v", c.Field, err)
		}
		if got, _ := wireNode["description"].(string); got != wantDesc {
			t.Errorf("wire description for %s = %q, want %q", c.Field, got, wantDesc)
		}
		srcNode, err := navigateSchemaPath(schemas["result.research.v1.json"], c.WirePath)
		if err != nil {
			t.Fatalf("source node for %s: %v", c.Field, err)
		}
		if got, _ := srcNode["description"].(string); got != wantDesc {
			t.Errorf("source result.research.v1.json description for %s = %q, want %q", c.Field, got, wantDesc)
		}
	}

	// (b) Generated core validator file matches committed core/task/research_constraints_gen.go and declares every validator.
	genPath := filepath.Join(t.TempDir(), "research_constraints_gen.go")
	if err := writeResearchConstraintsCore(gateSpecs, autoOpts, genPath); err != nil {
		t.Fatalf("writeResearchConstraintsCore: %v", err)
	}
	genRaw, err := os.ReadFile(genPath)
	if err != nil {
		t.Fatalf("read generated validators: %v", err)
	}
	committedPath := filepath.Join("..", "..", "core", "task", "research_constraints_gen.go")
	committedRaw, err := os.ReadFile(committedPath)
	if err != nil {
		t.Fatalf("read committed %s: %v", committedPath, err)
	}
	if !bytes.Equal(genRaw, committedRaw) {
		t.Errorf("committed core/task/research_constraints_gen.go is out of date with contractgen")
	}
	for _, c := range researchAgentFieldConstraints {
		if !strings.Contains(string(genRaw), "func "+c.ValidatorName+"(s string) bool") {
			t.Errorf("generated core validators missing %s for field %s", c.ValidatorName, c.Field)
		}
	}

	// (c) Core result and decision paths call every generated table validator and contain no hand-written value checks.
	fset := token.NewFileSet()
	called := make(map[string]bool)
	for _, rel := range []string{"validate.go", "ended.go"} {
		p := filepath.Join("..", "..", "core", "task", rel)
		f, err := parser.ParseFile(fset, p, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", p, err)
		}
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || (fn.Name.Name != "validateResearchResultBody" && fn.Name.Name != "parseDecisionQuestion") {
				continue
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				switch expr := n.(type) {
				case *ast.CallExpr:
					if id, ok := expr.Fun.(*ast.Ident); ok {
						called[id.Name] = true
						switch id.Name {
						case "validAgentText", "validKey", "runeLenInRange":
							t.Errorf("%s: %s calls hand-written %s outside researchAgentFieldConstraints",
								fset.Position(id.Pos()), fn.Name.Name, id.Name)
						}
					}
				case *ast.IfStmt:
					ast.Inspect(expr.Cond, func(cond ast.Node) bool {
						if idx, ok := cond.(*ast.IndexExpr); ok {
							if id, ok := idx.X.(*ast.Ident); ok && id.Name == "fixedIDs" {
								t.Errorf("%s: %s checks fixedIDs outside researchAgentFieldConstraints",
									fset.Position(id.Pos()), fn.Name.Name)
							}
						}
						return true
					})
				}
				return true
			})
		}
	}
	for _, c := range researchAgentFieldConstraints {
		if !called[c.ValidatorName] {
			t.Errorf("core/task never calls generated validator %s for table field %s", c.ValidatorName, c.Field)
		}
	}

	// (d) Editing gate.v1 decision fixed options updates BOTH wire description and generated core validators together.
	altSchemas := map[string]map[string]any{
		"common.v1.json":          cloneJSON(schemas["common.v1.json"]).(map[string]any),
		"event.v1.json":           cloneJSON(schemas["event.v1.json"]).(map[string]any),
		"result.research.v1.json": cloneJSON(schemas["result.research.v1.json"]).(map[string]any),
	}
	altGateRaw := bytes.Replace(gateRaw, []byte(`"cancel": {`), []byte(`"stop-research": {`), 1)
	altSchemas["gate.v1.json"], err = parseStrictJSONObject(altGateRaw)
	if err != nil {
		t.Fatal(err)
	}
	altSpecs, altAuto, err := collectGateKindSpecsWithAutoDefaults(altSchemas, altGateRaw)
	if err != nil {
		t.Fatalf("collectGateKindSpecsWithAutoDefaults alt: %v", err)
	}
	altWireDir := t.TempDir()
	if err := generateWireCopies(altSchemas, altSpecs, altAuto, altWireDir); err != nil {
		t.Fatalf("generateWireCopies alt: %v", err)
	}
	altWireRaw, err := os.ReadFile(filepath.Join(altWireDir, "result.research.v1.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(altWireRaw), "reserved fixed gate option ids (stop-research)") {
		t.Errorf("regenerated wire description did not reflect stop-research:\n%s", altWireRaw)
	}
	altCorePath := filepath.Join(t.TempDir(), "research_constraints_gen.go")
	if err := writeResearchConstraintsCore(altSpecs, altAuto, altCorePath); err != nil {
		t.Fatalf("writeResearchConstraintsCore alt: %v", err)
	}
	altCoreRaw, err := os.ReadFile(altCorePath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(altCoreRaw), `researchReservedDecisionOptionIDs = []string{"stop-research"}`) {
		t.Errorf("regenerated core validators did not reflect stop-research:\n%s", altCoreRaw)
	}
}
