package step10_test

// `caches_test.go` (task 10648) gives the build row two caches (`GOMODCACHE` in `gomod`, `GOCACHE` in `gobuild`): both
// start jobs carry `dev.toolchains.build.caches` (`contract.ToolchainFactsCachesElem`, `dir` resolved), both launches
// mount the token then both caches read-write in order with each env set to its directory, and Prepare makes each
// `0700`.

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// A toolchain row declaring several caches gets each its own directory under <cache_root>/<key>: the start jobs of
// the implement run and its check carry the row's caches in order, each resolved to <cache_root>/build/<dir>; both
// containers mount every one read-write at the same path, after the token file and in the caches' order, with each
// env set to its directory on the container; Prepare makes each directory 0700. Each create is today's with
// exactly that launch.
func TestEveryCacheOfAToolchainIsMountedReadWrite(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		token, cacheRoot := tokenFile(t), shortDir(t)
		mod, build := filepath.Join(cacheRoot, "build", "gomod"), filepath.Join(cacheRoot, "build", "gobuild")
		f, repo := checkFixture(t, "")
		out := runCheckFlow(t, f, checkFlow{repo: repo, config: func(cfg *contract.Config) {
			devFacts{tokenFile: token, cacheRoot: cacheRoot}.config(cfg)
			row := cfg.Images["build"]
			row.Caches = []contract.ToolchainCache{{Env: "GOMODCACHE", Dir: "gomod"}, {Env: "GOCACHE", Dir: "gobuild"}}
			cfg.Images["build"] = row
		}})
		checkVerdict(t, stageRun(t, out.detail, "check"), contract.CheckStatusPassed)
		wantCaches := []contract.ToolchainFactsCachesElem{
			{Env: "GOMODCACHE", Dir: contract.AbsPath(mod)}, {Env: "GOCACHE", Dir: contract.AbsPath(build)},
		}
		wantMounts := []contract.DevLaunchMountsElem{
			{Source: contract.AbsPath(token), Target: gitReadTarget, ReadOnly: true},
			{Source: contract.AbsPath(mod), Target: contract.AbsPath(mod)},
			{Source: contract.AbsPath(build), Target: contract.AbsPath(build)},
		}
		for _, job := range []*contract.Job{out.implement, out.check} {
			if got := job.Dev.Toolchains["build"].Caches; !slices.Equal(got, wantCaches) {
				t.Errorf("%s job toolchains.build.caches %+v, want %+v", job.Stage, got, wantCaches)
			}
			launch := launchOf(t, job)
			if !slices.Equal(launch.Mounts, wantMounts) {
				t.Errorf("%s launch mounts %+v, want the token then both caches read-write in order", job.Stage, launch.Mounts)
			}
			checkLaunchVars(t, launch, true, map[string]string{"GOMODCACHE": mod, "GOCACHE": build})
		}
		implement, check := stageRun(t, out.detail, "implement"), stageRun(t, out.detail, "check")
		create, _ := checkContainer(t, f, implement.ID)
		requireArgv(t, "implement create", create,
			withLaunch(todayAgentCreate(runName(implement.ID), *out.implement), launchOf(t, out.implement)))
		create, _ = checkContainer(t, f, check.ID)
		requireArgv(t, "check create", create, withLaunch(todayCheckCreate(runName(check.ID), *out.check), launchOf(t, out.check)))
		for _, dir := range []string{mod, build} {
			info, err := os.Stat(dir)
			must(t, err)
			if !info.IsDir() || info.Mode().Perm() != 0o700 {
				t.Errorf("cache %s is %v, want a 0700 directory", dir, info.Mode())
			}
		}
	})
}
