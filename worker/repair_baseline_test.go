package worker

import (
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// A repair resumes from the greater of the total its rejected turn reported and where that turn
// started (zero for a fresh session), so a lower report never becomes the baseline and the repair
// charges everything above the highest total known.
// INV-8
func TestARepairStartsFromTheHighestTotalKnown(t *testing.T) {
	text := func(d *contract.Decimal) string {
		if d == nil {
			return "null"
		}
		return string(*d)
	}
	decimal := func(s string) *contract.Decimal {
		if s == "null" {
			return nil
		}
		d := contract.Decimal(s)
		return &d
	}
	for _, row := range []struct {
		name              string
		mode              contract.AgentSpecSessionMode
		start, total, out string
	}{
		{"fresh session", contract.AgentSpecSessionModeNew, "null", "0.08004", "0.08004"},
		{"lower report", contract.AgentSpecSessionModeResume, "0.08", "0.05", "0.08"},
		{"higher report", contract.AgentSpecSessionModeResume, "0.08", "0.09", "0.09"},
		{"no report", contract.AgentSpecSessionModeResume, "0.08", "null", "0.08"},
		{"unknown start", contract.AgentSpecSessionModeResume, "null", "0.05", "0.05"},
	} {
		session := contract.AgentSpecSession{Mode: row.mode, PreviousTotalCostUSD: decimal(row.start)}
		if got := text(baselineAfter(session, decimal(row.total))); got != row.out {
			t.Errorf("%s: baseline %s, want %s", row.name, got, row.out)
		}
	}
}
