package backlog_test

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
)

// filterRows are ten tasks over two work types, two repos and no repo, with
// labels, words in titles and briefs, priorities, ages, and one archived task.
func filterRows() []row {
	return []row{
		{n: 10, state: "backlog", labels: []string{"project:faro"}, title: "Lease reclaim after restart", brief: "Explain the reclaim path.",
			priority: "p1"},
		{n: 11, state: "backlog", repo: "second-brain", labels: []string{"project:faro", "later"}, title: "Weekly digest",
			brief: "Summarise the lease notes for the vault.", priority: "p3", created: plus(3 * day)},
		{n: 12, state: "queued", repo: "second-brain", title: "Vault index", brief: "Rebuild the index; RECLAIM nothing.",
			created: plus(3*day + 5*time.Hour - 30*time.Second)},
		{n: 13, state: "running", kind: "dev.repo-lite", labels: []string{"project:hostres"}, title: "Fix GC sweep",
			brief: "The sweep leaks reclaimable dirs.", created: plus(2 * day)},
		{n: 14, state: "blocked", kind: "dev.repo-lite", labels: []string{"project:faro"}, title: "Gate buttons in UI"},
		{n: 15, state: "done", repo: "-", title: "Self-host ntfy?", brief: "Compare ntfy.sh with a secret topic."},
		{n: 16, state: "cancelled", labels: []string{"project:faro"}, title: "Old lease idea", brief: "Superseded.",
			archived: plus(time.Hour)},
		{n: 17, state: "backlog", kind: "dev.repo-lite", repo: "second-brain", title: "Model ladder", brief: "Try a cheaper model first.",
			created: plus(3*day + 5*time.Hour - 7*time.Minute - 30*time.Second)},
		{n: 18, state: "queued", title: "Typed question\tgate", brief: "Questions carry options; lease-free."},
		{n: 19, state: "done", labels: []string{"later"}, title: "Backlog dependencies", brief: "Design B3."},
	}
}

// filterNow is the read clock of every test over filterRows: after each task's creation.
var filterNow = plus(3*day + 5*time.Hour)

func filterFixture(t *testing.T) *fixture {
	t.Helper()
	f := setupWith(t, shipped.AllWorkTypes(t))
	tx, err := f.db.BeginTx(t.Context(), nil)
	must(t, err)
	defer func() { _ = tx.Rollback() }()
	for _, r := range filterRows() {
		f.seed(t, tx, r)
	}
	must(t, tx.Commit())
	return f
}

// TestTaskListFilters pins AC-2's filters on GET /v1/tasks: state (backlog
// included), repo (the primary repo), label, work_type (the pinned name) and
// text, each alone and together (AND), newest first; archived tasks are
// hidden unless archived=true; computed_at is the read clock.
func TestTaskListFilters(t *testing.T) {
	f := filterFixture(t)
	h := f.reads(at(filterNow))
	page := read(t, h, "/v1/tasks", schemaTaskList)
	want(t, stamp(t, page["computed_at"]).Equal(instant(filterNow)), true)
	for _, c := range []struct {
		query string
		tasks []int
	}{
		{"", []int{19, 18, 17, 15, 14, 13, 12, 11, 10}},
		{"archived=false", []int{19, 18, 17, 15, 14, 13, 12, 11, 10}},
		{"archived=true", []int{19, 18, 17, 16, 15, 14, 13, 12, 11, 10}},
		{"state=backlog", []int{17, 11, 10}},
		{"repo=second-brain", []int{17, 12, 11}},
		{"label=project%3Afaro", []int{14, 11, 10}},
		{"label=project%3Afaro&archived=true", []int{16, 14, 11, 10}},
		{"work_type=dev.repo-lite", []int{17, 14, 13}},
		{"state=backlog&repo=second-brain", []int{17, 11}},
		{"state=backlog&label=later&repo=second-brain", []int{11}},
		{"state=done&archived=true", []int{19, 15}},
		{"label=nobody", nil},
	} {
		t.Run(c.query, func(t *testing.T) {
			wantTasks(t, read(t, h, "/v1/tasks?"+c.query, schemaTaskList), c.tasks)
		})
	}
}

// labelQuery is n distinct values of one label filter, the last of them last.
func labelQuery(name string, n int, last string) string {
	var b strings.Builder
	for i := range n - 1 {
		b.WriteString(name + "=l" + strconv.Itoa(i) + "&")
	}
	return b.String() + name + "=" + last
}

// TestTaskListFiltersBySeveralLabels: a task matches when it carries every
// label and at least one any_label, each task listed once however many of
// its labels match; both are ANDed with every other filter; an equal value
// repeated changes nothing, a comma belongs to the label, and each filter
// takes as many values as a task has labels (32).
func TestTaskListFiltersBySeveralLabels(t *testing.T) {
	f := filterFixture(t)
	write(t, f.db, "INSERT INTO task_labels(task_id,label) VALUES(?,'a,b')", id(12))
	h := f.reads(at(filterNow))
	for _, c := range []struct {
		query string
		tasks []int
	}{
		{"label=project%3Afaro&label=later", []int{11}},
		{"label=later&label=project%3Afaro", []int{11}},
		{"label=project%3Afaro&label=project%3Ahostres", nil},
		{"label=later&label=later", []int{19, 11}},
		{"any_label=later", []int{19, 11}},
		{"any_label=project%3Afaro&any_label=later", []int{19, 14, 11, 10}},
		{"any_label=project%3Ahostres&any_label=nobody", []int{13}},
		{"any_label=later&any_label=later", []int{19, 11}},
		{"any_label=nobody&any_label=noone", nil},
		{"any_label=a%2Cb", []int{12}},
		{"any_label=a&any_label=b", nil},
		{"label=project%3Afaro&any_label=later&any_label=project%3Ahostres", []int{11}},
		{"label=later&any_label=project%3Afaro&any_label=later", []int{19, 11}},
		{"label=later&label=project%3Afaro&any_label=project%3Ahostres", nil},
		{"any_label=project%3Afaro&any_label=later&state=backlog", []int{11, 10}},
		{"any_label=project%3Afaro&any_label=later&repo=second-brain", []int{11}},
		{"any_label=project%3Afaro&any_label=project%3Ahostres&work_type=dev.repo-lite", []int{14, 13}},
		{"label=project%3Afaro&any_label=project%3Afaro&state=backlog&repo=hostres&work_type=research", []int{10}},
		{"any_label=project%3Afaro&any_label=later&archived=true", []int{19, 16, 14, 11, 10}},
		{"any_label=project%3Afaro&any_label=project%3Ahostres&text=lease", []int{11, 10}},
		{"label=project%3Afaro&label=later&text=lease", []int{11}},
		{labelQuery("any_label", 32, "later"), []int{19, 11}},
		{labelQuery("label", 32, "later"), nil},
	} {
		t.Run(c.query, func(t *testing.T) {
			wantTasks(t, read(t, h, "/v1/tasks?"+c.query, schemaTaskList), c.tasks)
		})
	}
}

func wantTasks(t *testing.T, page object, tasks []int) {
	t.Helper()
	var expected []string
	for _, n := range tasks {
		expected = append(expected, id(n))
	}
	want(t, encoded(t, ids(t, page)), encoded(t, expected))
}

// TestTaskListTextIsAWordMatch pins AC-2's text filter: the text's words
// (maximal runs of letters and digits) each equal, case-folded, a word of
// the title or the brief; a part of a word is no match; several words must
// all be there, in either member; it combines with the other filters.
func TestTaskListTextIsAWordMatch(t *testing.T) {
	f := filterFixture(t)
	h := f.reads(at(filterNow))
	for _, c := range []struct {
		text  string
		tasks []int
	}{
		{"reclaim", []int{12, 10}},     // brief and title, any case; "reclaimable" is another word
		{"LEASE", []int{18, 11, 10}},   // "lease-free" holds the word lease; 16 is archived
		{"recla", nil},                 // a part of a word
		{"lease restart", []int{10}},   // every word, title and brief
		{"lease vault", []int{11}},     // both in the brief
		{"lease ghost", nil},           // one word missing
		{"ntfy.sh", []int{15}},         // words: ntfy, sh
		{"  digest  ", []int{11}},      // blanks around a word
		{"self-host NTFY", []int{15}},  // punctuation splits words
		{"b3", []int{19}},              // digits are word characters
		{"reclaim nothing", []int{12}}, // brief words only
		{"buttons ui gate", []int{14}}, // title words only, any order
		{"reclaimable", []int{13}},     // the whole longer word
		{"dependencies design", []int{19}},
	} {
		t.Run(c.text, func(t *testing.T) {
			wantTasks(t, read(t, h, "/v1/tasks?text="+url.QueryEscape(c.text), schemaTaskList), c.tasks)
		})
	}
	wantTasks(t, read(t, h, "/v1/tasks?text=lease&repo=second-brain", schemaTaskList), []int{11})
	wantTasks(t, read(t, h, "/v1/tasks?text=lease&archived=true", schemaTaskList), []int{18, 16, 11, 10})
}

// TestFilteredListPagesLikeTheWholeList pins AC-2: a filtered list pages
// with limit and before_seq over the matching tasks only, newest first, with
// next_before_seq set only while more matching tasks remain; every page but
// the last is full.
func TestFilteredListPagesLikeTheWholeList(t *testing.T) {
	f := filterFixture(t)
	h := f.reads(at(filterNow))
	for filter, tasks := range map[string][]int{
		"text=lease": {18, 11, 10}, "state=backlog": {17, 11, 10}, "label=project%3Afaro&archived=true": {16, 14, 11, 10},
		"any_label=project%3Afaro&any_label=later":                                    {19, 14, 11, 10},
		"any_label=project%3Afaro&any_label=later&text=lease&archived=true":           {16, 11, 10},
		"label=project%3Afaro&any_label=project%3Afaro&any_label=later&state=backlog": {11, 10},
	} {
		whole := read(t, h, "/v1/tasks?"+filter, schemaTaskList)
		wantTasks(t, whole, tasks)
		all := ids(t, whole)
		var paged []string
		cursor := ""
		for pages := 0; ; pages++ {
			if pages > len(all) {
				t.Fatalf("%s: paging does not end", filter)
			}
			page := read(t, h, "/v1/tasks?limit=1&"+filter+cursor, schemaTaskList)
			paged = append(paged, ids(t, page)...)
			want(t, len(items(t, page)), 1)
			if page["next_before_seq"] == nil {
				break
			}
			cursor = "&before_seq=" + page["next_before_seq"].(interface{ String() string }).String()
		}
		want(t, encoded(t, paged), encoded(t, all))
		exact := read(t, h, "/v1/tasks?limit="+strconv.Itoa(len(all))+"&"+filter, schemaTaskList)
		want(t, exact["next_before_seq"], nil)
	}
}

// TestTaskListRefusesBadFilters pins AC-2: an empty or malformed filter, a
// text with no word, archived other than true or false, a repeated single
// filter, and more label values than a task has labels are schema_invalid;
// one bad label value among good ones refuses the whole read.
// INV-3
func TestTaskListRefusesBadFilters(t *testing.T) {
	f := filterFixture(t)
	h := f.reads(at(filterNow))
	for _, q := range []string{
		"repo=", "label=", "work_type=", "text=", "text=%20%20", "text=...", "archived=", "archived=yes", "archived=1",
		"label=two%20words", "repo=a%09b", "text=" + strings.Repeat("a", 201),
		"repo=hostres&repo=second-brain", "text=a&text=b", "archived=true&archived=false",
		"state=done&state=queued", "work_type=research&work_type=dev.repo-lite", "limit=1&limit=2", "before_seq=5&before_seq=6",
		"any_label=", "any_label=two%20words", "label=a&label=", "any_label=a&any_label=b%09c",
		"label=a&label=" + strings.Repeat("b", 65), labelQuery("label", 33, "later"), labelQuery("any_label", 33, "later"),
	} {
		t.Run(q, func(t *testing.T) {
			refused(t, send(t, h, http.MethodGet, "/v1/tasks?"+q, token, nil), q, http.StatusUnprocessableEntity, "schema_invalid")
		})
	}
	read(t, h, "/v1/tasks?state=backlog", schemaTaskList)
}

// TestTaskListTextLimitCountsCharacters pins AC-2's text bound: at most 200
// characters, not bytes, of valid UTF-8; 150 Cyrillic letters (300 bytes)
// are read, 201 characters and a text that is not UTF-8 are schema_invalid.
func TestTaskListTextLimitCountsCharacters(t *testing.T) {
	f := filterFixture(t)
	h := f.reads(at(filterNow))
	wantTasks(t, read(t, h, "/v1/tasks?text="+url.QueryEscape(strings.Repeat("ж", 150)), schemaTaskList), nil)
	wantTasks(t, read(t, h, "/v1/tasks?text="+url.QueryEscape(strings.Repeat("ж", 197)+" b3"), schemaTaskList), nil)
	for _, q := range []string{"text=" + url.QueryEscape(strings.Repeat("ж", 201)), "text=%FFlease"} {
		refused(t, send(t, h, http.MethodGet, "/v1/tasks?"+q, token, nil), q, http.StatusUnprocessableEntity, "schema_invalid")
	}
}
