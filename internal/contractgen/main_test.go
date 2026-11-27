package main

import (
	"encoding/json"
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
