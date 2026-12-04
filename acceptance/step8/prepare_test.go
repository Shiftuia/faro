package step8_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/Shiftuia/faro/config"
	"github.com/Shiftuia/faro/contract"
)

// Roots configured through links are resolved once, as faro serve does at load,
// and a run then works entirely under the link targets.
func TestRunUnderSymlinkedRootsUsesTheResolvedPaths(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := newLab(t, "none")
		defer b.close()
		linkTo := func(parent string) (link, target string) {
			link, target = filepath.Join(parent, "l"), filepath.Join(parent, "r")
			must(t, os.Mkdir(target, 0o700))
			must(t, os.Symlink(target, link))
			return link, target
		}
		runLink, runTarget := linkTo(string(b.cfg.Server.RunRoot))
		tempLink, tempTarget := linkTo(string(b.cfg.Server.TempRoot))
		b.cfg.Server.RunRoot = contract.AbsPath(filepath.Join(runLink, "runs"))
		b.cfg.Server.WorkspaceRoot = contract.AbsPath(filepath.Join(runLink, "workspaces"))
		b.cfg.Server.TempRoot = contract.AbsPath(tempLink)
		resolved, err := config.ResolveRoots(b.cfg)
		must(t, err)
		want(t, string(resolved.Server.RunRoot), filepath.Join(runTarget, "runs"))
		want(t, string(resolved.Server.WorkspaceRoot), filepath.Join(runTarget, "workspaces"))
		want(t, string(resolved.Server.TempRoot), tempTarget)
		b.cfg = resolved
		b.boot()

		j := b.start(b.intake("symlinked-roots"), "execute")
		s := b.started(j, false, true, 1)
		for path, root := range map[string]string{
			string(j.Paths.RunDir):    filepath.Join(runTarget, "runs"),
			string(j.Paths.Workspace): filepath.Join(runTarget, "workspaces"),
			string(*s.TempDir):        tempTarget,
		} {
			if !strings.HasPrefix(path, root+string(filepath.Separator)) {
				t.Errorf("%s is not under the resolved root %s", path, root)
			}
		}
		read(t, b.file(j, "job.json"))
		b.finish(j)
		b.terminal(j, "succeeded", "")
		b.hasResult(j)
	})
}

// A temp root that refuses a new directory ends the run before any unit, and
// nothing stands in for the temp dir inside the run directory.
func TestPrepareFailsWhenItCannotMakeTheTempDir(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores the temp root's mode")
	}
	scenario(t, "none", func(b *lab) {
		t := b.t
		root := string(b.cfg.Server.TempRoot)
		must(t, os.Chmod(root, 0o500))
		t.Cleanup(func() { _ = os.Chmod(root, 0o700) })

		j := b.start(b.intake("temp-dir-refused"), "execute")
		b.terminal(j, "failed", "spawn_error")
		want(t, b.units.callCounts().starts, 0)
		want(t, b.countEvent(j, "stage_run.started"), 0)
		b.noPayload(j)
		_, err := os.Lstat(b.file(j, "tmp"))
		want(t, errors.Is(err, os.ErrNotExist), true)
		entries, err := os.ReadDir(root)
		must(t, err)
		want(t, len(entries), 0)
	})
}

// A daemon can die after creating a workspace and before publishing
// job.json. Its workspace must already be attributable to that run.
func TestPrepareClaimsWorkspaceBeforeJobPublication(t *testing.T) {
	scenario(t, "none", func(b *lab) {
		t := b.t
		entered := make(chan struct{}, 1)
		b.instructions = func(ctx context.Context, _ contract.Job) (string, error) {
			entered <- struct{}{}
			<-ctx.Done()
			return "", ctx.Err()
		}
		j := b.start(b.intake("crash-during-prepare"), "execute")
		b.until("instructions requested with workspace prepared", func() bool { return len(entered) == 1 })
		_, err := os.Stat(b.file(j, "job.json"))
		want(t, errors.Is(err, os.ErrNotExist), true)
		want(t, b.units.callCounts().starts, 0)
		b.shutdown()

		owner := filepath.Join(string(j.Paths.Workspace), ".faro-owner")
		want(t, strings.TrimSpace(string(read(t, owner))), string(j.StageRunID))
		info, err := os.Lstat(owner)
		must(t, err)
		want(t, info.Mode().IsRegular(), true)
		want(t, info.Mode().Perm(), os.FileMode(0600))

		b.instructions = nil
		b.boot()
		b.redispatch(j.StageRunID)
		b.terminal(j, "failed", "lost")
		want(t, scalar[string](t, b.peer, `SELECT json_extract(payload_json,'$.failure.error_code')
FROM events WHERE stage_run_id=? AND kind='stage_run.ended'`, j.StageRunID), "daemon_restart")
		want(t, b.countEvent(j, "stage_run.unit_quiesced"), 1)
		want(t, b.units.callCounts().starts, 0)
		want(t, b.process.count(), 0)
		want(t, strings.TrimSpace(string(read(t, owner))), string(j.StageRunID))
		b.retry(j, "")

		retry := b.start(j.TaskID, string(j.Stage))
		want(t, retry.Attempt, 2)
		if retry.Paths.Workspace == j.Paths.Workspace {
			t.Fatal("retry reused the interrupted workspace")
		}
		b.started(retry, false, true, 1)
		b.finish(retry)
		b.terminal(retry, "succeeded", "")
		want(t, b.process.count(), 1)
	})
}
