package step8_test

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/config"
)

// K-53. The branch setting names one branch, including when it contains slashes.
func TestConfigRejectsMainBranchGlobs(t *testing.T) {
	dir := t.TempDir()
	workTypes := shipped.PreviewWorkTypesDir(t)
	tokenFile := filepath.Join(dir, "spare.token")
	must(t, os.WriteFile(tokenFile, []byte("CLAUDE_CODE_OAUTH_TOKEN=step8-fixture-token\n"), 0600))
	fixture := strings.NewReplacer(`"WORK_TYPES_DIR"`, fmt.Sprintf("%q", workTypes),
		`"SKILLS_DIR"`, fmt.Sprintf("%q", dir),
		`"TOKEN_FILE"`, fmt.Sprintf("%q", tokenFile)).
		Replace(string(read(t, "../step5/testdata/config.toml")))
	const main = `main_branch = "main"`
	want(t, strings.Count(fixture, main), 1)
	load := func(t *testing.T, branch string) error {
		t.Helper()
		path := filepath.Join(t.TempDir(), "config.toml")
		raw := strings.Replace(fixture, main, fmt.Sprintf("main_branch = %q", branch), 1)
		must(t, os.WriteFile(path, []byte(raw), 0600))
		_, err := config.Load(path)
		return err
	}
	must(t, load(t, "release/v1"))
	for _, branch := range []string{"release/*", "release/v?", "release/[12]"} {
		t.Run(branch, func(t *testing.T) {
			err := load(t, branch)
			if err == nil {
				t.Fatalf("config.Load accepted glob %q in main_branch", branch)
			}
			if message := err.Error(); !strings.Contains(message, "main_branch") || !strings.Contains(message, branch) {
				t.Errorf("config.Load rejected %q without naming main_branch and its value: %v", branch, err)
			}
		})
	}
}

// K-53. Fetching an upstream commit must preserve the clone's refs, even
// when the origin/main tracking ref points at a local branch.
func TestPrepareFetchesPrivatePinWithoutMovingCloneRefs(t *testing.T) {
	repo, stale := initPrepareRepo(t, repoTempRoot)
	clone := string(repo.Path)
	const localRef = "refs/heads/keep-local"
	gitPrepare(t, clone, "update-ref", localRef, stale)
	gitPrepare(t, clone, "symbolic-ref", originMainRef, localRef)
	locals := gitPrepare(t, clone, "for-each-ref", "--format=%(refname) %(objectname) %(symref)", "refs/heads")
	const freshRoot = "private-pin-tmp"
	const freshContents = "fetched into the run's private ref\n"
	must(t, os.WriteFile(filepath.Join(repo.Remote, "tracked.txt"), []byte(freshContents), 0600))
	must(t, os.WriteFile(filepath.Join(repo.Remote, repoContractName), []byte(repoDeclaration(repo.ID, freshRoot)), 0600))
	gitPrepare(t, repo.Remote, "commit", "-qam", "advance upstream after cloning")
	fresh := gitPrepare(t, repo.Remote, "rev-parse", "HEAD")
	trace := tracePrepareGit(t)
	synctest.Test(t, func(t *testing.T) {
		b := newLab(t, "none")
		defer b.close()
		b.cfg.Repos[0] = repo
		b.bootWithRepoCheckout()
		job := b.start(b.intakeWithRepos("fetch-private-pin", "research.repo", primaryRepo()), "execute")
		requireRepoLaunch(b, job)
		want(t, gitPrepare(t, clone, "symbolic-ref", originMainRef), localRef)
		if got := gitPrepare(t, clone, "rev-parse", originMainRef); got != stale {
			t.Errorf("fetch moved %s through %s from %s to %s", localRef, originMainRef, stale, got)
		}
		if got := gitPrepare(t, clone, "for-each-ref", "--format=%(refname) %(objectname) %(symref)", "refs/heads"); got != locals {
			t.Errorf("fetch changed local branches\nbefore:\n%s\nafter:\n%s", locals, got)
		}
		checkPrivateFetch(t, trace, clone, string(job.StageRunID))
		checkRepoWorktree(t, string(job.Paths.Workspace), repo, fresh)
		want(t, string(read(t, filepath.Join(string(job.Paths.Workspace), "tracked.txt"))), freshContents)
		checkRepoTempRoot(b, job, freshRoot)
		b.finish(job)
		b.terminal(job, "succeeded", "")
	})
}

// K-53. A symbolic destination must be refused before Git can follow it to a branch.
func TestPrepareRefusesSymbolicPin(t *testing.T) {
	repo, stale := initPrepareRepo(t, repoTempRoot)
	clone := string(repo.Path)
	advancePrepareOrigin(t, repo.Remote)
	const branch = "refs/heads/keep-local"
	gitPrepare(t, clone, "update-ref", branch, stale)
	synctest.Test(t, func(t *testing.T) {
		b := newLab(t, "none")
		defer b.close()
		b.cfg.Repos[0] = repo
		b.bootWithRepoCheckout()
		task := b.intakeWithRepos("symbolic-pin", "research.repo", primaryRepo())
		run := b.admitted(task, "execute")
		ref := "refs/faro/pin/" + string(run)
		gitPrepare(t, clone, "symbolic-ref", ref, branch)

		job := b.redispatch(run)
		b.until("symbolic pin refusal or launch", func() bool {
			return b.state(job) == "failed" || b.units.callCounts().starts != 0
		})
		if got := gitPrepare(t, clone, "rev-parse", branch); got != stale {
			t.Errorf("fetch followed symbolic pin %s and moved %s from %s to %s", ref, branch, stale, got)
		}
		want(t, gitPrepare(t, clone, "symbolic-ref", ref), branch)
		if b.units.callCounts().starts != 0 {
			t.Fatal("Prepare launched with a pre-existing symbolic pin")
		}
		b.terminal(job, "failed", "spawn_error")
		b.noPayload(job)
	})
}

// K-53. Local fetch settings must leave the clone's branches, its own tags and FETCH_HEAD alone;
// the fetch adds the origin's new tags and prunes none.
func TestPrepareFetchPreservesCloneRefsWithPruningEnabled(t *testing.T) {
	repo, stale := initPrepareRepo(t, repoTempRoot)
	clone := string(repo.Path)
	fresh := advancePrepareOrigin(t, repo.Remote)
	gitPrepare(t, clone, "tag", "local-only", stale)
	gitPrepare(t, clone, "tag", "shared", stale)
	gitPrepare(t, repo.Remote, "tag", "shared", stale)
	gitPrepare(t, repo.Remote, "tag", "upstream-only", fresh)
	gitPrepare(t, clone, "config", "fetch.prune", "true")
	gitPrepare(t, clone, "config", "fetch.pruneTags", "true")
	snapshot := func() string {
		return gitPrepare(t, clone, "for-each-ref", "--format=%(refname) %(objectname) %(symref)",
			"refs/heads", "refs/remotes")
	}
	tags := func() string {
		return gitPrepare(t, clone, "for-each-ref", "--format=%(refname) %(objectname)", "refs/tags")
	}
	wantTags := "refs/tags/local-only " + stale + "\nrefs/tags/shared " + stale + "\nrefs/tags/upstream-only " + fresh
	refs := snapshot()
	fetchHead := filepath.Join(clone, ".git", "FETCH_HEAD")
	before := stale + "\t\tbranch 'main' from " + repo.Remote + "\n"
	must(t, os.WriteFile(fetchHead, []byte(before), 0600))
	trace := tracePrepareGit(t)
	synctest.Test(t, func(t *testing.T) {
		b := newLab(t, "none")
		defer b.close()
		b.cfg.Repos[0] = repo
		b.bootWithRepoCheckout()
		job := b.start(b.intakeWithRepos("fetch-with-pruning", "research.repo", primaryRepo()), "execute")
		b.until("checkout and launch or Prepare failure", func() bool {
			return b.state(job) == "failed" || b.units.callCounts().starts != 0
		})
		if got := snapshot(); got != refs {
			t.Errorf("fetch changed clone refs with pruning configured\nbefore:\n%s\nafter:\n%s", refs, got)
		}
		if got := tags(); got != wantTags {
			t.Errorf("clone tags after the fetch with pruning configured\ngot:\n%s\nwant:\n%s", got, wantTags)
		}
		if got := string(read(t, fetchHead)); got != before {
			t.Errorf("fetch overwrote FETCH_HEAD: got %q, want %q", got, before)
		}
		// Require the overrides even on Git versions that already suppress
		// tag pruning for an explicit refspec.
		checkPrivateFetch(t, trace, clone, string(job.StageRunID), "--no-prune", "--no-prune-tags", "--no-write-fetch-head")
		requireRepoLaunch(b, job)
		checkRepoWorktree(t, string(job.Paths.Workspace), repo, fresh)
		want(t, gitPrepare(t, string(job.Paths.Workspace), "rev-parse", "refs/tags/upstream-only"), fresh)
		b.finish(job)
		b.terminal(job, "succeeded", "")
	})
}

// A tag the origin moved is never forced over the clone's: the read-only Prepare fails before any unit.
func TestPrepareRefusesATagTheOriginMoved(t *testing.T) {
	repo, stale := initPrepareRepo(t, repoTempRoot)
	clone := string(repo.Path)
	fresh := advancePrepareOrigin(t, repo.Remote)
	gitPrepare(t, clone, "tag", "moved-upstream", stale)
	gitPrepare(t, repo.Remote, "tag", "moved-upstream", fresh)
	synctest.Test(t, func(t *testing.T) {
		b := newLab(t, "none")
		defer b.close()
		b.cfg.Repos[0] = repo
		b.bootWithRepoCheckout()
		job := b.start(b.intakeWithRepos("moved-tag", "research.repo", primaryRepo()), "execute")
		b.until("moved tag refusal or launch", func() bool {
			return b.state(job) == "failed" || b.units.callCounts().starts != 0
		})
		if got := gitPrepare(t, clone, "rev-parse", "refs/tags/moved-upstream"); got != stale {
			t.Errorf("fetch moved the clone's tag moved-upstream from %s to %s", stale, got)
		}
		if b.units.callCounts().starts != 0 {
			t.Fatal("Prepare launched although the origin moved a tag the clone holds")
		}
		b.terminal(job, "failed", "spawn_error")
		b.noPayload(job)
	})
}

// K-53. The fetched pin must be gone as soon as Prepare succeeds or fails.
func TestPrepareRemovesPrivatePin(t *testing.T) {
	for _, mode := range []struct {
		name, tempRoot string
	}{
		{"success", repoTempRoot},
		{"invalid-contract", "../escape"},
	} {
		t.Run(mode.name, func(t *testing.T) {
			repo, pin := initPrepareRepo(t, mode.tempRoot)
			clone := string(repo.Path)
			trace := tracePrepareGit(t)
			synctest.Test(t, func(t *testing.T) {
				b := newLab(t, "none")
				defer b.close()
				b.cfg.Repos[0] = repo
				b.bootWithRepoCheckout()
				job := b.start(b.intakeWithRepos("remove-private-pin", "research.repo", primaryRepo()), "execute")
				if mode.name == "success" {
					requireRepoLaunch(b, job)
				} else {
					b.terminal(job, "failed", "protocol_error")
					b.noPayload(job)
				}
				checkRepoWorktree(t, string(job.Paths.Workspace), repo, pin)
				checkPrivateFetch(t, trace, clone, string(job.StageRunID))
				ref := "refs/faro/pin/" + string(job.StageRunID)
				if got := gitPrepare(t, clone, "for-each-ref", "--format=%(refname)", ref); got != "" {
					t.Errorf("Prepare left its fetched pin behind: %s", got)
				}
				if mode.name == "success" {
					b.finish(job)
					b.terminal(job, "succeeded", "")
				}
			})
		})
	}
}

func advancePrepareOrigin(t *testing.T, upstream string) string {
	t.Helper()
	must(t, os.WriteFile(filepath.Join(upstream, "tracked.txt"), []byte("new upstream contents\n"), 0600))
	gitPrepare(t, upstream, "commit", "-qam", "advance origin main")
	return gitPrepare(t, upstream, "rev-parse", "HEAD")
}

func checkPrivateFetch(t *testing.T, trace, clone, run string, flags ...string) {
	t.Helper()
	refspec := "refs/heads/main:refs/faro/pin/" + run
	var fetches []string
	for line := range strings.SplitSeq(string(read(t, trace)), "\n") {
		if call, ok := strings.CutPrefix(line, "call\t"+clone+"\t"); ok {
			if args := strings.Split(call, "\t"); slices.Contains(args, "fetch") {
				fetches = append(fetches, call)
				if !slices.Contains(args, refspec) && !slices.Contains(args, "+"+refspec) {
					t.Errorf("fetch did not target %s: %q", refspec, args)
				}
				for _, flag := range flags {
					if !slices.Contains(args, flag) {
						t.Errorf("private fetch omitted %s: %q", flag, args)
					}
				}
			}
		}
	}
	if len(fetches) != 1 {
		t.Errorf("Prepare ran %d fetches in the clone, want one: %q", len(fetches), fetches)
	}
}
