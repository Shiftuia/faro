package step8_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/acceptance/internal/skillstest"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/daemon"
	"github.com/Shiftuia/faro/engine"
	"github.com/Shiftuia/faro/worker"
)

// K-26. Prepare checks out origin/main and keeps the owner marker left by
// an earlier Prepare that was interrupted after claiming the workspace.
func TestPrepareChecksOutPinnedRepo(t *testing.T) {
	repo, pin := initPrepareRepo(t, repoTempRoot)
	synctest.Test(t, func(t *testing.T) {
		b := newLab(t, "none")
		defer b.close()
		b.cfg.Repos[0] = repo
		b.pin(shipped.WorkTypes(t))
		b.e = engine.New(b.db, b.cfg, skillstest.Pinned(string(revision)), time.Now, nil)
		task := b.intakeWithRepos("prepare-pinned-repo", "research.repo", primaryRepo())
		must(t, b.e.Schedule(t.Context()))
		run := b.admitted(task, "execute")
		j := *b.capacity(contract.Job{StageRunID: run}).Job
		work := string(j.Paths.Workspace)
		owner := filepath.Join(work, ".faro-owner")
		must(t, os.MkdirAll(work, 0700))
		must(t, os.WriteFile(owner, []byte(run), 0600))
		existing, err := os.Stat(owner)
		must(t, err)

		deps := worker.Dependencies{
			Systemd: b.units, Process: b.process, Now: time.Now, Build: contract.FaroBuild{Version: "v0.0.0-test", Commit: revision}, Executable: "faro",
			Runners: step8Runners(b.t),
			Instructions: func(context.Context, contract.Job) (string, error) {
				return roleText, nil
			},
		}
		b.units.execPayload = worker.New(deps).Exec
		b.run, b.halt = context.WithCancel(t.Context())
		b.background("production daemon", func(ctx context.Context) error {
			return daemon.Run(ctx, b.db, b.cfg, skillstest.Pinned(string(revision)), nil, deps)
		})
		b.until("repository checkout and launch", func() bool {
			return b.state(j) == "failed" || b.units.callCounts().starts > 0
		})
		want(t, b.units.callCounts().starts, 1)
		want(t, gitPrepare(t, work, "rev-parse", "HEAD"), pin)
		want(t, string(read(t, filepath.Join(work, "tracked.txt"))), repoMainContents)
		want(t, strings.TrimSpace(string(read(t, owner))), string(run))
		got, err := os.Stat(owner)
		must(t, err)
		want(t, os.SameFile(got, existing), true)
		want(t, string(read(t, filepath.Join(string(repo.Path), "tracked.txt"))), "local-only contents\n")
		b.finish(j)
		b.terminal(j, "succeeded", "")
	})
}
