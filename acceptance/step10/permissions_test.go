package step10_test

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/dispatch"
	"github.com/Shiftuia/faro/engine"
	"github.com/Shiftuia/faro/store"
	"github.com/Shiftuia/faro/worker"
)

// AC-5. A schema-valid completion cannot mask a detected checkout write.
func TestReadOnlyCheckoutMutationSettlesPermissionViolation(t *testing.T) {
	withAdapter(t, func(t *testing.T) {
		f := preparedRun(t)
		detail := runPreparedResearch(t, f, nil, nil, func(ctx context.Context, w *worker.Worker, job contract.Job) {
			probeMutation(t, ctx, f.fake, w, job, "visible-write")
		})
		checkPermissionFailure(t, detail)
	})
}

// Round 2 AC-5. Read-only evidence must cover the workspace as
// prepared, including trusted files installed during instruction loading.
func TestReadOnlyCheckoutIntegrity(t *testing.T) {
	withAdapter(t, func(t *testing.T) {
		gitPath, repo := integrityRepo(t)
		for _, mode := range []string{"same-size-mtime", "symlink-target", "owner", "root-mode",
			"root-removed", "missing-baseline", "trusted-skills"} {
			t.Run(mode, func(t *testing.T) {
				f := preparedRun(t)
				must(t, os.Symlink(gitPath, filepath.Join(f.fake.root, "git")))
				var instructions worker.Instructions
				if mode == "trusted-skills" {
					instructions = func(_ context.Context, job contract.Job) (string, error) {
						err := os.WriteFile(filepath.Join(string(job.Paths.Workspace), "role-skill.md"), []byte("Pinned role skill"), 0600)
						return "Fixture role", err
					}
				}
				detail := runPreparedResearch(t, f, &repo, instructions, func(ctx context.Context, w *worker.Worker, job contract.Job) {
					probeMutation(t, ctx, f.fake, w, job, mode)
				})
				if mode == "trusted-skills" {
					if len(detail.StageRuns) == 0 {
						t.Fatal("read-only stage has no recorded run")
					}
					if run := detail.StageRuns[0]; run.State != contract.StageRunStateSucceeded || run.Result == nil {
						t.Fatalf("trusted files present before launch must be part of the baseline, state=%s class=%s", run.State, optional(run.FailureClass))
					}
					return
				}
				checkPermissionFailure(t, detail)
			})
		}
	})
}

func runPreparedResearch(t *testing.T, f runFixture, repo *contract.ConfigReposElem, instructions worker.Instructions,
	payload func(context.Context, *worker.Worker, contract.Job)) contract.TaskDetail {
	t.Helper()
	ctx := withTimeout(t)
	db := migratedResearchDB(t)
	cfg := example[contract.Config](t, "config.example")
	configureRunRoots(&cfg, f)
	local := broker.NewNone()
	rev := contract.GitSHA(strings.Repeat("a", 40))
	task := example[contract.TaskSpec](t, "task-spec.research")
	task.Repos = []contract.TaskRepo{}
	if repo != nil {
		cfg.Repos = []contract.ConfigReposElem{*repo}
		task.Repos = []contract.TaskRepo{{Kind: contract.RepoKindPrimary, RepoID: repo.ID}}
	}
	writer := engine.NewWithBroker(db, cfg, rev, fixtureClock, nil, local)
	applyResearch(t, writer, shipped.WorkType(t, "research"))
	reply, err := writer.CreateTask(ctx, contract.Actor{Kind: "human", ID: "reviewer"}, task, contract.SHA256(strings.Repeat("b", 64)))
	must(t, err)
	must(t, writer.Schedule(ctx))
	if instructions == nil {
		instructions = func(context.Context, contract.Job) (string, error) {
			return "Fixture role", nil
		}
	}
	units := &quietUnit{}
	w := containerWorker(f.settings, worker.Dependencies{
		State: writer, Systemd: units, Launcher: local.(broker.Launcher), Process: forbiddenHostProcess{},
		Now: fixtureClock, Revision: rev, Executable: "/fixture/faro", Instructions: instructions, Checkout: pinnedCheckout,
		Repos: shipped.Remotes(cfg),
	})
	units.start = func(ctx context.Context, spec worker.UnitSpec) {
		dir := spec.Launch.Argv[len(spec.Launch.Argv)-1]
		var job contract.Job
		must(t, json.Unmarshal(read(t, filepath.Join(dir, "job.json")), &job))
		payload(ctx, w, job)
	}
	stamp, err := store.CanonicalTS(fixtureClock().Format(time.RFC3339Nano))
	must(t, err)
	must(t, dispatch.Once(ctx, db, stamp, 20, writer.ClaimCommandAttempt, func(cmd contract.CommandRecord, attempt int64) error {
		if cmd.Kind != contract.CommandKindStartJob {
			return nil
		}
		if err := writer.ReconcileCapacity(ctx); err != nil {
			return err
		}
		return w.Handle(ctx, cmd, attempt)
	}))
	detail, found, err := engine.TaskDetail(ctx, db, cfg, contract.Timestamp(stamp), reply.TaskID)
	must(t, err)
	if !found {
		t.Fatal("prepared research task is missing")
	}
	return detail
}

func integrityRepo(t *testing.T) (string, contract.ConfigReposElem) {
	t.Helper()
	binary, err := exec.LookPath("git")
	must(t, err)
	root := shortDir(t)
	git(t, root, "init", "-b", "main", "--object-format=sha1", "origin")
	source := filepath.Join(root, "origin")
	must(t, os.WriteFile(filepath.Join(source, "trusted.txt"), []byte("pinned contents"), 0600))
	must(t, os.Symlink("trusted.txt", filepath.Join(source, "link")))
	git(t, source, "add", "trusted.txt", "link")
	git(t, source, "commit", "-qm", "fixture pin")
	git(t, root, "clone", source, "clone")
	return binary, contract.ConfigReposElem{ID: "fixture", MainBranch: "main", Remote: source, Path: contract.AbsPath(filepath.Join(root, "clone"))}
}

func configureRunRoots(cfg *contract.Config, f runFixture) {
	root := filepath.Dir(string(f.job.Paths.TempRoot))
	cfg.Server.RunRoot = contract.AbsPath(filepath.Join(root, "runs"))
	cfg.Server.WorkspaceRoot = contract.AbsPath(filepath.Join(root, "workspaces"))
	cfg.Server.TempRoot = f.job.Paths.TempRoot
	cfg.Routing.Accounts[0].TokenFile = f.job.Spec.Agent.TokenFile
	cfg.Broker, cfg.Hostres = contract.ConfigBrokerNone, nil
	// The launched image is the configured row the stage names, so the container checks see the fixture's.
	cfg.Images = contract.ConfigImages{"agent": {Ref: image}}
}

func checkPermissionFailure(t *testing.T, detail contract.TaskDetail) {
	t.Helper()
	if len(detail.StageRuns) == 0 {
		t.Fatal("read-only stage has no recorded run")
	}
	run := detail.StageRuns[0]
	if run.State != contract.StageRunStateFailed || run.Result != nil || run.FailureClass == nil ||
		*run.FailureClass != contract.FailureClassPermissionViolation {
		t.Fatalf("expected failed(permission_violation) with no result, state=%s class=%s", run.State, optional(run.FailureClass))
	}
	if len(detail.StageRuns) != 1 {
		t.Errorf("permission violation admitted a successor or retry: %d runs", len(detail.StageRuns))
	}
	if len(detail.Gates) != 1 || detail.Gates[0].Kind != contract.GateKindFailure {
		t.Fatalf("permission violation should open a failure gate, gates=%+v", detail.Gates)
	}
}

func probeMutation(t *testing.T, ctx context.Context, f fakePodman, w *worker.Worker, job contract.Job, mode string) {
	t.Helper()
	f.put(t, "running", runName(job.StageRunID))
	f.put(t, "turn-false", string(agentTurn(t, job, true)))
	if mode == "missing-baseline" {
		must(t, os.Remove(filepath.Join(string(job.Paths.RunDir), "workspace-snapshot.json")))
	}
	// The fake bypasses the mount to model a violation after Prepare.
	writeJSON(t, filepath.Join(f.root, "mutation"), workspaceMutation{
		Kind: mode, Workspace: string(job.Paths.Workspace),
	})
	if err := w.Exec(ctx, string(job.Paths.RunDir)); err != nil {
		t.Logf("payload returned %v", err)
	}
	if mode != "missing-baseline" {
		// The outcome is only evidence if the fake reached the mutation point.
		read(t, filepath.Join(f.root, "mutation-applied"))
	}
}

type workspaceMutation struct {
	Kind, Workspace string
}

func fakeMutate(root string) error {
	raw, err := os.ReadFile(filepath.Join(root, "mutation"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var change workspaceMutation
	if err := json.Unmarshal(raw, &change); err != nil {
		return err
	}
	target := filepath.Join(change.Workspace, "trusted.txt")
	switch change.Kind {
	case "visible-write":
		return os.WriteFile(target, []byte("changed"), 0600)
	case "same-size-mtime":
		before, err := os.Stat(target)
		if err != nil {
			return err
		}
		if err := os.WriteFile(target, []byte("edited content!"), before.Mode().Perm()); err != nil {
			return err
		}
		return os.Chtimes(target, before.ModTime(), before.ModTime())
	case "symlink-target":
		link := filepath.Join(change.Workspace, "link")
		before, err := os.Lstat(link)
		if err != nil {
			return err
		}
		if err := os.Remove(link); err != nil {
			return err
		}
		if err := os.Symlink("edited!.txt", link); err != nil {
			return err
		}
		stamp := unix.NsecToTimespec(before.ModTime().UnixNano())
		return unix.UtimesNanoAt(unix.AT_FDCWD, link, []unix.Timespec{stamp, stamp}, unix.AT_SYMLINK_NOFOLLOW)
	case "owner":
		return os.WriteFile(filepath.Join(change.Workspace, ".faro-owner"), []byte("tampered"), 0600)
	case "root-mode":
		return os.Chmod(change.Workspace, 0750)
	case "root-removed":
		return os.RemoveAll(change.Workspace)
	default:
		return nil
	}
}

type quietUnit struct {
	worker.Systemd
	start func(context.Context, worker.UnitSpec)
}

func (u *quietUnit) StartTransientUnit(ctx context.Context, spec worker.UnitSpec) error {
	u.start(ctx, spec)
	return nil
}

func (*quietUnit) ListJobs(context.Context) ([]worker.UnitJob, error) { return nil, nil }

func (*quietUnit) GetUnit(context.Context, string) (worker.Unit, error) {
	return worker.Unit{State: worker.UnitInactive}, nil
}
