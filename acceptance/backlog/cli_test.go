package backlog_test

import (
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// line is the default output line of one task: seq, state, work type,
// primary repo ("-" for none), labels joined by commas ("-" for none), age
// against the list's computed_at, title (a tab or line break read as a
// space) and the hint: the class while backlog or queued, the current stage
// while running, gate:<kind> while blocked, the outcome code once ended.
func line(f *fixture, t *testing.T, n int, fields ...string) string {
	return strconv.Itoa(f.seq(t, n)) + "\t" + strings.Join(fields, "\t") + "\n"
}

// listed is the default `faro task list` over filterRows at filterNow, newest first.
func listed(f *fixture, t *testing.T, tasks ...int) string {
	rows := map[int][]string{
		19: {"done", "research", "hostres", "later", "3d", "Backlog dependencies", "delivered"},
		18: {"queued", "research", "hostres", "-", "3d", "Typed question gate", "p2"},
		17: {"backlog", "dev.repo-lite", "second-brain", "-", "7m", "Model ladder", "p2"},
		15: {"done", "research", "-", "-", "3d", "Self-host ntfy?", "delivered"},
		14: {"blocked", "dev.repo-lite", "hostres", "project:faro", "3d", "Gate buttons in UI", "gate:failure"},
		13: {"running", "dev.repo-lite", "hostres", "project:hostres", "1d", "Fix GC sweep", "execute"},
		12: {"queued", "research", "second-brain", "-", "30s", "Vault index", "p2"},
		11: {"backlog", "research", "second-brain", "later,project:faro", "5h", "Weekly digest", "p3"},
		10: {"backlog", "research", "hostres", "project:faro", "3d", "Lease reclaim after restart", "p1"},
	}
	var out strings.Builder
	for _, n := range tasks {
		out.WriteString(line(f, t, n, rows[n]...))
	}
	return out.String()
}

func cliFixture(t *testing.T) (*fixture, *loopback) {
	f := filterFixture(t)
	return f, &loopback{h: f.reads(at(filterNow))}
}

// TestCLITaskListPrintsOneLinePerTask pins AC-2: `faro task list` prints one
// tab-separated line per task by default, byte for byte, newest first,
// archived tasks hidden; --archived lists them too.
func TestCLITaskListPrintsOneLinePerTask(t *testing.T) {
	f, l := cliFixture(t)
	want(t, ok(t, l, "task", "list"), listed(f, t, 19, 18, 17, 15, 14, 13, 12, 11, 10))
	archived := ok(t, l, "task", "list", "--archived")
	want(t, strings.Count(archived, "\n"), 10)
	if !strings.Contains(archived, line(f, t, 16, "cancelled", "research", "hostres", "project:faro", "3d", "Old lease idea", "cancelled")) {
		t.Fatalf("--archived does not list the archived task:\n%s", archived)
	}
}

// TestCLITaskListFiltersAreQueryParameters pins AC-2: each filter flag is the
// list read's parameter of the same meaning in the first request, and the
// output holds the matching tasks only.
func TestCLITaskListFiltersAreQueryParameters(t *testing.T) {
	f, l := cliFixture(t)
	out := ok(t, l, "task", "list", "--state", "backlog", "--repo", "second-brain", "--label", "project:faro",
		"--work-type", "research", "--text", "lease notes", "--archived")
	want(t, out, listed(f, t, 11))
	first := l.seen[0]
	want(t, first.Method, http.MethodGet)
	want(t, first.URL.Path, "/v1/tasks")
	query := first.URL.Query()
	for name, value := range map[string]string{"state": "backlog", "repo": "second-brain", "label": "project:faro",
		"work_type": "research", "text": "lease notes", "archived": "true"} {
		if got := query[name]; len(got) != 1 || got[0] != value {
			t.Errorf("query %s = %q, want %q (%s)", name, got, value, first.URL.RawQuery)
		}
	}
	for name := range query {
		switch name {
		case "state", "repo", "label", "work_type", "text", "archived", "limit", "before_seq":
		default:
			t.Errorf("unexpected query parameter %s", name)
		}
	}
	l.seen = nil
	want(t, ok(t, l, "task", "list", "--text", "reclaim"), listed(f, t, 12, 10))
	want(t, l.seen[0].URL.Query().Get("archived"), "")
}

// TestCLIFiltersBySeveralLabels: --label repeated asks for every label,
// --any-label repeated for at least one, in `task list` and in `ready`; each
// value is one query parameter, sent whole, next to the other filters. More
// values than the server takes is its refusal, printed.
func TestCLIFiltersBySeveralLabels(t *testing.T) {
	f, l := cliFixture(t)
	every := []string{"--label", "project:faro", "--label", "later"}
	either := []string{"--any-label", "project:hostres", "--any-label", "later"}
	for _, c := range []struct {
		command []string
		filters [][]string
		tasks   []int
	}{
		{[]string{"task", "list"}, [][]string{every}, []int{11}},
		{[]string{"task", "list"}, [][]string{either}, []int{19, 13, 11}},
		{[]string{"task", "list"}, [][]string{every, either}, []int{11}},
		{[]string{"task", "list"}, [][]string{either, {"--state", "done", "--repo", "hostres", "--work-type", "research"}}, []int{19}},
		{[]string{"ready"}, [][]string{every}, []int{11}},
		{[]string{"ready"}, [][]string{{"--any-label", "project:faro", "--any-label", "later"}}, []int{10, 11}},
		{[]string{"ready"}, [][]string{every, either, {"--repo", "second-brain"}}, []int{11}},
	} {
		args := slices.Concat(c.command, slices.Concat(c.filters...))
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			want(t, ok(t, l, args...), listed(f, t, c.tasks...))
		})
	}

	l.seen = nil
	ok(t, l, slices.Concat([]string{"task", "list"}, every, either, []string{"--any-label", "a,b"})...)
	query := l.seen[0].URL.Query()
	want(t, encoded(t, query["label"]), encoded(t, []string{"project:faro", "later"}))
	want(t, encoded(t, query["any_label"]), encoded(t, []string{"project:hostres", "later", "a,b"}))

	excess := []string{"task", "list"}
	for i := range 33 {
		excess = append(excess, "--any-label", "l"+strconv.Itoa(i))
	}
	status, out, errOut := run(t, l, excess...)
	want(t, status, 1)
	want(t, out, "")
	want(t, strings.Contains(errOut, "schema_invalid"), true)
}

// TestCLITaskListFieldsAndJSON pins AC-2: --fields prints the named columns
// in the given order (id, seq, state, work_type, repo, labels, age, title,
// hint, priority); --json prints the server's task_list document unchanged.
func TestCLITaskListFieldsAndJSON(t *testing.T) {
	f, l := cliFixture(t)
	out := ok(t, l, "task", "list", "--state", "backlog", "--fields", "title,seq,priority,id")
	var expected strings.Builder
	for _, n := range []int{17, 11, 10} {
		title := map[int]string{17: "Model ladder", 11: "Weekly digest", 10: "Lease reclaim after restart"}[n]
		class := map[int]string{17: "p2", 11: "p3", 10: "p1"}[n]
		expected.WriteString(title + "\t" + strconv.Itoa(f.seq(t, n)) + "\t" + class + "\t" + id(n) + "\n")
	}
	want(t, out, expected.String())

	direct := send(t, f.reads(at(filterNow)), http.MethodGet, "/v1/tasks?state=backlog", token, nil)
	want(t, canon(t, []byte(ok(t, l, "task", "list", "--json", "--state", "backlog"))), canon(t, direct.Body.Bytes()))
}

// TestCLIAcceptsSeqForAnID pins AC-2: `faro task show 12` and `faro task
// show '#12'` print the document `faro task show <id>` prints.
func TestCLIAcceptsSeqForAnID(t *testing.T) {
	f, l := cliFixture(t)
	byID := ok(t, l, "task", "show", id(14))
	seq := strconv.Itoa(f.seq(t, 14))
	want(t, canon(t, []byte(ok(t, l, "task", "show", seq))), canon(t, []byte(byID)))
	want(t, canon(t, []byte(ok(t, l, "task", "show", "#"+seq))), canon(t, []byte(byID)))
	status, out, errOut := run(t, l, "task", "show", "#987654")
	want(t, status, 1)
	want(t, out, "")
	want(t, strings.Contains(errOut, "unknown_task"), true)
}

// TestCLIEventsTakesATaskSeq pins AC-2 (a task argument takes #seq):
// `faro events --task '#N'` and `--task N` print the events of the task seq
// N names, as `--task <id>` does, the read filtered by that id; an unknown
// seq fails with unknown_task and prints nothing.
func TestCLIEventsTakesATaskSeq(t *testing.T) {
	f := setup(t)
	writes := f.writes(f.engine(at(epoch)))
	task := intake(t, writes, spec(t, "events-of-one", held))
	intake(t, writes, spec(t, "events-of-another", held))
	seq := strconv.Itoa(scalar[int](t, f.peer, "SELECT seq FROM tasks WHERE id=?", task))
	l := &loopback{h: f.reads(at(minute))}
	byID := canon(t, []byte(ok(t, l, "events", "--task", task)))
	for _, ref := range []string{"#" + seq, seq} {
		l.seen = nil
		want(t, canon(t, []byte(ok(t, l, "events", "--task", ref))), byID)
		last := l.seen[len(l.seen)-1]
		want(t, last.URL.Path, "/v1/events")
		want(t, last.URL.Query().Get("task"), task)
	}
	status, out, errOut := run(t, l, "events", "--task", "#987654")
	want(t, status, 1)
	want(t, out, "")
	want(t, strings.Contains(errOut, "unknown_task"), true)
}

// TestCLIUsageErrorsSendNothing pins AC-2: malformed backlog and list
// commands exit 2 with a message on stderr before any request.
// INV-3
func TestCLIUsageErrorsSendNothing(t *testing.T) {
	_, l := cliFixture(t)
	for _, args := range [][]string{
		{"task", "list", "--fields"}, {"task", "list", "--fields", "seq,bogus"}, {"task", "list", "--fields", ""},
		{"task", "list", "--archived", "yes"}, {"task", "list", "--state", "archived"}, {"task", "list", "--repo"},
		{"task", "list", "--label", "a", "--label"}, {"task", "list", "--label", "a", "--label", ""}, {"task", "list", "--any-label", ""},
		{"task", "list", "--repo", "a", "--repo", "b"}, {"task", "list", "--state", "done", "--state", "queued"},
		{"task", "list", "--work-type", "a", "--work-type", "b"}, {"task", "list", "--text", "a", "--text", "b"},
		{"task", "list", "--limit", "1", "--limit", "2"}, {"task", "list", "--fields", "seq", "--fields", "id"},
		{"ready", "--any-label"}, {"ready", "--any-label", "a", "--any-label", ""}, {"ready", "--repo", "a", "--repo", "b"},
		{"task", "release"}, {"task", "archive"}, {"task", "label", id(10)}, {"task", "label", id(10), "plain"},
		{"task", "label", id(10), "+"}, {"task", "label"}, {"task", "priority", id(10)}, {"task", "priority", id(10), "p9"},
		{"task", "priority", id(10), "p1", "p2"}, {"task", "show", "#"}, {"task", "show", "#x"},
		{"task", "label", "#42", ""}, {"task", "label", id(10), "+x", ""}, {"events", "--task", "#"}, {"events", "--task", "#x"},
		{"ready", "extra"}, {"attention", "--hours"}, {"attention", "--hours", "0"}, {"attention", "--hours", "x"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			l.seen = nil
			status, out, errOut := run(t, l, args...)
			want(t, status, 2)
			want(t, out, "")
			want(t, errOut != "", true)
			want(t, len(l.seen), 0)
		})
	}
}

// TestCLIReadyListsTheBacklogInReleaseOrder pins AC-2: `faro ready` prints
// the backlog in release order, class first and then seq, one default line
// each; its filters narrow it.
func TestCLIReadyListsTheBacklogInReleaseOrder(t *testing.T) {
	f, l := cliFixture(t)
	want(t, ok(t, l, "ready"), listed(f, t, 10, 17, 11))
	want(t, ok(t, l, "ready", "--repo", "second-brain"), listed(f, t, 17, 11))
	want(t, ok(t, l, "ready", "--label", "project:faro"), listed(f, t, 10, 11))
	want(t, ok(t, l, "ready", "--text", "ladder"), listed(f, t, 17))
}

// TestCLIBacklogWrites pins AC-1 and AC-2: `faro task priority`, `task
// label <id> +x -y`, `task release <id…>` and `task archive <id…>` post the
// engine's inputs, ids or #seq alike, and exit 0 silently on stderr; a
// release that one task refuses still releases the others, exits 1 and
// names the refusal.
func TestCLIBacklogWrites(t *testing.T) {
	f := setup(t)
	writes := f.writes(f.engine(at(epoch)))
	l := &loopback{h: both{reads: f.reads(at(minute)), writes: writes}}
	a := intake(t, writes, spec(t, "cli-a", func(s object) { held(s); s["labels"] = []string{"later"} }))
	b := intake(t, writes, spec(t, "cli-b", held))
	c := intake(t, writes, spec(t, "cli-c", held))
	queued := intake(t, writes, spec(t, "cli-queued", nil))
	bSeq := strconv.Itoa(scalar[int](t, f.peer, "SELECT seq FROM tasks WHERE id=?", b))

	ok(t, l, "task", "priority", a, "p1")
	want(t, scalar[string](t, f.peer, "SELECT priority_class FROM tasks WHERE id=?", a), "p1")
	ok(t, l, "task", "label", "#"+bSeq, "+project:faro", "+b1")
	ok(t, l, "task", "label", a, "+area:ui", "-later")
	reads := f.reads(at(minute))
	want(t, encoded(t, strs(summaryOf(t, reads, a)["labels"])), encoded(t, []string{"area:ui"}))
	want(t, encoded(t, strs(summaryOf(t, reads, b)["labels"])), encoded(t, []string{"b1", "project:faro"}))

	ok(t, l, "task", "release", a, "#"+bSeq)
	want(t, f.stateOf(t, a), "queued")
	want(t, f.stateOf(t, b), "queued")

	status, _, errOut := run(t, l, "task", "release", queued, c)
	want(t, status, 1)
	want(t, strings.Contains(errOut, "invalid_transition"), true)
	want(t, f.stateOf(t, c), "queued")

	accepted(t, writes, "/v1/tasks/"+queued+"/cancel", cancelBody("cli-cancel"))
	ok(t, l, "task", "archive", queued)
	if summaryOf(t, reads, queued)["archived_at"] == nil {
		t.Fatal("task archive left archived_at null")
	}
	for _, r := range l.seen {
		if r.Method == http.MethodPost && r.URL.Path == "/v1/tasks/"+queued+"/archive" {
			return
		}
	}
	t.Fatalf("task archive never posted /v1/tasks/%s/archive", queued)
}

// attentionRows: two gated tasks, failures ended 2 h and 30 h before
// attentionNow, a delivery 1 h before, an archived failure, and tasks that
// need nobody.
func attentionRows() []row {
	return []row{
		{n: 30, state: "blocked", gate: "failure", title: "Check keeps failing"},
		{n: 31, state: "blocked", gate: "decision", title: "Which variant?"},
		{n: 32, state: "cancelled", closed: plus(46 * time.Hour), title: "Failed two hours ago"},
		{n: 33, state: "cancelled", closed: plus(18 * time.Hour), title: "Failed yesterday"},
		{n: 34, state: "done", closed: plus(47 * time.Hour), title: "Delivered an hour ago"},
		{n: 35, state: "cancelled", closed: plus(47 * time.Hour), archived: plus(47 * time.Hour), title: "Archived failure"},
		{n: 36, state: "running", title: "Busy"},
		{n: 37, state: "backlog", title: "Someday"},
		{n: 38, state: "queued", title: "Waiting for a slot"},
	}
}

// attentionNow is two days after epoch.
var attentionNow = plus(2 * day)

// TestCLIAttentionShowsGatesAndRecentFailures pins AC-2: `faro attention`
// prints the tasks waiting on a gate, then the tasks that ended cancelled
// within the last 24 hours (--hours N widens it), one default line each;
// archived, delivered, running, queued and backlog tasks are not there.
func TestCLIAttentionShowsGatesAndRecentFailures(t *testing.T) {
	f := setup(t)
	tx, err := f.db.BeginTx(t.Context(), nil)
	must(t, err)
	for _, r := range attentionRows() {
		f.seed(t, tx, r)
	}
	must(t, tx.Commit())
	l := &loopback{h: f.reads(at(attentionNow))}
	hints := map[int]string{30: "gate:failure", 31: "gate:decision", 32: "cancelled", 33: "cancelled"}
	check := func(out string, gated, failed []int) {
		t.Helper()
		lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
		if len(lines) != len(gated)+len(failed) {
			t.Fatalf("attention printed %d lines, want %d:\n%s", len(lines), len(gated)+len(failed), out)
		}
		bySeq := map[string]int{}
		for n := range hints {
			bySeq[strconv.Itoa(f.seq(t, n))] = n
		}
		for i, text := range lines {
			fields := strings.Split(text, "\t")
			n := bySeq[fields[0]]
			group := failed
			if i < len(gated) {
				group = gated
			}
			if !slices.Contains(group, n) || fields[len(fields)-1] != hints[n] {
				t.Fatalf("line %d %q: want a task of %v with its hint, gated tasks first\n%s", i, text, group, out)
			}
		}
	}
	check(ok(t, l, "attention"), []int{30, 31}, []int{32})
	check(ok(t, l, "attention", "--hours", "48"), []int{30, 31}, []int{32, 33})
}

// TestCLIReadyFollowsTheBacklogAcrossPages pins AC-2: `faro ready` lists
// every backlog task in release order even when one list page holds fewer.
func TestCLIReadyFollowsTheBacklogAcrossPages(t *testing.T) {
	f := setup(t)
	tx, err := f.db.BeginTx(t.Context(), nil)
	must(t, err)
	for n := 100; n < 205; n++ {
		f.seed(t, tx, row{n: n, state: "backlog", priority: "p" + strconv.Itoa(1+n%3)})
	}
	must(t, tx.Commit())
	out := ok(t, &loopback{h: f.reads(at(minute))}, "ready", "--fields", "priority,seq")
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	want(t, len(lines), 105)
	prevClass, prevSeq := "", 0
	for i, text := range lines {
		fields := strings.Split(text, "\t")
		seq, err := strconv.Atoi(fields[1])
		must(t, err)
		if fields[0] < prevClass || (fields[0] == prevClass && seq <= prevSeq) {
			t.Fatalf("ready is not in release order at line %d: %q after %s\t%d", i, text, prevClass, prevSeq)
		}
		prevClass, prevSeq = fields[0], seq
	}
}
