package step10_test

// Faro's repo clone (the mirror every checkout is cloned from) takes the origin's tags on each Prepare fetch: a tag
// created on the origin after the mirror was cloned reaches the next run's checkout, and a tag the origin moved is a
// refusal naming it, never a silent overwrite of the mirror's tag.

import (
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// mirrorTag is a tag the origin gains after Faro cloned its mirror, as a repo contract's preserved_ids ref names one.
const mirrorTag = "docs-pre-openspec"

// tagOffMain makes an annotated mirrorTag on origin at a commit no branch reaches, so only the tag brings it, and
// returns that commit.
func tagOffMain(t *testing.T, origin string) string {
	t.Helper()
	git(t, origin, "switch", "-q", "-c", "pre-openspec")
	commitFiles(t, origin, map[string]string{"docs/legacy.md": "before openspec\n"}, "pre-openspec docs")
	commit := git(t, origin, "rev-parse", "HEAD")
	git(t, origin, "tag", "-a", "-m", "docs before openspec", mirrorTag, commit)
	git(t, origin, "switch", "-q", "main")
	git(t, origin, "branch", "-q", "-D", "pre-openspec")
	return commit
}

func TestRwCheckoutSeesATagPushedToTheOriginAfterTheMirrorWasCloned(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		gitPath := lookGit(t)
		repo := devRepo(t, map[string]string{"faro-contract.toml": devContract(devTable("build", "[]", "1024"))}, nil)
		clone := string(repo.Path)

		var firstTags string
		first := preparedRun(t)
		withGit(t, first, gitPath)
		out := runDev(t, first, devRun{repo: repo, memMiB: 4096, edit: func(t *testing.T, ws string) {
			firstTags = git(t, ws, "tag", "--list")
			addNote(t, ws)
		}})
		succeededOnce(t, out.detail)
		equal(t, "tags in the checkout before the origin made one", firstTags, "")

		tagged := tagOffMain(t, repo.Remote)
		var seen string
		next := preparedRun(t)
		withGit(t, next, gitPath)
		out = runDev(t, next, devRun{repo: repo, memMiB: 4096, edit: func(t *testing.T, ws string) {
			seen = git(t, ws, "rev-parse", "--verify", "refs/tags/"+mirrorTag+"^{commit}")
			addNote(t, ws)
		}})
		succeededOnce(t, out.detail)
		equal(t, "the next run's checkout resolves "+mirrorTag+" to", seen, tagged)
		equal(t, "the mirror's "+mirrorTag, git(t, clone, "rev-parse", "--verify", "refs/tags/"+mirrorTag),
			git(t, repo.Remote, "rev-parse", "--verify", "refs/tags/"+mirrorTag))
	})
}

func TestRwPrepareRefusesATagTheOriginMovedNamingIt(t *testing.T) {
	withAdapter(t, func(t *testing.T) {
		gitPath := lookGit(t)
		repo := devRepo(t, map[string]string{"faro-contract.toml": devContract(devTable("build", "[]", "1024"))}, nil)
		clone := string(repo.Path)
		tagOffMain(t, repo.Remote)
		// The mirror holds the tag as the origin first made it.
		git(t, clone, "fetch", "-q", "origin", "refs/tags/"+mirrorTag+":refs/tags/"+mirrorTag)
		held := git(t, clone, "rev-parse", "--verify", "refs/tags/"+mirrorTag)

		commitFiles(t, repo.Remote, map[string]string{"docs/later.md": "after the tag moved\n"}, "later main")
		git(t, repo.Remote, "tag", "-f", "-a", "-m", "moved", mirrorTag, "HEAD")

		f := preparedRun(t)
		withGit(t, f, gitPath)
		warnings := captureWarnings(t)
		runs := runDev(t, f, devRun{repo: repo, memMiB: 4096}).detail.StageRuns
		// spawn_error is retryable, so a second run may wait behind the refused one.
		if len(runs) == 0 || runs[0].State != contract.StageRunStateFailed || runs[0].FailureClass == nil ||
			*runs[0].FailureClass != contract.FailureClassSpawnError {
			t.Fatalf("runs %q, want the first run failed(spawn_error)", ended(runs))
		}
		if sawPodmanVerb(f.fake.calls(t), "create", "run", "start", "exec") {
			t.Error("a run refused at its fetch reached a container command")
		}
		warnedAbout(t, warnings, mirrorTag)
		equal(t, "the mirror's "+mirrorTag+" after the refused fetch",
			git(t, clone, "rev-parse", "--verify", "refs/tags/"+mirrorTag), held)
	})
}
