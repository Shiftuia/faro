package step10_test

import (
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// The retry ladder starts the next attempt itself. Only a changed, safe tree can cross that boundary.
func TestAStalledRunAutomaticallyRetriesWithOnlySafePartialWork(t *testing.T) {
	t.Parallel()
	source, _ := leakSource()
	for _, tc := range []struct {
		name string
		edit func(*testing.T, string)
		keep bool
	}{
		{"changed", writeStoppedWork, true},
		{"unchanged", nil, false},
		{"secret", func(t *testing.T, ws string) {
			writeStoppedWork(t, ws)
			writeTree(t, ws, map[string]string{leakFile: source})
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			withAdapter(t, func(t *testing.T) {
				repo := devFixtureRepo(t)
				f := preparedRun(t)
				withGit(t, f, lookGit(t))
				out := runLimitFlow(t, f, limitFlow{repo: repo,
					attempts: []limitAttempt{{edit: tc.edit, end: endStall}, {edit: addNote, end: endDone}}})
				runs := wantStages(t, out.detail, "implement", "implement")
				stopped, next := runs[0], runs[1]
				if len(out.detail.Gates) != 0 {
					t.Fatalf("stall needed an owner decision: %+v", out.detail.Gates)
				}
				wantEndedDone(t, out.detail)
				if !tc.keep {
					wantFailedWithoutPartial(t, repo, stopped, contract.FailureClassStalled)
					wantFreshJob(t, out, next.ID, stoppedWork, leakFile)
					return
				}
				equal(t, "stalled state", stopped.State, contract.StageRunStateFailed)
				equal(t, "stall class", optional(stopped.FailureClass), string(contract.FailureClassStalled))
				p := stopped.PartialOutput
				if p == nil || stopped.Output != nil {
					t.Fatalf("want only a partial after a stall, got partial %+v, output %+v", p, stopped.Output)
				}
				base := git(t, repo.Remote, "rev-parse", "refs/heads/main")
				commit := string(p.Commit)
				equal(t, "partial base", string(p.Base), base)
				equal(t, "partial ref", p.Ref, outRefOf(stopped.ID))
				equal(t, "kept commit", refIn(t, repo.Path, p.Ref), commit)
				equal(t, "partial paths", changedPaths(t, repo.Path, base, commit), stoppedWork)
				wantContinuedFromPartial(t, out, stopped, next, base, commit, stoppedWork)
				message := git(t, string(repo.Path), "log", "-1", "--format=%B", commit)
				for where, text := range map[string]string{"partial commit": message, "retry prompt": out.prompts[next.ID]} {
					if strings.Contains(text, "at a limit") || strings.Contains(text, "hit its limit") ||
						strings.Contains(text, "at its route's limit") {
						t.Errorf("%s misreported the stall as a quota limit", where)
					}
				}
				if next.Output == nil {
					t.Fatal("the retry recorded no output")
				}
				equal(t, "combined changes", changedPaths(t, repo.Path, base, string(next.Output.Commit)), "notes/change.txt\n"+stoppedWork)
			})
		})
	}
}
