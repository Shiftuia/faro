package backlog_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/ui"
)

// element returns the markup of the element carrying id, from its start tag
// to its matching end tag, and that start tag.
func element(t *testing.T, body, id string) (string, string) {
	t.Helper()
	at := strings.Index(body, ` id="`+id+`"`)
	if at < 0 {
		t.Fatalf("no element with id %q", id)
	}
	start := strings.LastIndexByte(body[:at], '<')
	end := strings.IndexByte(body[at:], '>') + at + 1
	tag := body[start:end]
	name := strings.Fields(strings.TrimPrefix(tag, "<"))[0]
	depth, i := 0, start
	for {
		open := strings.Index(body[i:], "<"+name)
		closing := strings.Index(body[i:], "</"+name+">")
		if closing < 0 {
			t.Fatalf("element %q never closes", id)
		}
		if open >= 0 && open < closing {
			depth++
			i += open + 1
			continue
		}
		depth--
		i += closing + len("</"+name+">")
		if depth == 0 {
			return body[start:i], tag
		}
	}
}

// TestUIShowsTheBacklogCollapsedBelowQueue pins AC-3: the screen and its live
// fragment show the backlog in its own section below Queue, collapsed (a
// details element without open), one link per backlog task with its title
// and none for another state; the counter strip counts it as count-backlog;
// Queue does not list a backlog task; nothing on the page writes.
func TestUIShowsTheBacklogCollapsedBelowQueue(t *testing.T) {
	f := setup(t)
	tx, err := f.db.BeginTx(t.Context(), nil)
	must(t, err)
	for _, r := range []row{
		{n: 10, state: "backlog", title: "Gate buttons in the UI", priority: "p1"},
		{n: 11, state: "backlog", title: "Typed question gate", repo: "second-brain"},
		{n: 12, state: "backlog", title: "Model ladder", priority: "p3"},
		{n: 13, state: "queued", title: "Already queued"},
		{n: 14, state: "running", title: "Running now"},
	} {
		f.seed(t, tx, r)
	}
	must(t, tx.Commit())
	screen := ui.New(f.reads(at(minute)))
	for _, path := range []string{"/ui/", "/ui/live"} {
		t.Run(path, func(t *testing.T) {
			w := send(t, screen, http.MethodGet, path, token, nil)
			want(t, w.Code, http.StatusOK)
			body := w.Body.String()
			queue := strings.Index(body, ` id="queue"`)
			section, tag := element(t, body, "backlog")
			if at := strings.Index(body, ` id="backlog"`); queue < 0 || at < queue {
				t.Fatal("the backlog section is not below Queue")
			}
			if !strings.HasPrefix(tag, "<details") || strings.Contains(tag, " open") {
				t.Fatalf("the backlog section starts %q, want a collapsed details element", tag)
			}
			for n, title := range map[int]string{10: "Gate buttons in the UI", 11: "Typed question gate", 12: "Model ladder"} {
				if !strings.Contains(section, `href="tasks/`+id(n)+`"`) || !strings.Contains(section, title) {
					t.Errorf("the backlog section lacks task %d (%s)", n, title)
				}
			}
			for _, n := range []int{13, 14} {
				if strings.Contains(section, id(n)) {
					t.Errorf("the backlog section lists task %d, which is not in backlog", n)
				}
			}
			queued, _ := element(t, body, "queue")
			for _, n := range []int{10, 11, 12} {
				if strings.Contains(queued, id(n)) {
					t.Errorf("Queue lists backlog task %d", n)
				}
			}
			counter, _ := element(t, body, "count-backlog")
			if !strings.Contains(counter, "3") {
				t.Errorf("count-backlog reads %q, want 3", counter)
			}
			for _, banned := range []string{"<form", "<button", "<input", "<select", "<textarea", "method="} {
				if strings.Contains(strings.ToLower(body), banned) {
					t.Errorf("the screen holds %s: the UI writes nothing", banned)
				}
			}
		})
	}
}
