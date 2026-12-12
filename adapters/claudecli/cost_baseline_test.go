package claudecli

import (
	"testing"

	"github.com/Shiftuia/faro/contract"
)

func costBaselineText(d *contract.Decimal) string {
	if d == nil {
		return "null"
	}
	return string(*d)
}

// A turn charges what its session's reported total adds to where the job says it started: a fresh
// session from zero, a resume from the job's baseline, whatever earlier turn was discarded. An
// unknown start, or a total below it, charges nothing while the total itself is still reported.
// INV-8
func TestATurnChargesOnlyWhatItAddsToTheKnownTotal(t *testing.T) {
	resume := func(baseline string) contract.AgentSpecSession {
		s := contract.AgentSpecSession{Mode: contract.AgentSpecSessionModeResume, SessionID: strictStreamSession}
		if baseline != "" {
			d := contract.Decimal(baseline)
			s.PreviousTotalCostUSD = &d
		}
		return s
	}
	for _, row := range []struct {
		name     string
		session  contract.AgentSpecSession
		fresh    bool
		reported string
		change   string
	}{
		{"fresh session", contract.AgentSpecSession{Mode: contract.AgentSpecSessionModeNew}, true, "0.08004", "0.08004"},
		{"known baseline", resume("0.08004"), false, "0.0831904", "0.0031504"},
		{"unknown baseline", resume(""), false, "0.0831904", "null"},
		{"after a discarded turn", resume("0.08004"), false, "0.09", "0.00996"},
		{"lower total", resume("0.08"), false, "0.05", "null"},
		{"repair after a lower total", resume("0.08"), false, "0.09", "0.01"},
	} {
		total, change := Charge(StartingCost(row.session, row.fresh), row.reported)
		if costBaselineText(total) != row.reported || costBaselineText(change) != row.change {
			t.Errorf("%s: total %s, change %s; want %s and %s",
				row.name, costBaselineText(total), costBaselineText(change), row.reported, row.change)
		}
	}
}
