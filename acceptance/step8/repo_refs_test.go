package step8_test

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/Shiftuia/faro/config"
)

// K-53. The branch setting names one branch, including when it contains slashes.
func TestConfigRejectsMainBranchGlobs(t *testing.T) {
	dir := t.TempDir()
	workTypes, err := filepath.Abs("../../config/work-types")
	must(t, err)
	fixture := strings.NewReplacer(`"WORK_TYPES_DIR"`, fmt.Sprintf("%q", workTypes),
		`"SKILLS_DIR"`, fmt.Sprintf("%q", dir)).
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

func checkPrivateFetch(t *testing.T, trace, clone, run string) {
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
			}
		}
	}
	if len(fetches) != 1 {
		t.Errorf("Prepare ran %d fetches in the clone, want one: %q", len(fetches), fetches)
	}
}
