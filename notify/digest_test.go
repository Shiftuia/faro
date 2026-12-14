package notify

import "testing"

// Every closed task counts, the landed, cancelled and failed ones in their own
// segments and any other recorded outcome by its code, and a day that only
// cost less than a dollar is not a quiet one.
func TestRenderDigestCountsEveryEndAndRoundedSpend(t *testing.T) {
	got := RenderDigest(Digest{FellShort: map[string]int{}, Closed: map[string]int{"delivered": 1, "checked": 2}, CostUSD: "0", Spent: true})
	want := "faro за 24ч: влито 0 · отменено 0 · не дожало 0 · закрыто 3 (checked 2, delivered 1) · $0"
	if got != want {
		t.Errorf("digest = %q, want %q", got, want)
	}
	if got := RenderDigest(Digest{CostUSD: "0", Spent: true}); got == "faro: тихо" {
		t.Errorf("a positive sub-dollar spend rendered as quiet")
	}
	if got := RenderDigest(Digest{CostUSD: "0"}); got != "faro: тихо" {
		t.Errorf("an empty day = %q, want the quiet line", got)
	}
}
