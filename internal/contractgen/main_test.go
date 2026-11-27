package main

import (
	"encoding/json"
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
	if _, err := collectGateKindSpecs(missing, nil); err == nil {
		t.Error("collectGateKindSpecs accepted missing gate kind")
	}

	// Unknown effect must fail.
	badEff := cloneSchemas()
	badEff["gate.v1.json"]["x-faro-gate-kinds"].(map[string]any)["failure"].(map[string]any)["options"].(map[string]any)["retry"].(map[string]any)["effect"] = "explode"
	if _, err := collectGateKindSpecs(badEff, nil); err == nil {
		t.Error("collectGateKindSpecs accepted unknown gate option effect")
	}

	// R4-1: unknown member must fail closed.
	badMember := cloneSchemas()
	badMember["gate.v1.json"]["x-faro-gate-kinds"].(map[string]any)["failure"].(map[string]any)["options"].(map[string]any)["retry"].(map[string]any)["needs"] = []any{"extend_budget_s"}
	if _, err := collectGateKindSpecs(badMember, nil); err == nil {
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
	if _, err := collectGateKindSpecs(fixedDecision("cancel", nil), nil); err != nil {
		t.Errorf("collectGateKindSpecs rejected safe fixed stopping default: %v", err)
	}
	if _, err := collectGateKindSpecs(fixedDecision("resume", nil), nil); err == nil {
		t.Error("collectGateKindSpecs accepted timed default with resume effect")
	}
	if _, err := collectGateKindSpecs(fixedDecision("cancel", []any{"extend_budget_s"}), nil); err == nil {
		t.Error("collectGateKindSpecs accepted timed default requiring extend_budget_s")
	}
	badFailDefault := cloneSchemas()
	badFailDefault["gate.v1.json"]["x-faro-gate-kinds"].(map[string]any)["failure"].(map[string]any)["default"] = "retry"
	if _, err := collectGateKindSpecs(badFailDefault, nil); err == nil {
		t.Error("collectGateKindSpecs accepted failure gate default outside auto_default_option")
	}

	// Step 3k (review 0013): generateWireCopies verifies agent-facing result.* question descriptions
	// against gate.v1 x-faro-gate-kinds.decision and rejects drift.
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
	qProps["default_option"].(map[string]any)["description"] = "One of options[].id (semantic rule)."
	if err := generateWireCopies(drifted, wireSpecs, autoOpts, t.TempDir()); err == nil {
		t.Error("generateWireCopies accepted stale default_option description that disagrees with gate.v1 decision policy")
	}
}
