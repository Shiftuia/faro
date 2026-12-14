package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// validKey is the one key rule the generator emits into core/task byte for byte, and validContractKey is that rule
// plus a ban on '<' and '>' (the <none> sentinel), nothing else.
func TestContractKeyIsSharedRulePlusAngleBan(t *testing.T) {
	long := strings.Repeat("a", 64)
	runes := strings.Repeat("é", 64)
	for _, tc := range []struct {
		name, in string
		base     bool // validKey
		contract bool // validContractKey
	}{
		{"empty", "", false, false},
		{"one", "a", true, true},
		{"64 bytes", long, true, true},
		{"65 bytes", long + "a", false, false},
		{"64 runes", runes, true, true},
		{"65 runes", runes + "é", false, false},
		{"space", "a b", false, false},
		{"leading space", " a", false, false},
		{"nul", "a\x00", false, false},
		{"tab", "a\tb", false, false},
		{"newline", "a\nb", false, false},
		{"0x20 only", " ", false, false},
		{"0x21", "!", true, true},
		{"del", "a\x7f", false, false},
		{"0x7e", "~", true, true},
		{"invalid utf8", "a\xff", false, false},
		{"lt", "a<b", true, false},
		{"gt", "a>b", true, false},
		{"sentinel", "<none>", true, false},
		{"lone lt", "<", true, false},
		{"unicode", "кл-ю_1.2", true, true},
		{"nbsp is not ASCII space", "a b", true, true},
	} {
		if got := validKey(tc.in); got != tc.base {
			t.Errorf("validKey(%s) = %v, want %v", tc.name, got, tc.base)
		}
		if got := validContractKey(tc.in); got != tc.contract {
			t.Errorf("validContractKey(%s) = %v, want %v", tc.name, got, tc.contract)
		}
	}
}

// Editing the decision row of gate.v1 x-faro-gate-kinds once moves every value derived from it: renaming its fixed
// option moves the gate kinds table's fixed option and core/task's reserved ids, and the old id is reserved no more.
func TestReservedIDsFollowTheDecisionPolicy(t *testing.T) {
	contractsDir := filepath.Join("..", "..", "contracts")
	schemas, err := loadFaroSchemas(contractsDir)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(contractsDir, "gate.v1.json"))
	if err != nil {
		t.Fatal(err)
	}
	// Rename the one option key of the decision row's options object, found by decoding rather than by formatting,
	// so the failure row keeps its own cancel and every option table keeps its source order.
	var doc struct {
		Kinds map[string]struct {
			Options json.RawMessage `json:"options"`
		} `json:"x-faro-gate-kinds"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	options := doc.Kinds["decision"].Options
	if len(options) == 0 || bytes.Count(raw, options) != 1 || !bytes.Contains(options, []byte(`"cancel"`)) {
		t.Fatal("gate.v1.json no longer holds one decision options object with a cancel key; adapt the fixture")
	}
	renamed := bytes.Replace(raw, options, bytes.Replace(options, []byte(`"cancel"`), []byte(`"stop-research"`), 1), 1)
	if schemas["gate.v1.json"], err = parseStrictJSONObject(renamed); err != nil {
		t.Fatal(err)
	}

	specs, auto, err := collectGateKindSpecsWithAutoDefaults(schemas, renamed)
	if err != nil {
		t.Fatalf("a renamed fixed decision option must still generate: %v", err)
	}
	decision, err := findDecisionGateSpec(specs)
	if err != nil {
		t.Fatal(err)
	}
	// The decision row's other fixed option, the owner's resume on a protected handoff's gate, stays as it is.
	if got := decisionReservedIDs(decision); !slices.Equal(got, []string{"stop-research", "owner_resolved"}) {
		t.Errorf("reserved decision ids = %v, want [stop-research owner_resolved]", got)
	}
	if len(decision.FixedOptions) != 2 || decision.FixedOptions[0].ID != "stop-research" || decision.FixedOptions[0].Effect != "cancel" ||
		decision.FixedOptions[1].ID != "owner_resolved" || decision.FixedOptions[1].Effect != "resume" {
		t.Errorf("decision fixed options = %+v, want the renamed stopping option, then the owner's resume", decision.FixedOptions)
	}
	if got := decisionAutoDefaultIDs(decision, auto); len(got) != 0 {
		t.Errorf("auto-default ids = %v: only an id in common.v1 auto_default_option may apply by itself", got)
	}
}
