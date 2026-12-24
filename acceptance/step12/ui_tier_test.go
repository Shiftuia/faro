package step12_test

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

// Task 69571: the owner sees each task's tier (S, M, L) on the screen's task rows and on the task page.

// setTier gives task n tier, both where the task lists read it and in its stored spec, where the task page's read
// carries it.
func setTier(t *testing.T, f *fixture, n int, tier string) {
	t.Helper()
	write(t, f.db, "UPDATE tasks SET tier=?, spec_json=json_set(spec_json, '$.tier', ?) WHERE id=?", tier, tier, id(n))
}

// tieredFixture is fitFixture with a tier per task, none of them the fixture's default S, so a row shows the tier
// its own task carries: queued 10 M, running 20 L, delivered 30 M, held 40 L, delivered 71 L.
func tieredFixture(t *testing.T) (*fixture, map[int]string) {
	t.Helper()
	f := fitFixture(t)
	tiers := map[int]string{10: "M", 20: "L", 30: "M", 40: "L", 71: "L"}
	for n, tier := range tiers {
		setTier(t, f, n, tier)
	}
	return f, tiers
}

// TestUIScreenTaskRowsShowTheirTier pins AC-2 on the screen: Now and Queue keep a tier column right after the task
// number, Backlog keeps its tier column after work type (task 83018), and each row's tier cell reads its task's tier
// and nothing else, labelled "tier" for the phone's stacked rows. Queue's and Backlog's class column then reads the
// class alone: the tier has one place on a row.
func TestUIScreenTaskRowsShowTheirTier(t *testing.T) {
	f, tiers := tieredFixture(t)
	body := page(t, f.screen(at(plus(time.Hour))), "/ui/", http.StatusOK)
	for _, c := range []struct {
		table        string
		afterSeqOnly bool
		tasks        []int
	}{
		{"now-table", true, []int{20}},
		{"queue-table", true, []int{10}},
		{"backlog-table", false, []int{40}},
	} {
		s := tableOf(t, body, c.table)
		col := s.column(t, "tier")
		if c.afterSeqOnly && col != s.column(t, "seq")+1 {
			t.Errorf("%s's tier column is at %d in %q, want right after the task number", c.table, col, s.keys)
		}
		for _, n := range c.tasks {
			cells := named(rowWith(t, byID(t, body, c.table), taskLink(n)), "td")
			if col >= len(cells) {
				t.Fatalf("task %d's %s row has %d cells, no tier column", n, c.table, len(cells))
			}
			want(t, visible(cells[col]), tiers[n])
			want(t, startOf(t, cells[col]).attrs["data-label"], "tier")
		}
	}
	for _, c := range []struct {
		table string
		n     int
	}{{"queue-table", 10}, {"backlog-table", 40}} {
		cells := named(rowWith(t, byID(t, body, c.table), taskLink(c.n)), "td")
		want(t, visible(cells[tableOf(t, body, c.table).column(t, "class")]), "p2")
	}
}

// TestUIScreenTierFollowsTheTask pins that the tier is the task's own, not a constant: the same row shows S, then M
// once the task's tier is M.
func TestUIScreenTierFollowsTheTask(t *testing.T) {
	f := pipelineFixture(t)
	f.seedTask(t, 10, "research", "queued")
	for _, tier := range []string{"S", "M"} {
		setTier(t, f, 10, tier)
		body := page(t, f.screen(at(plus(time.Hour))), "/ui/", http.StatusOK)
		s := tableOf(t, body, "queue-table")
		cells := named(rowWith(t, byID(t, body, "queue-table"), taskLink(10)), "td")
		want(t, visible(cells[s.column(t, "tier")]), tier)
	}
}

// TestUITaskPageHeaderShowsTheTier pins AC-2 on the task page: its header facts name the task's tier as "tier L",
// beside the work type, and no other tier.
func TestUITaskPageHeaderShowsTheTier(t *testing.T) {
	f, _ := tieredFixture(t)
	header := visible(byID(t, page(t, f.screen(at(plus(time.Hour))), "/ui/tasks/"+id(71), http.StatusOK), "task"))
	shows(t, header, "tier L", "dev.repo-lite")
	hides(t, header, "tier S", "tier M")
	if strings.Count(header, "tier ") != 1 {
		t.Errorf("the header names a tier %d times, want once: %q", strings.Count(header, "tier "), header)
	}
}
