package step10_test

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// checkOnlyImage is the build row's check_ref: the toolchain without the agent CLIs.
const checkOnlyImage = "localhost/faro-toolchain-check@sha256:9999999999999999999999999999999999999999999999999999999999999999"

// Task 124769, AC-1: a row's check_ref is what its checks run and its ref is what its agents run: the implement
// container, whose turn needs the agent CLI, is created from ref, the check container, which runs none, from
// check_ref, which its result records. Both still get the one row's facts, here its module cache. The same holds for a
// check stage naming its own row; a row without check_ref runs its checks on ref.
func TestACheckRunsItsRowsImageWithoutTheAgentCLIs(t *testing.T) {
	t.Parallel()
	own := contract.ImageRow{Ref: nodeImage, CheckRef: new(checkOnlyImage)}
	for _, c := range []struct {
		name     string
		stageKey contract.Key
		rows     map[string]contract.ImageRow
		key      string
		want     string
	}{
		{"the repo toolchain's check_ref", "", map[string]contract.ImageRow{"build": {Ref: toolchainImage, CheckRef: new(checkOnlyImage)}},
			"build", checkOnlyImage},
		{"the stage's own row's check_ref", "node", map[string]contract.ImageRow{"build": {Ref: toolchainImage}, "node": own},
			"node", checkOnlyImage},
		{"a row without check_ref", "", map[string]contract.ImageRow{"build": {Ref: toolchainImage}, "node": own},
			"build", toolchainImage},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			withAdapter(t, func(t *testing.T) {
				cacheRoot := shortDir(t)
				f, repo := checkFixture(t, "")
				out := runCheckFlow(t, f, checkFlow{repo: repo, checkImage: c.stageKey, config: func(cfg *contract.Config) {
					cfg.Server.CacheRoot = contract.AbsPath(cacheRoot)
					for key, row := range c.rows {
						row.Caches = []contract.ToolchainCache{{Env: "GOMODCACHE", Dir: "gomod"}}
						cfg.Images[key] = row
					}
				}})
				result := checkVerdict(t, stageRun(t, out.detail, "check"), contract.CheckStatusPassed)
				equal(t, "check result image", result.Image, c.want)
				equal(t, "implement image", out.implement.Spec.Agent.Image, toolchainImage)
				for stage, want := range map[contract.Key]string{"implement": toolchainImage, "check": c.want} {
					create, _ := checkContainer(t, f, stageRun(t, out.detail, stage).ID)
					if !slices.Contains(create, want) {
						t.Errorf("the %s container's create %q does not name %s", stage, create, want)
					}
				}
				cache := contract.AbsPath(filepath.Join(cacheRoot, c.key, "gomod"))
				if got := launchOf(t, out.check).Mounts; !slices.Contains(got, contract.DevLaunchMountsElem{Source: cache, Target: cache}) {
					t.Errorf("check launch mounts %+v, want the %s row's cache %s", got, c.key, cache)
				}
			})
		})
	}
}
