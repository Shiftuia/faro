package backlog_test

import (
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
)

// tokenBudgetBytes is the kill metric's ~1,000 tokens as printed bytes, at
// four bytes a token.
const tokenBudgetBytes = 4000

var (
	subjects = []string{"lease reclaim", "run dir retention", "gate answers", "model ladder", "vault notes", "cgroup slots",
		"broker cursor", "check container", "module cache", "task-end notice"}
	verbs = []string{"Investigate", "Design", "Fix", "Document", "Measure"}
)

// population is 200 tasks as a working faro holds them, created over 20
// days: 100 ended (20 of them archived, 3 failed within the last day), 40
// in backlog (15 for hostres), 30 queued, 20 running and 10 behind a gate.
// Titles run 40 to 70 bytes; one brief alone holds the word "zephyrine".
func population(t *testing.T) *fixture {
	t.Helper()
	f := setupWith(t, shipped.AllWorkTypes(t))
	tx, err := f.db.BeginTx(t.Context(), nil)
	must(t, err)
	defer func() { _ = tx.Rollback() }()
	for i := range 200 {
		n := 1000 + i
		r := row{
			n:       n,
			kind:    []string{"research", "dev.repo-lite", "dev.repo"}[i%3],
			repo:    []string{"hostres", "second-brain"}[i%2],
			labels:  [][]string{{"project:faro"}, {"project:hostres", "later"}, nil, {"area:ui"}}[i%4],
			title:   fmt.Sprintf("%s %s for the %s path, step %d", verbs[i%5], subjects[i%10], subjects[(i+3)%10], i),
			brief:   "Read the notes on " + subjects[i%10] + " and report what changes.",
			created: plus(time.Duration(i) * 2 * time.Hour),
		}
		switch {
		case i < 60:
			r.state, r.closed = "done", plus(time.Duration(i)*2*time.Hour+time.Hour)
		case i < 100:
			r.state, r.closed = "cancelled", plus(time.Duration(i)*2*time.Hour+time.Hour)
		case i < 140:
			r.state, r.priority = "backlog", "p"+strconv.Itoa(1+i%3)
			r.repo = "second-brain"
			if i < 115 {
				r.repo = "hostres"
			}
		case i < 170:
			r.state = "queued"
		case i < 190:
			r.state = "running"
		default:
			r.state, r.gate = "blocked", []string{"failure", "decision"}[i%2]
		}
		if i < 20 {
			r.archived = plus(time.Duration(i)*2*time.Hour + 2*time.Hour)
		}
		if i >= 97 && i < 100 {
			r.closed = plus(19*day + 20*time.Hour)
		}
		if i == 150 {
			r.brief = "Check whether zephyrine leases survive a restart."
		}
		f.seed(t, tx, r)
	}
	must(t, tx.Commit())
	return f
}

// TestCommonQuestionsFitTheTokenBudget pins AC-2's kill metric: over 200
// tasks, "what needs me" (`faro attention`), "what is in the backlog for
// repo X" (`faro ready --repo hostres`) and "find the task about Y" (`faro
// task list --text zephyrine`) each print at most ~1,000 tokens in their
// default one-line output, and answer the question.
func TestCommonQuestionsFitTheTokenBudget(t *testing.T) {
	f := population(t)
	l := &loopback{h: f.reads(at(plus(20 * day)))}
	for _, c := range []struct {
		question string
		args     []string
		lines    int
	}{
		{"what needs me", []string{"attention"}, 13},
		{"what is in the backlog for hostres", []string{"ready", "--repo", "hostres"}, 15},
		{"find the task about zephyrine", []string{"task", "list", "--text", "zephyrine"}, 1},
	} {
		t.Run(c.question, func(t *testing.T) {
			out := ok(t, l, c.args...)
			if len(out) > tokenBudgetBytes {
				t.Errorf("faro %s printed %d bytes, over the %d-byte budget", strings.Join(c.args, " "), len(out), tokenBudgetBytes)
			}
			want(t, strings.Count(out, "\n"), c.lines)
		})
	}
	found := ok(t, l, "task", "list", "--text", "zephyrine")
	want(t, strings.HasPrefix(found, strconv.Itoa(f.seq(t, 1150))+"\t"), true)
}
