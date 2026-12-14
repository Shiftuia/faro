package step12_test

import (
	"html"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/ui"
)

// Task 21389 (Nodes panel), AC-1: the screen reads GET /v1/nodes through the same in-process client as its other
// reads and shows, in its live region, one #nodes panel with a row per node: status (ok, or unhealthy and the reason),
// faro's used/total CPU tokens ("4/8") and memory ("8/18 GiB"), each running check linking to its task page by seq,
// the load average, memory available and disk free (whole GiB print no decimals) and last seen relative to the
// screen's clock ("5m ago"). With zero nodes there is no panel, though the read is still made. Row text is compared
// with whitespace removed, so "4 / 8" and "4/8" read alike; no class, tag or layout is pinned.

// nodesAnswer serves doc as the /v1/nodes read and passes every other read through to the fixture's handler.
func nodesAnswer(t *testing.T, f *fixture, now func() time.Time, doc contract.Nodes) http.Handler {
	raw := encoded(t, doc)
	return injected{next: f.reads(now), target: readOf("/v1/nodes", false),
		answer: func(w http.ResponseWriter, _ *http.Request, _ *httptest.ResponseRecorder) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(raw))
		}}
}

// nodeRow is the largest element of panel whose visible text names node and none of others: the node's row, whatever
// element the panel draws it with.
func nodeRow(t *testing.T, panel, node string, others ...string) string {
	t.Helper()
	all := tokens(panel)
	best := ""
	for _, k := range all {
		if k.closing {
			continue
		}
		el := outer(panel, all, k)
		text := visible(el)
		if !strings.Contains(text, node) || len(el) <= len(best) {
			continue
		}
		mixed := false
		for _, o := range others {
			mixed = mixed || strings.Contains(text, o)
		}
		if !mixed {
			best = el
		}
	}
	if best == "" {
		t.Fatalf("the nodes panel has no row for %q:\n%s", node, panel)
	}
	return best
}

// compact is markup's visible text with every whitespace character removed.
func compact(markup string) string {
	return strings.Join(strings.Fields(visible(markup)), "")
}

// hasID reports whether markup holds an element carrying id.
func hasID(markup, id string) bool {
	for _, k := range tokens(markup) {
		if !k.closing && k.attrs["id"] == id {
			return true
		}
	}
	return false
}

func intPtr(n int) *int { return &n }

func TestUINodesPanelShowsEachNodesStatusCapacityChecksAndProbeFacts(t *testing.T) {
	t.Run("an ok and an unhealthy node", func(t *testing.T) {
		f := setup(t)
		f.task(t, f.db, 30, "running", "execute", "p2", nil, f.decl.Ref)
		seq := strconv.FormatInt(scalar[int64](t, f.db, "SELECT seq FROM tasks WHERE id=?", id(30)), 10)
		n, _ := strconv.Atoi(seq)
		load := contract.Decimal("3.5")
		seen := contract.Timestamp(plus(5 * time.Minute))
		unreachable := contract.NodeUnhealthyReasonUnreachable
		doc := contract.Nodes{Schema: "faro.api.v1.nodes", ComputedAt: contract.Timestamp(plus(10 * time.Minute)),
			Nodes: []contract.NodeStatus{
				{ID: "mini", Status: contract.NodeStatusStatusOk, CPUTokens: 8, CPUTokensUsed: 4, MemMiB: 18432,
					MemMiBUsed: 8192, Checks: []contract.NodeCheck{{TaskSeq: contract.Seq(n), StageRunID: contract.UUID(id(300))}},
					Loadavg1M: &load, MemAvailableMiB: intPtr(9216), DiskFreeMiB: intPtr(122880), LastSeen: &seen},
				{ID: "spare", Status: contract.NodeStatusStatusUnhealthy, Reason: &unreachable, CPUTokens: 4, MemMiB: 8192,
					Checks: []contract.NodeCheck{}},
			}}
		h := ui.New(nodesAnswer(t, f, at(plus(10*time.Minute)), doc))
		body := page(t, h, "/ui/", http.StatusOK)
		live := byID(t, body, "live")
		panel := byID(t, live, "nodes")

		mini := nodeRow(t, panel, "mini", "spare")
		shows(t, visible(mini), "ok", "3.5", "5m ago")
		hides(t, visible(mini), "unhealthy")
		shows(t, compact(mini), "4/8", "8/18GiB", "9GiB", "120GiB")
		shows(t, mini, `href="tasks/`+seq+`"`)
		if !strings.Contains(strings.Join(anchorTexts(mini, `href="tasks/`+seq+`"`), " "), seq) {
			t.Errorf("the running check's link does not read its task seq %s:\n%s", seq, mini)
		}
		// The link is relative to /ui/ and lands on that task's own page.
		title := scalar[string](t, f.db, "SELECT title FROM tasks WHERE id=?", id(30))
		shows(t, visible(byID(t, page(t, h, "/ui/tasks/"+seq, http.StatusOK), "task")), html.UnescapeString(title))

		spare := nodeRow(t, panel, "spare", "mini")
		shows(t, visible(spare), "unhealthy", "unreachable")
		shows(t, compact(spare), "0/4", "0/8GiB")
		hides(t, visible(spare), "ago", "just now")
		if got := strings.Count(compact(spare), "GiB"); got != 1 {
			t.Errorf("the unprobed node shows %d GiB figures, want only its memory capacity:\n%s", got, spare)
		}
		hides(t, spare, `href="tasks/`)

		fragment := page(t, h, "/ui/live", http.StatusOK)
		if !hasID(fragment, "nodes") {
			t.Errorf("the live fragment has no nodes panel:\n%s", fragment)
		}
	})
	t.Run("zero nodes", func(t *testing.T) {
		f := setup(t)
		log := &readLog{next: f.reads(at(minute))}
		h := ui.New(log)
		for _, path := range []string{"/ui/", "/ui/live"} {
			if body := page(t, h, path, http.StatusOK); hasID(body, "nodes") {
				t.Errorf("GET %s shows a nodes panel with no node configured:\n%s", path, byID(t, body, "nodes"))
			}
		}
		read := false
		for _, r := range log.take() {
			read = read || r == "/v1/nodes"
		}
		if !read {
			t.Error("the screen never read /v1/nodes")
		}
	})
}
