package step8_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// AC-6. A run must not follow directory links during Prepare, even
// when the link leads to a writable directory with otherwise valid contents.
func TestPrepareRefusesSymlinkedDirectories(t *testing.T) {
	for _, name := range []string{"run", "runs-parent", "workspace", "workspace-parent", "temp-root"} {
		t.Run(name, func(t *testing.T) {
			scenario(t, "none", func(b *lab) {
				t := b.t
				run := b.admitted(b.intake("prepare-linked-"+name), "execute")
				j := *b.capacity(contract.Job{StageRunID: run}).Job
				path := string(j.Paths.RunDir)
				switch name {
				case "runs-parent":
					path = filepath.Dir(path)
				case "workspace":
					path = string(j.Paths.Workspace)
				case "workspace-parent":
					path = filepath.Dir(string(j.Paths.Workspace))
				case "temp-root":
					path = string(j.Paths.TempRoot)
					must(t, os.Remove(path))
				}
				target := t.TempDir()
				must(t, os.Chmod(target, 0750))
				sentinel := filepath.Join(target, "keep")
				must(t, os.WriteFile(sentinel, []byte("foreign directory"), 0600))
				must(t, os.MkdirAll(filepath.Dir(path), 0700))
				must(t, os.Symlink(target, path))

				b.redispatch(run)
				b.until("prepare refusal or unexpected start", func() bool {
					return b.state(j) == "failed" || b.units.callCounts().starts > 0
				})
				want(t, b.units.callCounts().starts, 0)
				b.terminal(j, "failed", "spawn_error")
				want(t, b.countEvent(j, "stage_run.started"), 0)
				got, err := os.Readlink(path)
				must(t, err)
				want(t, got, target)
				info, err := os.Stat(target)
				must(t, err)
				want(t, info.Mode().Perm(), os.FileMode(0750))
				entries, err := os.ReadDir(target)
				must(t, err)
				want(t, len(entries), 1)
				want(t, string(read(t, sentinel)), "foreign directory")
			})
		})
	}
}

// AC-6. A daemon can die after creating a workspace and before publishing
// job.json. Its workspace must already be attributable to that run.
func TestPrepareClaimsWorkspaceBeforeJobPublication(t *testing.T) {
	scenario(t, "none", func(b *lab) {
		t := b.t
		entered := make(chan struct{}, 1)
		b.instructions = func(ctx context.Context, _ contract.Job) (string, string, error) {
			entered <- struct{}{}
			<-ctx.Done()
			return "", "", ctx.Err()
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
		b.started(j, true, true, 2)
		want(t, strings.TrimSpace(string(read(t, owner))), string(j.StageRunID))
		b.finish(j)
		b.terminal(j, "succeeded", "")
		want(t, b.process.count(), 1)
	})
}
