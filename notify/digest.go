package notify

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/Shiftuia/faro/contract"
)

// stuckSeqsShown is how many task numbers a stuck group names.
const stuckSeqsShown = 3

// AccountUsage is one account's line of the digest: its quota as Faro last
// observed it.
type AccountUsage struct {
	ID string
	// State is "ok", "limit" (a rejected window not yet reset) or "signed_out"; Pct and Window name the
	// most used window of an "ok" account, Pct -1 when none reported a usage.
	State  string
	Pct    int
	Window string
}

// Digest is what RenderDigest needs: Faro's own counts for the 24 hours before
// the slot and the tasks stuck at it, computed by the writer, so the same
// state renders the same text.
type Digest struct {
	Landed, Cancelled int
	// FellShort counts the failed and exhausted ends by the stage they ended at.
	FellShort map[string]int
	// Closed counts every other end by its outcome code (delivered, checked, succeeded, declined, ...): a
	// task that ended well but not by landing is still a task that ended.
	Closed map[string]int
	// CostUSD is the 24 hours' cost in whole dollars, rounded for display; Spent is whether the exact sum
	// is above zero, so a day that cost less than a dollar is still not quiet.
	CostUSD     string
	Spent       bool
	StuckAfterH int
	// Stuck lists the task numbers of each stuck group (a stage, "gate" or "queued"), ascending.
	Stuck    map[string][]contract.Seq
	Accounts []AccountUsage
}

// RenderDigest renders the daily digest: the 24 hours' counts and cost, the
// stuck tasks by stage when there are any, the accounts when any has quota
// data, or the one line "faro: тихо" when nothing ended, cost or is stuck.
func RenderDigest(d Digest) string {
	fellShort, closed := sum(d.FellShort), sum(d.Closed)
	if d.Landed+d.Cancelled+fellShort+closed == 0 && !d.Spent && len(d.Stuck) == 0 {
		return "faro: тихо"
	}
	head := fmt.Sprintf("faro за 24ч: влито %d · отменено %d · не дожало %d%s",
		d.Landed, d.Cancelled, fellShort, countsByName(d.FellShort))
	if closed > 0 {
		head += fmt.Sprintf(" · закрыто %d%s", closed, countsByName(d.Closed))
	}
	lines := []string{head + " · $" + d.CostUSD}
	if len(d.Stuck) > 0 {
		groups := make([]string, 0, len(d.Stuck))
		for _, name := range sortedByCount(d.Stuck, func(s []contract.Seq) int { return len(s) }) {
			seqs := d.Stuck[name]
			shown := make([]string, 0, stuckSeqsShown)
			for _, seq := range seqs[:min(len(seqs), stuckSeqsShown)] {
				shown = append(shown, fmt.Sprintf("#%d", seq))
			}
			groups = append(groups, fmt.Sprintf("%s — %d (%s)", name, len(seqs), strings.Join(shown, ", ")))
		}
		lines = append(lines, fmt.Sprintf("Застряли (>%dч): %s", d.StuckAfterH, strings.Join(groups, " · ")))
	}
	if len(d.Accounts) > 0 {
		parts := make([]string, len(d.Accounts))
		for i, a := range d.Accounts {
			parts[i] = accountText(a)
		}
		lines = append(lines, "Аккаунты: "+strings.Join(parts, ", "))
	}
	return strings.Join(lines, "\n")
}

func sum(counts map[string]int) int {
	total := 0
	for _, n := range counts {
		total += n
	}
	return total
}

// countsByName is " (review 2, check 1)", the groups by count descending then
// name, or nothing for no group.
func countsByName(counts map[string]int) string {
	if len(counts) == 0 {
		return ""
	}
	parts := make([]string, 0, len(counts))
	for _, name := range sortedByCount(counts, func(n int) int { return n }) {
		parts = append(parts, fmt.Sprintf("%s %d", name, counts[name]))
	}
	return " (" + strings.Join(parts, ", ") + ")"
}

// sortedByCount orders the keys of m by size descending, then by name.
func sortedByCount[V any](m map[string]V, size func(V) int) []string {
	names := slices.Collect(maps.Keys(m))
	slices.SortFunc(names, func(a, b string) int {
		return cmp.Or(cmp.Compare(size(m[b]), size(m[a])), cmp.Compare(a, b))
	})
	return names
}

// windowLabels are the quota windows the digest names in words; any other
// window shows its own name.
var windowLabels = map[string]string{"seven_day": "недели", "five_hour": "5ч"}

func accountText(a AccountUsage) string {
	switch {
	case a.State == "signed_out":
		return a.ID + " нужен вход"
	case a.State == "limit":
		return a.ID + " лимит"
	case a.Pct >= 0:
		label := a.Window
		if word, ok := windowLabels[a.Window]; ok {
			label = word
		}
		return fmt.Sprintf("%s %d%% %s", a.ID, a.Pct, label)
	default:
		return a.ID + " ок"
	}
}
