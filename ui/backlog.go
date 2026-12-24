package ui

import (
	"slices"
	"strings"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// buildBacklog renders Backlog: every held task in release order, class first and then the order they were held in.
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
	v := backlogView{}
	for _, t := range items {
		v.Rows = append(v.Rows, backlogRow{
			listCells: listCellsOf(t), Tier: tierText(t.Tier), Class: string(t.PriorityClass),
			Age: ageOf(now, t.CreatedAt),
		})
	}
	return v
}

func listCellsOf(t contract.TaskSummary) listCells {
	out := listCells{
		TaskID: string(t.ID), Seq: int(t.Seq), Title: t.Title, WorkType: string(t.WorkType),
		Repo: queueCell{Text: dash}, Labels: queueCell{Text: dash},
	}
	if repo := repoOf(t.PrimaryRepo); repo != "" {
		out.Repo = queueCell{Text: repo, Value: repo}
	}
	if len(t.Labels) > 0 {
		labels := make([]string, len(t.Labels))
		for i, l := range t.Labels {
			labels[i] = string(l)
		}
		out.Labels = queueCell{Text: strings.Join(labels, ", "), Value: strings.Join(labels, " ")}
	}
	return out
}

// ageOf is how long ago a task was created: whole days, whole hours below one day, the exact time in its title,
// sorting by the seconds.
func ageOf(now time.Time, created contract.Timestamp) queueCell {
	at, err := time.Parse(time.RFC3339Nano, string(created))
	if err != nil {
		return queueCell{Text: dash, Title: string(created)}
	}
	age := max(now.Sub(at), 0)
	text := itoa(int(age/time.Hour)) + "h"
	if age >= 24*time.Hour {
		text = itoa(int(age/(24*time.Hour))) + "d"
	}
	return queueCell{Text: text, Title: string(created), Value: itoa(int(age / time.Second))}
}
