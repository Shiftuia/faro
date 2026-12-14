package ui

import (
	"github.com/Shiftuia/faro/contract"
	"slices"
	"strings"
	"time"
)

// buildBacklog renders Backlog: held tasks in release order, class first and then the order they were held in.
// The section only reads; releasing is the CLI's.
func buildBacklog(reads screenReads, now time.Time) backlogView {
	if reads.backlogFail != nil {
		return backlogView{Error: reads.backlogFail.message}
	}
	items := slices.Clone(reads.backlog.Items)
	slices.SortStableFunc(items, func(a, b contract.TaskSummary) int {
		if c := strings.Compare(string(a.PriorityClass), string(b.PriorityClass)); c != 0 {
			return c
		}
		return int(a.Seq) - int(b.Seq)
	})
	v := backlogView{More: reads.backlog.NextBeforeSeq != nil}
	for _, t := range items {
		held, title := asOf(now, t.CreatedAt)
		v.Rows = append(v.Rows, backlogRow{
			TaskID: string(t.ID), Seq: int(t.Seq), Title: t.Title, Class: string(t.PriorityClass) + " · " + string(t.Tier), Repo: repoOf(t.PrimaryRepo),
			Age: queueCell{Text: held, Title: title, Value: string(t.CreatedAt)},
		})
	}
	return v
}
