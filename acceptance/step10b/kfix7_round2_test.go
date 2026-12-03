package step10b_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/roles"
	"github.com/Shiftuia/faro/worker"
)

// InstallSkills must clean dest before checking whether the workspace root is a
// symlink: on POSIX, os.Lstat on a path with a trailing slash follows the link.
// INV-3
func TestKfix7Round2InstallSkillsCleansTrailingSlash(t *testing.T) {
	repo, pin, oneSkill := buildFlatSkillRepo(t)

	t.Run("workspace-root-symlink-trailing-slash", func(t *testing.T) {
		for _, suffix := range []string{"/", "//"} {
			root := t.TempDir()
			outside := filepath.Join(root, "outside")
			kfix7Must(t, os.MkdirAll(outside, 0o700))
			wsLink := filepath.Join(root, "ws-link")
			kfix7Must(t, os.Symlink(outside, wsLink))

			if err := roles.InstallSkills(t.Context(), repo, pin, oneSkill, wsLink+suffix); err == nil {
				t.Errorf("InstallSkills followed symlinked workspace root with trailing slash %q", wsLink+suffix)
			}
			assertDirEmpty(t, outside)
		}
	})

	t.Run("real-cli-dir-trailing-slash", func(t *testing.T) {
		cliDir := filepath.Join(t.TempDir(), "cli")
		kfix7Must(t, os.MkdirAll(cliDir, 0o700))
		if err := roles.InstallSkills(t.Context(), repo, pin, oneSkill, cliDir+"/"); err != nil {
			t.Fatalf("InstallSkills refused real CLI dir with trailing slash: %v", err)
		}
		got, err := os.ReadFile(filepath.Join(cliDir, "skills", "flat-skill", "SKILL.md"))
		if err != nil {
			t.Fatalf("missing installed skill under real CLI dir: %v", err)
		}
		if string(got) != kfix7SkillBody("flat-skill", "pinned") {
			t.Errorf("installed skill body = %q, want pinned body", string(got))
		}
	})
}

// A clean cancellation during setup or container teardown must never stamp a
// bogus spawn_error into exit.json; a failed close must still surface from Exec.
// INV-3
func TestKfix7Round2WorkerExecCancelDuringSetup(t *testing.T) {
	checkNoTypedFailure := func(t *testing.T, runDir string) {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(runDir, "exit.json"))
		if errors.Is(err, os.ErrNotExist) {
			return
		}
		kfix7Must(t, err)
		var exit struct {
			Interrupted bool                                       `json:"interrupted"`
			Failure     *contract.EventPayloadStageRunEndedFailure `json:"failure"`
			Invocations []contract.Invocation                      `json:"invocations"`
		}
		kfix7Must(t, json.Unmarshal(raw, &exit))
		if exit.Failure != nil {
			t.Errorf("exit.json stamped typed failure %+v on setup cancellation (want nil)", exit.Failure)
		}
		if !exit.Interrupted {
			t.Errorf("exit.json on setup cancellation has interrupted=false, want true")
		}
		if len(exit.Invocations) != 0 {
			t.Errorf("exit.json on setup cancellation recorded %d invocations, want 0", len(exit.Invocations))
		}
	}

	t.Run("teardown-confirmed", func(t *testing.T) {
		dir := t.TempDir()
		job := kfix7AgentJob(t, dir)
		job.Spec.Agent.Permissions = []contract.Permission{}
		runDir := string(job.Paths.RunDir)
		kfix7Write(t, filepath.Join(runDir, "job.json"), mustJSON(t, job))
		kfix7Write(t, filepath.Join(runDir, "prompt.md"), []byte("prompt\n"))

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		rt := &fakeAgentRuntime{
			run: func(rctx context.Context, _ worker.Invocation) (worker.InvocationResult, error) {
				cancel()
				return worker.InvocationResult{}, rctx.Err()
			},
		}
		w := worker.New(worker.Dependencies{
			Process:      fakeProcess{},
			AgentRuntime: rt,
			Runners:      kfix7Runners(),
			Now:          func() time.Time { return time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC) },
		})
		_ = w.Exec(ctx, runDir)
		checkNoTypedFailure(t, runDir)
	})

	t.Run("teardown-failed", func(t *testing.T) {
		dir := t.TempDir()
		job := kfix7AgentJob(t, dir)
		job.Spec.Agent.Permissions = []contract.Permission{}
		runDir := string(job.Paths.RunDir)
		kfix7Write(t, filepath.Join(runDir, "job.json"), mustJSON(t, job))
		kfix7Write(t, filepath.Join(runDir, "prompt.md"), []byte("prompt\n"))

		errClose := errors.New("remove container failed after setup cancel")
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		rt := &fakeAgentRuntime{
			run: func(rctx context.Context, _ worker.Invocation) (worker.InvocationResult, error) {
				cancel()
				return worker.InvocationResult{}, rctx.Err()
			},
			closeFn: func(context.Context, contract.Job) error { return errClose },
		}
		w := worker.New(worker.Dependencies{
			Process:      fakeProcess{},
			AgentRuntime: rt,
			Runners:      kfix7Runners(),
			Now:          func() time.Time { return time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC) },
		})
		err := w.Exec(ctx, runDir)
		if !errors.Is(err, errClose) {
			t.Errorf("Exec did not surface teardown close error: got %v, want errors.Is(_, %v)", err, errClose)
		}
		checkNoTypedFailure(t, runDir)
	})
}
