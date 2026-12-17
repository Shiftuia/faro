package opencodecli

import (
	"math/big"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
)

var endedAt = time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)

func TestClassifyTypesLimitAndAuthAnswers(t *testing.T) {
	for _, tc := range []struct {
		message string
		class   contract.FailureClass
		status  int
		reset   string
	}{
		{"Free usage limit reached. Subscribe to OpenCode Go.", contract.FailureClassLimit, 429, ""},
		{"You've used today's free messages. They reset at 2026-12-18T00:00:00Z.", contract.FailureClassLimit, 429, "2026-12-18T00:00:00Z"},
		{"Free usage exceeded. Resets in 3h.", contract.FailureClassLimit, 429, "2026-12-17T13:00:00Z"},
		{"429 Too Many Requests", contract.FailureClassLimit, 429, ""},
		{"401 Unauthorized: invalid api key", contract.FailureClassAuth, 401, ""},
	} {
		got := classify(tc.message, endedAt)
		if got == nil || got.Class != tc.class || *got.HTTPStatus != tc.status {
			t.Fatalf("classify(%q) = %+v, want %s %d", tc.message, got, tc.class, tc.status)
		}
		switch {
		case tc.reset == "" && got.ResetsAt != nil:
			t.Errorf("classify(%q) reset %s, want none", tc.message, *got.ResetsAt)
		case tc.reset != "" && (got.ResetsAt == nil || string(*got.ResetsAt) != tc.reset):
			t.Errorf("classify(%q) reset %v, want %s", tc.message, got.ResetsAt, tc.reset)
		}
	}
}

func TestClassifyLeavesOtherAnswersAlone(t *testing.T) {
	for _, message := range []string{"", "Model not found: opencode/x", "request id 14290 failed", "They reset at tomorrow"} {
		if got := classify(message, endedAt); got != nil && got.ResetsAt != nil {
			t.Errorf("classify(%q) = %+v, want no class or no reset", message, got)
		}
	}
}

func TestCostSumsExactly(t *testing.T) {
	sum := new(big.Rat).Add(amount("0.00125"), amount("0.00375"))
	if got := decimal(sum); got == nil || *got != "0.005" {
		t.Errorf("decimal(0.00125 + 0.00375) = %v, want 0.005", got)
	}
	for _, bad := range []string{"", "-1", "1e99", "abc"} {
		if amount(bad) != nil {
			t.Errorf("amount(%q) accepted", bad)
		}
	}
}
