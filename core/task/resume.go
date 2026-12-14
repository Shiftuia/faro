package task

import (
	"errors"
	"strconv"

	"github.com/Shiftuia/faro/contract"
)

// outcomeLanded is the end of a task whose change reached the main branch: the one end nothing continues from.
const outcomeLanded contract.OutcomeCode = "landed"

// ErrResumeNotEnded marks a task that is still open or ended landed: there is nothing to continue.
var ErrResumeNotEnded = errors.New("task: only a task that ended without landing can be resumed")

// ErrResumeNoOutput marks an ended task none of whose runs recorded an output.
var ErrResumeNoOutput = errors.New("task: the task recorded no output to continue from")

// ResumeFrom is the record of a task that continues from s's newest recorded output: the run and commit of that
// output and the root its change is measured from, the chain a review's diff base follows. The stage it enters at is
// the caller's to set: it needs the work type.
func ResumeFrom(s State) (contract.TaskResume, error) {
	rec := s.Task.Record
	closed := rec.State == contract.TaskStateCancelled || (rec.State == contract.TaskStateDone && rec.Outcome != nil)
	if !closed || (rec.Outcome != nil && rec.Outcome.Code == outcomeLanded) {
		return contract.TaskResume{}, ErrResumeNotEnded
	}
	out := newestOutputRun(s.Runs)
	if out == nil {
		return contract.TaskResume{}, ErrResumeNoOutput
	}
	return contract.TaskResume{
		RunID: out.ID, Commit: out.Output.Commit, DiffBase: *diffBaseOf(s.Runs, out.Output.Commit),
	}, nil
}

// ResumeBrief is the brief of the task that resumes rec: the line naming the ended task, its end and the note, then
// the ended task's own brief.
func ResumeBrief(rec contract.TaskRecord, note *string) string {
	line := "Resumed from #" + strconv.FormatInt(int64(rec.Seq), 10) + " (ended " + string(rec.Outcome.Code) + ")"
	if note != nil {
		line += ": " + *note
	}
	return line + "\n\n" + rec.Spec.BriefMD
}

// ResumableAt reports whether a run of stage checks out the task's rw-main output, the only runs a resume can enter
// at: a check stage, or an agent stage whose one-repo workspace is rw-main.
func ResumableAt(stage contract.WorkTypeStage) bool {
	if stage.Kind == contract.StageKindCheck {
		return true
	}
	return stage.Agent != nil && stage.Agent.Workspace.One != nil && *stage.Agent.Workspace.One == contract.WorkspaceKindRwMain
}

// resumeCheckout is the checkout of a run of a resumed task that has no output of its own to check out: the ended
// task's change, rebased onto the main branch's pin by Prepare. Nil for a task that was not resumed.
func resumeCheckout(rec contract.TaskRecord) *contract.JobReposElemCheckout {
	r := rec.Resume
	if r == nil {
		return nil
	}
	return &contract.JobReposElemCheckout{Commit: r.Commit, FromRun: r.RunID, DiffBase: ptr(r.DiffBase), Rebase: ptr(true)}
}
