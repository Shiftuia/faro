package step10_test

// Host mounts per toolchain image (task 4160): an [images.<key>] row's mounts reach every dev container on that
// image, rw-main agent and check, read-only at their fixed targets, each env set to its target; a row's shm_mib
// gives those containers a writable, bounded /dev/shm and its scratch = disk puts /scratch on a fresh per-run host
// directory instead of the tmpfs. A mount source missing on the host fails the run before its container. Rows
// declaring none keep today's argv (gitread_test.go and threads_test.go pin that).
//
// `image_mounts_test.go` (task 4160, host mounts per image) gives the `build` row, then a check stage's own `video`
// row, `mounts` (`contract.HostMount`: a models dir at `/opt/video-models` with `ENGINE_MODELS_DIR`, a sibling
// checkout at its own path with no `env`), then `shm_mib = 64` and `scratch = "disk"`: the job's `dev.toolchains`
// carries them, the launch mounts each read-only after the token and cache and sets each `env` to its target,
// `dev.launch.shm_mib` adds `--tmpfs /dev/shm:size=64m,mode=1777` and `dev.launch.scratch_dir` (empty, 0700, outside
// the workspace, gone after the run) is mounted `:rw` at `/scratch` in place of the tmpfs; every other argument stays
// today's. A source missing when the run prepares ends it `failed(toolchain_missing)` before any container, the
// `worker_prepare_failed` warning naming the source.

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// videoImage is the video toolchain row's own digest-pinned ref.
const videoImage = "localhost/faro-toolchain-video@sha256:cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"

// modelsTarget and modelsEnv are where the video row mounts the engine models dir and the variable naming it.
const (
	modelsTarget = "/opt/video-models"
	modelsEnv    = "ENGINE_MODELS_DIR"
)

// videoMounts are two host directories made for the test: the models dir, mounted at modelsTarget with modelsEnv,
// and a sibling checkout mounted at its own host path with no variable.
func videoMounts(t *testing.T) (models, sibling string, mounts []contract.HostMount) {
	t.Helper()
	root := shortDir(t)
	models, sibling = filepath.Join(root, "models"), filepath.Join(root, "shuffler")
	must(t, os.MkdirAll(models, 0o700))
	must(t, os.MkdirAll(sibling, 0o700))
	return models, sibling, []contract.HostMount{
		{Source: contract.AbsPath(models), Target: modelsTarget, Env: new(modelsEnv)},
		{Source: contract.AbsPath(sibling), Target: contract.AbsPath(sibling)},
	}
}

// onRow is a config edit giving row key the extra facts: the build row keeps its ref and is the repo toolchain,
// any other key gets videoImage as its ref.
func onRow(key contract.Key, edit func(row *contract.ImageRow)) func(cfg *contract.Config) {
	return func(cfg *contract.Config) {
		row, ok := cfg.Images[string(key)]
		if !ok {
			row = contract.ImageRow{Ref: videoImage}
		}
		edit(&row)
		cfg.Images[string(key)] = row
	}
}

// rowCases are the two ways a dev container lands on a row: the repo toolchain both runs use, and a check stage's
// own image row, with the implement run on the plain build row.
var rowCases = []struct {
	name       string
	key        contract.Key
	checkImage contract.Key
}{{"repo toolchain", "build", ""}, {"check image", "video", "video"}}

// The row's mounts reach both dev containers on it, read-only and in order, with ENGINE_MODELS_DIR set to its
// target and nothing set for the mount that declares no variable: each job's dev.toolchains carries the row's
// mounts as declared, its launch mounts them read-only after nothing else, and each create is today's plus exactly
// that launch, the check's exec unchanged. A run on a row without mounts gets none.
func TestDevContainersOnAnImageWithMountsGetThemReadOnly(t *testing.T) {
	t.Parallel()
	for _, c := range rowCases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			withAdapter(t, func(t *testing.T) {
				models, sibling, mounts := videoMounts(t)
				f, repo := checkFixture(t, "")
				out := runCheckFlow(t, f, checkFlow{repo: repo, checkImage: c.checkImage,
					config: onRow(c.key, func(row *contract.ImageRow) { row.Mounts = slices.Clone(mounts) })})
				checkVerdict(t, stageRun(t, out.detail, "check"), contract.CheckStatusPassed)
				wantMounts := []contract.DevLaunchMountsElem{
					{Source: contract.AbsPath(models), Target: modelsTarget, ReadOnly: true},
					{Source: contract.AbsPath(sibling), Target: contract.AbsPath(sibling), ReadOnly: true},
				}
				for _, job := range []*contract.Job{out.implement, out.check} {
					key := string(*job.Dev.Toolchain)
					launch := launchOf(t, job)
					if key != string(c.key) {
						if len(launch.Mounts) != 0 {
							t.Errorf("%s job on row %s launch mounts %+v, want none", job.Stage, key, launch.Mounts)
						}
						continue
					}
					facts, ok := job.Dev.Toolchains[key]
					if !ok || !slices.EqualFunc(facts.Mounts, mounts, sameHostMount) {
						t.Errorf("%s job toolchains %+v, want %s with the row's mounts %+v", job.Stage, job.Dev.Toolchains, key, mounts)
					}
					if !slices.Equal(launch.Mounts, wantMounts) {
						t.Errorf("%s launch mounts\n got %+v\nwant %+v", job.Stage, launch.Mounts, wantMounts)
					}
					want := genericThreadVars(fixtureCPUTokens)
					want[modelsEnv] = modelsTarget
					if got := launchVars(t, launch); !maps.Equal(got, want) {
						t.Errorf("%s launch variables\n got %v\nwant %v", job.Stage, got, want)
					}
				}
				implement, check := stageRun(t, out.detail, "implement"), stageRun(t, out.detail, "check")
				create, _ := checkContainer(t, f, implement.ID)
				requireArgv(t, "implement create", create,
					withLaunch(todayAgentCreate(runName(implement.ID), *out.implement), launchOf(t, out.implement)))
				create, execs := checkContainer(t, f, check.ID)
				requireArgv(t, "check create", create, withLaunch(checkBase(check.ID, *out.check), launchOf(t, out.check)))
				if len(execs) != 1 {
					t.Fatalf("check execs %q, want one", execs)
				}
				requireArgv(t, "check exec", execs[0], todayCheckExec(runName(check.ID), *out.check))
			})
		})
	}
}

// A mount source that is no directory on the host when the run prepares, though config loaded with it, fails that
// run failed(toolchain_missing) before any container of it, behind a failure gate, with the worker's warning naming
// the source; podman never gets the chance to create it. With the check image's row at fault the implement run
// before it is unaffected.
func TestAMissingMountSourceFailsTheRunBeforeItsContainer(t *testing.T) {
	for _, c := range rowCases {
		t.Run(c.name, func(t *testing.T) {
			withAdapter(t, func(t *testing.T) {
				models, _, mounts := videoMounts(t)
				must(t, os.Remove(models))
				logs := captureWarnings(t)
				f, repo := checkFixture(t, "")
				out := runCheckFlow(t, f, checkFlow{repo: repo, checkImage: c.checkImage,
					config: onRow(c.key, func(row *contract.ImageRow) { row.Mounts = slices.Clone(mounts) })})
				failing := "implement"
				if c.checkImage != "" {
					failing = "check"
					implement := stageRun(t, out.detail, "implement")
					if implement.State != contract.StageRunStateSucceeded || implement.Output == nil {
						t.Errorf("implement %s(%s), want a succeeded run with an output", implement.State, optional(implement.FailureClass))
					}
				}
				run := stageRun(t, out.detail, contract.Key(failing))
				if run.State != contract.StageRunStateFailed || run.FailureClass == nil ||
					*run.FailureClass != contract.FailureClassToolchainMissing {
					t.Fatalf("%s %s(%s), want failed(toolchain_missing)", failing, run.State, optional(run.FailureClass))
				}
				if create, execs := checkContainer(t, f, run.ID); create != nil || execs != nil {
					t.Errorf("%s reached podman: create %q, execs %q", failing, create, execs)
				}
				if len(out.detail.Gates) != 1 || out.detail.Gates[0].Kind != contract.GateKindFailure {
					t.Errorf("gates %+v, want one failure gate", out.detail.Gates)
				}
				warnedAbout(t, logs, models)
				if _, err := os.Stat(models); !os.IsNotExist(err) {
					t.Errorf("the missing source %s was made: %v", models, err)
				}
			})
		})
	}
}

// A row's shm_mib and scratch = disk reach every dev container on it: the job's facts and launch carry them, the
// create adds --tmpfs /dev/shm:size=64m,mode=1777 and mounts the launch's scratch_dir read-write at /scratch in
// place of the scratch_mib tmpfs, and is otherwise today's plus the launch. Each run's scratch dir is its own: an
// empty 0700 directory outside its workspace when the container starts, gone once the run has ended. The check's
// exec still sets TMPDIR=/scratch.
func TestShmAndDiskScratchFollowTheImageRow(t *testing.T) {
	t.Parallel()
	for _, c := range rowCases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			withAdapter(t, func(t *testing.T) {
				f, repo := checkFixture(t, "")
				out := runCheckFlow(t, f, checkFlow{repo: repo, checkImage: c.checkImage,
					config: onRow(c.key, func(row *contract.ImageRow) {
						row.ShmMiB, row.Scratch = new(64), new(contract.ScratchPlaceDisk)
					}),
					beforeCheck: func(t *testing.T, _ fakePodman, job contract.Job) {
						launch := launchOf(t, &job)
						if launch.ScratchDir == nil {
							t.Fatal("the check's launch names no scratch_dir")
						}
						requireFreshScratch(t, string(*launch.ScratchDir), string(job.Paths.Workspace))
					},
				})
				checkVerdict(t, stageRun(t, out.detail, "check"), contract.CheckStatusPassed)
				implement, check := stageRun(t, out.detail, "implement"), stageRun(t, out.detail, "check")
				var dirs []string
				for _, run := range []struct {
					job  *contract.Job
					id   contract.UUID
					base []string
				}{
					{out.implement, implement.ID, todayAgentCreate(runName(implement.ID), *out.implement)},
					{out.check, check.ID, checkBase(check.ID, *out.check)},
				} {
					what := string(run.job.Stage) + " create"
					create, _ := checkContainer(t, f, run.id)
					launch := launchOf(t, run.job)
					if string(*run.job.Dev.Toolchain) != string(c.key) {
						if launch.ShmMiB != nil || launch.ScratchDir != nil {
							t.Errorf("%s on its own row: launch shm %v, scratch %v; want neither", what, launch.ShmMiB, launch.ScratchDir)
						}
						requireArgv(t, what, create, withLaunch(run.base, launch))
						continue
					}
					facts := run.job.Dev.Toolchains[string(c.key)]
					if facts.ShmMiB == nil || *facts.ShmMiB != 64 || facts.Scratch == nil || *facts.Scratch != contract.ScratchPlaceDisk {
						t.Errorf("%s job toolchains %+v, want %s with shm_mib 64 and scratch disk", run.job.Stage, run.job.Dev.Toolchains, c.key)
					}
					if launch.ShmMiB == nil || *launch.ShmMiB != 64 || launch.ScratchDir == nil {
						t.Fatalf("%s launch shm %v, scratch %v; want 64 and a scratch dir", run.job.Stage, launch.ShmMiB, launch.ScratchDir)
					}
					scratch := string(*launch.ScratchDir)
					dirs = append(dirs, scratch)
					rest, shm := withoutPair(create, "--tmpfs", "/dev/shm:size=64m,mode=1777")
					rest, volume := withoutPair(rest, "--volume", scratch+":/scratch:rw")
					if shm != 1 || volume != 1 {
						t.Errorf("%s sets the /dev/shm tmpfs %d times and the scratch volume %d times, want once each: %q", what, shm, volume, create)
					}
					base, _ := withoutPair(run.base, "--tmpfs", "/scratch:size=1024m,mode=1777")
					requireArgv(t, what+" beyond /dev/shm and /scratch", rest, withLaunch(base, launch))
				}
				if len(dirs) == 2 && dirs[0] == dirs[1] {
					t.Errorf("both runs share the scratch dir %s", dirs[0])
				}
				for _, dir := range dirs {
					if _, err := os.Stat(dir); !os.IsNotExist(err) {
						t.Errorf("scratch dir %s outlives its run: %v", dir, err)
					}
				}
				_, execs := checkContainer(t, f, check.ID)
				if len(execs) != 1 {
					t.Fatalf("check execs %q, want one", execs)
				}
				requireArgv(t, "check exec", execs[0], todayCheckExec(runName(check.ID), *out.check))
			})
		})
	}
}

// checkBase is today's check create for the check job's own image: the toolchain image replaced by the job's
// check image when that is another row's.
func checkBase(run contract.UUID, job contract.Job) []string {
	base := todayCheckCreate(runName(run), job)
	if job.Spec.Check != nil {
		base[slices.Index(base, toolchainImage)] = job.Spec.Check.Image
	}
	return base
}

// requireFreshScratch requires dir to be an empty 0700 directory outside workspace.
func requireFreshScratch(t *testing.T, dir, workspace string) {
	t.Helper()
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0o700 {
		t.Fatalf("scratch dir %s: %v, %v; want a 0700 directory", dir, info, err)
	}
	entries, err := os.ReadDir(dir)
	must(t, err)
	if len(entries) != 0 {
		t.Errorf("scratch dir %s holds %d entries when the check starts, want none", dir, len(entries))
	}
	if rel, err := filepath.Rel(workspace, dir); err != nil || rel == "." || !strings.HasPrefix(rel, "..") {
		t.Errorf("scratch dir %s is inside the workspace %s", dir, workspace)
	}
}

// withoutPair is args with every `key value` pair removed, and how many there were.
func withoutPair(args []string, key, value string) ([]string, int) {
	out, n := make([]string, 0, len(args)), 0
	for i := 0; i < len(args); i++ {
		if args[i] == key && i+1 < len(args) && args[i+1] == value {
			n++
			i++
			continue
		}
		out = append(out, args[i])
	}
	return out, n
}

func sameHostMount(a, b contract.HostMount) bool {
	return a.Source == b.Source && a.Target == b.Target && (a.Env == nil) == (b.Env == nil) &&
		(a.Env == nil || *a.Env == *b.Env)
}
