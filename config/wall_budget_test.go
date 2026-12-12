package config

import (
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// exampleConfig is the shipped config example, which passes every semantic check.
func exampleConfig(t *testing.T) contract.Config {
	t.Helper()
	raw, err := os.ReadFile("../contracts/examples/config.example.json")
	if err != nil {
		t.Fatal(err)
	}
	var example struct{ Instance contract.Config }
	if err := json.Unmarshal(raw, &example); err != nil {
		t.Fatal(err)
	}
	if err := validateSemantics(example.Instance); err != nil {
		t.Fatalf("the example config fails the semantic checks: %v", err)
	}
	return example.Instance
}

// maxHoldS is the longest hold the broker takes (a week), written apart from MaxWallBudgetS: lowering the constant
// would refuse a budget an owner's config already holds, and the broker adapter's compile-time check only stops it
// being raised past the broker's own maximum.
const maxHoldS = 604800

// A tier wall budget is the longest hold a run asks its broker for, so each tier may reach 604800 seconds and no
// further; the refusal names the field and the over-limit tier, whatever the other tiers hold.
func TestWallBudgetAboveTheMaximumHoldIsRefused(t *testing.T) {
	if MaxWallBudgetS != maxHoldS {
		t.Fatalf("MaxWallBudgetS = %d, want %d", MaxWallBudgetS, maxHoldS)
	}
	cfg := exampleConfig(t)
	cfg.Limits.WallBudgetS = contract.ConfigLimitsWallBudgetS{S: maxHoldS, M: maxHoldS, L: maxHoldS}
	if err := validateSemantics(cfg); err != nil {
		t.Fatalf("every tier at the maximum is refused: %v", err)
	}
	for tier, set := range map[string]func(*contract.ConfigLimitsWallBudgetS, int){
		"S": func(b *contract.ConfigLimitsWallBudgetS, v int) { b.S = v },
		"M": func(b *contract.ConfigLimitsWallBudgetS, v int) { b.M = v },
		"L": func(b *contract.ConfigLimitsWallBudgetS, v int) { b.L = v },
	} {
		for _, over := range []int{maxHoldS + 1, 2 * maxHoldS, 1 << 31} {
			c := cfg
			set(&c.Limits.WallBudgetS, over)
			err := validateSemantics(c)
			if err == nil {
				t.Errorf("wall_budget_s.%s = %d is accepted beside the other tiers at the maximum", tier, over)
				continue
			}
			if want := "wall_budget_s." + tier + " = " + strconv.Itoa(over); !strings.Contains(err.Error(), want) {
				t.Errorf("refusal %q does not name %q", err, want)
			}
		}
	}
}
