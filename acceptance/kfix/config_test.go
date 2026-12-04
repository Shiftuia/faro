package kfix_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/config"
	"github.com/Shiftuia/faro/contract"
	wire "github.com/Shiftuia/hostres/contractv1"
)

const budgets = "wall_budget_s = {S = 3600, M = 7200, L = 14400}"

// maxHoldS is the max_hold_s maximum of the pinned hostres lease-request schema.
const maxHoldS = wire.MaxHoldSeconds

func loadBudgets(t *testing.T, s, m, l int) (contract.Config, error) {
	t.Helper()
	workTypes := shipped.PreviewWorkTypesDir(t)
	raw, err := os.ReadFile("../step5/testdata/config.toml")
	if err != nil {
		t.Fatal(err)
	}
	tokenFile := filepath.Join(t.TempDir(), "spare.token")
	if err := os.WriteFile(tokenFile, []byte("CLAUDE_CODE_OAUTH_TOKEN=kfix-fixture-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	src := strings.NewReplacer("WORK_TYPES_DIR", workTypes, "SKILLS_DIR", t.TempDir(), "TOKEN_FILE", tokenFile).Replace(string(raw))
	if strings.Count(src, budgets) != 1 {
		t.Fatalf("fixture needs exactly one %q", budgets)
	}
	src = strings.Replace(src, budgets, "wall_budget_s = {S = "+itoa(s)+", M = "+itoa(m)+", L = "+itoa(l)+"}", 1)
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	return config.Load(path)
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for ; n > 0; n /= 10 {
		b = append([]byte{byte('0' + n%10)}, b...)
	}
	return string(b)
}

// AC-1: the control case still loads, so every rejection below is caused by the budget alone.
func TestWallBudgetControlLoads(t *testing.T) {
	cfg, err := loadBudgets(t, 3600, 7200, 14400)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "S", cfg.Limits.WallBudgetS.S, 3600)
	equal(t, "M", cfg.Limits.WallBudgetS.M, 7200)
	equal(t, "L", cfg.Limits.WallBudgetS.L, 14400)
}

// AC-1: exactly 604800 loads for each tier (pins already-correct behaviour at HEAD).
func TestWallBudgetAtMaximumLoads(t *testing.T) {
	for _, tier := range []string{"S", "M", "L"} {
		t.Run(tier, func(t *testing.T) {
			v := [3]int{3600, 7200, 14400}
			v[strings.Index("SML", tier)] = maxHoldS
			cfg, err := loadBudgets(t, v[0], v[1], v[2])
			if err != nil {
				t.Fatalf("604800 must load: %v", err)
			}
			got := map[string]int{"S": cfg.Limits.WallBudgetS.S, "M": cfg.Limits.WallBudgetS.M, "L": cfg.Limits.WallBudgetS.L}
			equal(t, tier+" budget", got[tier], maxHoldS)
		})
	}
	t.Run("all tiers", func(t *testing.T) {
		if _, err := loadBudgets(t, maxHoldS, maxHoldS, maxHoldS); err != nil {
			t.Fatalf("604800 for every tier must load: %v", err)
		}
	})
}

// AC-1: one second above the maximum is rejected for each tier, and the error names the field.
func TestWallBudgetAboveMaximumRejected(t *testing.T) {
	for _, tier := range []string{"S", "M", "L"} {
		for _, over := range []int{maxHoldS + 1, 2 * maxHoldS, 1 << 31} {
			t.Run(tier+"/"+itoa(over), func(t *testing.T) {
				v := [3]int{3600, 7200, 14400}
				v[strings.Index("SML", tier)] = over
				_, err := loadBudgets(t, v[0], v[1], v[2])
				if err == nil {
					t.Fatalf("config accepted wall_budget_s.%s = %d above the hostres max_hold_s maximum", tier, over)
				}
				if !strings.Contains(err.Error(), "wall_budget_s") {
					t.Errorf("error does not name the field wall_budget_s: %v", err)
				}
			})
		}
	}
	t.Run("only the over-limit tier fails", func(t *testing.T) {
		if _, err := loadBudgets(t, maxHoldS, maxHoldS, maxHoldS+1); err == nil {
			t.Fatal("config accepted L = 604801 next to S and M at the maximum")
		}
	})
}
