package main

import (
	"bytes"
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
	// Rename the key inside the decision row only: the failure row keeps its own cancel.
	start, end := bytes.Index(raw, []byte(`"decision": {`)), bytes.Index(raw, []byte(`"failure": {`))
	if start < 0 || end < start || bytes.Count(raw[start:end], []byte(`"cancel": {`)) != 1 {
		t.Fatal("gate.v1.json no longer holds one fixed decision option before the failure row; adapt the fixture")
	}
	row := bytes.Replace(raw[start:end], []byte(`"cancel": {`), []byte(`"stop-research": {`), 1)
	renamed := slices.Concat(raw[:start], row, raw[end:])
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
	if got := decisionReservedIDs(decision); !slices.Equal(got, []string{"stop-research"}) {
		t.Errorf("reserved decision ids = %v, want [stop-research]", got)
	}
	if len(decision.FixedOptions) != 1 || decision.FixedOptions[0].ID != "stop-research" || decision.FixedOptions[0].Effect != "cancel" {
		t.Errorf("decision fixed options = %+v, want the one renamed stopping option", decision.FixedOptions)
	}
	if got := decisionAutoDefaultIDs(decision, auto); len(got) != 0 {
		t.Errorf("auto-default ids = %v: only an id in common.v1 auto_default_option may apply by itself", got)
	}
}
