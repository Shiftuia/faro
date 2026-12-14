package ui

import (
	"time"

	"github.com/Shiftuia/faro/contract"
)

// buildQueue renders Queue: queued tasks in scheduling order, their
// position, class, tier, repo, the first wait visible and every wait in
// its title.
func buildQueue(reads screenReads, now time.Time, exclude map[string]bool) queueView {
	if reads.queueFail != nil {
		return queueView{Error: reads.queueFail.message}
	}
	v := queueView{}
	for _, row := range reads.queue.Tasks {
		if exclude[string(row.Task.ID)] {
			continue
		}
		v.Rows = append(v.Rows, queueRowOf(row, now))
	}
	return v
}

func queueRowOf(row contract.QueueTasksElem, now time.Time) queueRow {
	t := row.Task
	out := queueRow{
		TaskID: string(t.ID), Seq: int(t.Seq), Title: t.Title, Position: row.Position,
		Class: string(t.PriorityClass) + " · " + string(t.Tier), Repo: repoOf(t.PrimaryRepo),
	}
	waitingText, waitingTitle := asOf(now, t.CreatedAt)
	out.Waiting = queueCell{Text: waitingText, Title: waitingTitle, Value: string(t.CreatedAt)}
	wait := screenWait(now, row.Waits)
	out.Why = queueCell{Text: wait.Text, Title: wait.Title}
	if out.Why.Text == "" {
		out.Why.Text = dash
	} else {
		out.Why.Value = out.Why.Text
	}
	return out
}

func repoOf(k *contract.Key) string {
	if k == nil {
		return ""
	}
	return string(*k)
}
