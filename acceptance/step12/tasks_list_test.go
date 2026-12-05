package step12_test

import (
	"net/http"
	"strconv"
	"strings"
	"testing"
)

func summaries(t *testing.T, page object) []object {
	t.Helper()
	var out []object
	for _, it := range list(t, page["items"]) {
		out = append(out, it.(object))
	}
	return out
}

func seqs(t *testing.T, page object) []int {
	t.Helper()
	var out []int
	for _, s := range summaries(t, page) {
		out = append(out, integer(t, s["seq"]))
	}
	return out
}

// listFixture holds five tasks inserted in the order 10, 11, 12, 13, 14:
// three queued, one running and one blocked behind an open failure gate.
func listFixture(t *testing.T) *fixture {
	f := setup(t)
	f.task(t, f.db, 10, "queued", "", "p2", nil, f.decl.Ref)
	f.task(t, f.db, 11, "running", "execute", "p1", nil, f.decl.Ref)
	f.failureGate(t, 12)
	f.task(t, f.db, 13, "queued", "", "p3", nil, f.decl.Ref)
	f.task(t, f.db, 14, "queued", "", "p1", nil, f.decl.Ref)
	return f
}

// TestTaskListKeyset pins AC-2: newest first by the writer's seq, with
// `limit` and `before_seq` paging and `next_before_seq` set only while
// more rows remain, and a cursor that new tasks never shift.
func TestTaskListKeyset(t *testing.T) {
	f := listFixture(t)
	h := f.reads(at(minute))

	all := read(t, h, "/v1/tasks", schemaTaskList)
	want(t, all["schema"], any("faro.api.v1.task_list"))
	order := seqs(t, all)
	want(t, len(order), 5)
	for i := 1; i < len(order); i++ {
		if order[i] >= order[i-1] {
			t.Fatalf("seqs %v are not strictly descending", order)
		}
	}
	want(t, all["next_before_seq"], nil)
	for i, n := range []int{14, 13, 12, 11, 10} {
		want(t, summaries(t, all)[i]["id"], any(id(n)))
	}
	if first := summaries(t, all)[0]; first["work_type"] != any("research") || first["title"] == "" {
		t.Fatalf("summary %v lacks its work type or title", first)
	}

	// A page that ends exactly at the last row has no cursor; one row short has.
	want(t, read(t, h, "/v1/tasks?limit=5", schemaTaskList)["next_before_seq"], nil)
	want(t, integer(t, read(t, h, "/v1/tasks?limit=4", schemaTaskList)["next_before_seq"]), order[3])

	var paged []int
	cursor := ""
	for pages := 0; ; pages++ {
		if pages > 5 {
			t.Fatal("paging does not end")
		}
		path := "/v1/tasks?limit=2" + cursor
		page := read(t, h, path, schemaTaskList)
		got := seqs(t, page)
		paged = append(paged, got...)
		if page["next_before_seq"] == nil {
			want(t, len(got) > 0, true)
			break
		}
		want(t, len(got), 2)
		want(t, integer(t, page["next_before_seq"]), got[1])
		cursor = "&before_seq=" + strconv.Itoa(got[1])
		if pages == 0 {
			// A task submitted between two pages does not move the next page.
			f.task(t, f.db, 15, "queued", "", "p2", nil, f.decl.Ref)
		}
	}
	want(t, len(paged), 5)
	for i := range paged {
		want(t, paged[i], order[i])
	}
	empty := read(t, h, "/v1/tasks?before_seq="+strconv.Itoa(order[len(order)-1]), schemaTaskList)
	want(t, len(summaries(t, empty)), 0)
	want(t, empty["next_before_seq"], nil)
}

// TestTaskListPageLimits pins AC-2 over more rows than fit on either page.
func TestTaskListPageLimits(t *testing.T) {
	f := setup(t)
	tx, err := f.db.BeginTx(t.Context(), nil)
	must(t, err)
	defer func() { _ = tx.Rollback() }()
	for n := 1; n <= 501; n++ {
		f.task(t, tx, n+10, "queued", "", "p2", nil, f.decl.Ref)
	}
	must(t, tx.Commit())
	h := f.reads(at(minute))
	for _, c := range []struct {
		name, query string
		limit       int
	}{
		{"default", "", 100},
		{"maximum", "&limit=500", 500},
	} {
		t.Run(c.name, func(t *testing.T) {
			first := read(t, h, "/v1/tasks"+questionMark(strings.TrimPrefix(c.query, "&")), schemaTaskList)
			items := summaries(t, first)
			want(t, len(items), c.limit)
			for i, row := range items {
				want(t, row["id"], any(id(511-i)))
			}
			cursor := integer(t, first["next_before_seq"])
			want(t, cursor, integer(t, items[c.limit-1]["seq"]))
			next := read(t, h, "/v1/tasks?before_seq="+strconv.Itoa(cursor)+c.query, schemaTaskList)
			items = summaries(t, next)
			want(t, len(items), min(c.limit, 501-c.limit))
			for i, row := range items {
				want(t, row["id"], any(id(511-c.limit-i)))
			}
			if c.limit == 500 {
				want(t, next["next_before_seq"], nil)
			} else {
				want(t, next["next_before_seq"], items[len(items)-1]["seq"])
			}
		})
	}
}

// TestTaskListFilterAndGate pins AC-2: `state` filters, and a task behind an
// open gate carries that gate's id and kind.
func TestTaskListFilterAndGate(t *testing.T) {
	f := listFixture(t)
	h := f.reads(at(minute))
	for state, n := range map[string]int{"queued": 3, "running": 1, "blocked": 1, "done": 0, "cancelled": 0} {
		page := read(t, h, "/v1/tasks?state="+state, schemaTaskList)
		want(t, len(summaries(t, page)), n)
		for _, s := range summaries(t, page) {
			want(t, s["state"], any(state))
		}
	}
	blocked := summaries(t, read(t, h, "/v1/tasks?state=blocked", schemaTaskList))[0]
	want(t, blocked["id"], any(id(12)))
	gate := blocked["open_gate"].(object)
	want(t, gate["id"], any(id(312)))
	want(t, gate["kind"], any("failure"))
	for _, s := range summaries(t, read(t, h, "/v1/tasks?state=queued", schemaTaskList)) {
		want(t, s["open_gate"], nil)
	}
	// The summary and the task detail describe one task.
	detail := read(t, h, "/v1/tasks/"+id(12), schemaTask)["task"].(object)
	want(t, detail["state"], blocked["state"])
	want(t, detail["id"], blocked["id"])
}

// TestTaskListRejectsBadQueries pins AC-2: an unknown state, a bad bound, a
// repeated or unknown parameter fails closed with schema_invalid.
// INV-3
func TestTaskListRejectsBadQueries(t *testing.T) {
	f := listFixture(t)
	h := f.reads(at(minute))
	for _, q := range []string{
		"state=bogus", "state=", "limit=0", "limit=501", "limit=-1", "limit=abc", "limit=", "limit=1.5",
		"before_seq=0", "before_seq=-3", "before_seq=abc", "before_seq=9223372036854775808",
		"limit=%ZZ", "limit=1&st%ZZate=queued", "offset=1", "limit=2&limit=3", "state=queued&state=done", "page=2",
	} {
		t.Run(q, func(t *testing.T) {
			refuse(t, h, "/v1/tasks?"+q, "Bearer "+token, http.StatusUnprocessableEntity, "schema_invalid")
		})
	}
	// The bounds themselves are fine.
	read(t, h, "/v1/tasks?limit=1", schemaTaskList)
	read(t, h, "/v1/tasks?limit=500&before_seq=9223372036854775807", schemaTaskList)
}
