package step9_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
)

// TestClaudeTurnsThroughTheWriter runs Claude turns through the worker and the real writer: the
// confirmed session a retry resumes, cost evidence recovered after a writer crash, and the
// declaration's decision policy. Each needs the writer's own commit to be observed.
func TestClaudeTurnsThroughTheWriter(t *testing.T) {
	requireLinuxRunner(t)
	withProductionRunner(t, func(t *testing.T) {
		t.Run("confirmed-session", testConfirmedSession)
		t.Run("cost-writer-recovery", testCostWriterRecovery)
		t.Run("stage-validation-policy", testStageValidationPolicy)
	})
}

func decimalPointer(value string) *contract.Decimal {
	out := contract.Decimal(value)
	return &out
}

func reportCost(t *testing.T, raw []byte, total string) []byte {
	t.Helper()
	return changeResult(t, raw, func(event map[string]json.RawMessage) {
		event["total_cost_usd"] = json.RawMessage(total)
	})
}

func checkReportedTotal(t *testing.T, inv contract.Invocation, want string) {
	t.Helper()
	if inv.ReportedTotalCostUSD == nil {
		t.Errorf("terminal total absent from invocation %d", inv.N)
		return
	}
	eq(t, "terminal cumulative total", string(*inv.ReportedTotalCostUSD), want)
}

func checkNoAccountWrites(t *testing.T, f fakeCLI) {
	t.Helper()
	entries, err := os.ReadDir(f.home)
	must(t, err)
	for _, entry := range entries {
		if entry.Name() != "projects" {
			t.Errorf("runner wrote %s in the account home", entry.Name())
		}
	}
	projects, err := os.ReadDir(filepath.Join(f.home, "projects"))
	must(t, err)
	eq(t, "account project entries without a native transcript", len(projects), 0)
}

func blockedResult(t *testing.T, raw []byte) []byte {
	t.Helper()
	return changeResult(t, raw, func(event map[string]json.RawMessage) {
		event["structured_output"] = encode(t, blockedBody(t))
	})
}

func blockedBody(t *testing.T) map[string]any {
	t.Helper()
	body := parseObject(t, shipped.ResearchDone[json.RawMessage](t))
	body["status"] = "blocked"
	body["question"] = map[string]any{
		"text": "Which direction should the research take?", "default_option": "cancel",
		"options": []map[string]string{{"id": "continue", "label": "Continue"}},
	}
	return body
}
