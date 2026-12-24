package ui

import (
	"context"
	"net/http"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// screenReads are the nine reads the screen and its fragment make, the backlog's one per page of held tasks, and
// never a task's own read.
type screenReads struct {
	queue            contract.Queue
	quota            contract.Quota
	health           contract.Health
	running, blocked contract.TaskList
	done, cancelled  contract.TaskList
	backlog          contract.TaskList
	nodes            contract.Nodes
	queueFail        *readFailure
	healthFail       *readFailure
	quotaFail        *readFailure
	runningFail      *readFailure
	blockedFail      *readFailure
	doneFail         *readFailure
	cancelledFail    *readFailure
	backlogFail      *readFailure
	nodesFail        *readFailure
}

// screen renders /ui/, the owner's screen.
func (s *server) screen(w http.ResponseWriter, r *http.Request) {
	reads, authFail := s.fetchScreen(r.Context(), authHeader(r))
	if authFail != 0 {
		s.smallStatus(w, r, authFail)
		return
	}
	s.renderPage(w, r, "screen.html", buildScreen(reads, screenNow(reads)))
}

// screenLive answers /ui/live, the screen's own live region.
func (s *server) screenLive(w http.ResponseWriter, r *http.Request) {
	reads, authFail := s.fetchScreen(r.Context(), authHeader(r))
	if authFail != 0 {
		s.smallStatus(w, r, authFail)
		return
	}
	s.renderFragment(w, r, "live", buildScreen(reads, screenNow(reads)))
}

// authHeader copies the incoming request's Authorization header(s) verbatim,
// so a missing or a repeated one reaches the read handler as it is.
func authHeader(r *http.Request) []string { return r.Header["Authorization"] }

func isAuthFailure(status int) bool {
	return status == http.StatusUnauthorized || status == http.StatusForbidden
}

// backlogPath asks for the largest page the list read serves, so the few hundred held tasks take one read.
const backlogPath = "/v1/tasks?state=backlog&limit=500"

// fetchBacklog reads every held task, page after page, so the table sorts and filters the whole backlog. A failed
// page fails the block: part of a backlog would read as all of it.
func (s *server) fetchBacklog(ctx context.Context, auth []string) (contract.TaskList, *readFailure) {
	all, fail := fetch[contract.TaskList](ctx, s.reads, auth, backlogPath, schemaTaskList)
	for fail == nil && all.NextBeforeSeq != nil {
		var page contract.TaskList
		page, fail = fetch[contract.TaskList](ctx, s.reads, auth, backlogPath+"&before_seq="+itoa(int(*all.NextBeforeSeq)), schemaTaskList)
		all.Items, all.NextBeforeSeq = append(all.Items, page.Items...), page.NextBeforeSeq
	}
	return all, fail
}

// fetchScreen makes the screen's reads. The queue read gates the page:
// a caller the queue read refuses is refused outright, with none of the
// other reads made.
func (s *server) fetchScreen(ctx context.Context, auth []string) (screenReads, int) {
	var out screenReads
	out.queue, out.queueFail = fetch[contract.Queue](ctx, s.reads, auth, "/v1/queue", schemaQueue)
	if out.queueFail != nil && isAuthFailure(out.queueFail.status) {
		return out, out.queueFail.status
	}
	out.quota, out.quotaFail = fetch[contract.Quota](ctx, s.reads, auth, "/v1/quota", schemaQuota)
	out.health, out.healthFail = fetch[contract.Health](ctx, s.reads, auth, "/v1/health", schemaHealth)
	out.running, out.runningFail = fetch[contract.TaskList](ctx, s.reads, auth, "/v1/tasks?state=running&limit=100", schemaTaskList)
	out.blocked, out.blockedFail = fetch[contract.TaskList](ctx, s.reads, auth, "/v1/tasks?state=blocked&limit=100", schemaTaskList)
	out.done, out.doneFail = fetch[contract.TaskList](ctx, s.reads, auth, closedPath(contract.TaskStateDone, 0), schemaTaskList)
	out.cancelled, out.cancelledFail = fetch[contract.TaskList](ctx, s.reads, auth, closedPath(contract.TaskStateCancelled, 0), schemaTaskList)
	out.backlog, out.backlogFail = s.fetchBacklog(ctx, auth)
	out.nodes, out.nodesFail = fetch[contract.Nodes](ctx, s.reads, auth, "/v1/nodes", schemaNodes)
	return out, 0
}

// screenNow is the clock every relative time on the screen reads against:
// the queue's own computed_at, empty while that read has failed.
func screenNow(reads screenReads) time.Time { return readClock(reads.queue.ComputedAt) }

// readClock is the instant a read was computed at, or the wall clock without one.
func readClock(computedAt contract.Timestamp) time.Time {
	if at, err := time.Parse(time.RFC3339Nano, string(computedAt)); err == nil {
		return at
	}
	return time.Now().UTC()
}

// buildScreen turns one snapshot of reads into the screen's view model. A
// task the reads report in more than one block stays in the first of Now,
// Queue and Finished that holds it.
func buildScreen(reads screenReads, now time.Time) screenView {
	nowView := buildNow(reads, now)
	claimed := claim(nil, nowView.Items)
	queueView := buildQueue(reads, now, claimed)
	claimed = claimRows(claimed, queueView.Rows)
	return screenView{
		Health:  buildHealth(reads, now),
		Nodes:   buildNodes(reads, now),
		Counts:  buildCounts(reads, now),
		Now:     nowView,
		Queue:   queueView,
		Backlog: buildBacklog(reads, now),
		Recent:  buildRecent(reads, now, claimed),
		Legend:  legendCircles(),
	}
}

func claim(ids map[string]bool, items []nowItem) map[string]bool {
	if ids == nil {
		ids = map[string]bool{}
	}
	for _, it := range items {
		ids[it.TaskID] = true
	}
	return ids
}

func claimRows(ids map[string]bool, rows []queueRow) map[string]bool {
	for _, r := range rows {
		ids[r.TaskID] = true
	}
	return ids
}
