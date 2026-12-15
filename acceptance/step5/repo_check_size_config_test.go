package step5_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/config"
	"github.com/Shiftuia/faro/contract"
)

// Task 50935 (AC-1, AC-2, AC-3): a [[repos]] row may set optional check_cpu_tokens and check_mem_mib,
// each bounded by [capacity.check] at load and reloadable without a restart while every other repo field
// stays restart-only.

const checkCapacityTOML = `
[capacity.check]
cpu_tokens = 6
mem_mib = 7168
`

func withCheckCapacity(t *testing.T, extraCap, reposBlock string) string {
	t.Helper()
	src := toml(t, t.TempDir())
	if extraCap != "" {
		src = replace(t, src, "[capacity.agent]", strings.TrimSpace(extraCap)+"\n\n[capacity.agent]")
	}
	if reposBlock != "" {
		oldRepo := `[[repos]]
id = "primary"
path = "/faro/repo"
remote = "/faro/remote"
main_branch = "main"
live_path = "/faro/live"`
		src = replace(t, src, oldRepo, strings.TrimSpace(reposBlock))
	}
	return src
}

func wantOptInt(t *testing.T, label string, got *int, want *int) {
	t.Helper()
	switch {
	case got == nil && want == nil:
	case got == nil && want != nil:
		t.Errorf("%s = nil, want %d", label, *want)
	case got != nil && want == nil:
		t.Errorf("%s = %d, want nil", label, *got)
	case *got != *want:
		t.Errorf("%s = %d, want %d", label, *got, *want)
	}
}

func intPtr(v int) *int { return &v }

func TestConfigLoadsRepoCheckSizeBoundedByCheckRow(t *testing.T) {
	repos := `
[[repos]]
id = "sized"
path = "/faro/sized"
remote = "/faro/sized-remote"
check_cpu_tokens = 4
check_mem_mib = 4096

[[repos]]
id = "at-ceiling"
path = "/faro/at-ceiling"
remote = "/faro/at-ceiling-remote"
check_cpu_tokens = 6
check_mem_mib = 7168

[[repos]]
id = "cpu-only"
path = "/faro/cpu-only"
remote = "/faro/cpu-only-remote"
check_cpu_tokens = 2

[[repos]]
id = "mem-only"
path = "/faro/mem-only"
remote = "/faro/mem-only-remote"
check_mem_mib = 2048

[[repos]]
id = "default"
path = "/faro/default"
remote = "/faro/default-remote"
`
	cfg, err := load(t, withCheckCapacity(t, checkCapacityTOML, repos))
	check(t, err)
	equal(t, len(cfg.Repos), 5)

	want := map[contract.Key][2]*int{
		"sized":      {intPtr(4), intPtr(4096)},
		"at-ceiling": {intPtr(6), intPtr(7168)},
		"cpu-only":   {intPtr(2), nil},
		"mem-only":   {nil, intPtr(2048)},
		"default":    {nil, nil},
	}
	for _, r := range cfg.Repos {
		pair, ok := want[r.ID]
		if !ok {
			t.Fatalf("unexpected repo %q", r.ID)
		}
		wantOptInt(t, string(r.ID)+".check_cpu_tokens", r.CheckCPUTokens, pair[0])
		wantOptInt(t, string(r.ID)+".check_mem_mib", r.CheckMemMiB, pair[1])
	}
}

func TestConfigRefusesRepoCheckSizeAboveCheckRowOrInvalid(t *testing.T) {
	baseRepo := func(extra string) string {
		return "[[repos]]\nid = \"primary\"\npath = \"/faro/repo\"\nremote = \"/faro/remote\"\n" + extra
	}
	for _, tc := range []struct {
		name, capBlock, extra, names string
	}{
		{"cpu above check row", checkCapacityTOML, "check_cpu_tokens = 7\n", "check_cpu_tokens"},
		{"mem above check row", checkCapacityTOML, "check_mem_mib = 7169\n", "check_mem_mib"},
		{"cpu set without check capacity row", "", "check_cpu_tokens = 2\n", "check"},
		{"mem set without check capacity row", "", "check_mem_mib = 2048\n", "check"},
		{"zero cpu tokens", checkCapacityTOML, "check_cpu_tokens = 0\n", "check_cpu_tokens"},
		{"cpu tokens above schema max", checkCapacityTOML, "check_cpu_tokens = 65\n", "check_cpu_tokens"},
		{"zero mem mib", checkCapacityTOML, "check_mem_mib = 0\n", "check_mem_mib"},
		{"mem mib above schema max", checkCapacityTOML, "check_mem_mib = 1048577\n", "check_mem_mib"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := load(t, withCheckCapacity(t, tc.capBlock, baseRepo(tc.extra)))
			if err == nil {
				t.Fatalf("config with %s loaded, want refusal", tc.name)
			}
			if !strings.Contains(err.Error(), tc.names) {
				t.Fatalf("refusal %q does not name %q", err, tc.names)
			}
		})
	}
}

// Task 50935 AC-2: check_cpu_tokens and check_mem_mib on existing repos are reloadable without restart;
// every other repo field stays restart-only and neither started nor running is mutated in place.
func TestReloadAppliesRepoCheckSizeWithoutRestart(t *testing.T) {
	started, err := load(t, withCheckCapacity(t, checkCapacityTOML, ""))
	check(t, err)
	running := started
	running.Repos = slices.Clone(started.Repos)

	next := started
	next.Repos = slices.Clone(started.Repos)
	next.Repos[0].CheckCPUTokens = intPtr(4)
	next.Repos[0].CheckMemMiB = intPtr(4096)

	got, changed, err := config.Reload(started, running, next)
	check(t, err)
	if len(changed) != 0 {
		t.Errorf("changing only repo check size reported restart-only fields %v, want none", changed)
	}
	wantOptInt(t, "reloaded check_cpu_tokens", got.Repos[0].CheckCPUTokens, intPtr(4))
	wantOptInt(t, "reloaded check_mem_mib", got.Repos[0].CheckMemMiB, intPtr(4096))
	wantOptInt(t, "started check_cpu_tokens untouched", started.Repos[0].CheckCPUTokens, nil)
	wantOptInt(t, "running check_cpu_tokens untouched", running.Repos[0].CheckCPUTokens, nil)

	// Clearing back to absent is also cleanly reloadable.
	cleared := started
	cleared.Repos = slices.Clone(started.Repos)
	got2, changed, err := config.Reload(started, got, cleared)
	check(t, err)
	if len(changed) != 0 {
		t.Errorf("clearing repo check size reported restart-only fields %v, want none", changed)
	}
	wantOptInt(t, "cleared check_cpu_tokens", got2.Repos[0].CheckCPUTokens, nil)
	wantOptInt(t, "cleared check_mem_mib", got2.Repos[0].CheckMemMiB, nil)

	// Changing a restart-only repo field alongside check_cpu_tokens still reports repos and keeps running's path.
	mixed := started
	mixed.Repos = slices.Clone(started.Repos)
	mixed.Repos[0].Path = "/faro/moved-repo"
	mixed.Repos[0].CheckCPUTokens = intPtr(2)
	got3, changed, err := config.Reload(started, running, mixed)
	check(t, err)
	if !slices.Contains(changed, "repos") {
		t.Errorf("changing repo path reported restart-only fields %v, want repos among them", changed)
	}
	equal(t, got3.Repos[0].Path, running.Repos[0].Path)
	wantOptInt(t, "mixed check_cpu_tokens applied", got3.Repos[0].CheckCPUTokens, intPtr(2))
}

// Task 50935 AC-1, AC-2: a reload is validated against the running restart-only [capacity.check] ceiling,
// so raising check_cpu_tokens above running's ceiling fails even when the file also raises [capacity.check].
func TestReloadRefusesRepoCheckSizeAboveRunningCheckCeiling(t *testing.T) {
	base := withCheckCapacity(t, checkCapacityTOML, "")
	started, err := load(t, base)
	check(t, err)

	raised := replace(t, base, "cpu_tokens = 6", "cpu_tokens = 8")
	raised = replace(t, raised, "live_path = \"/faro/live\"", "live_path = \"/faro/live\"\ncheck_cpu_tokens = 7")
	_, _, err = config.LoadDataWithTypesAs("reload.toml", []byte(raised), func(next contract.Config) (contract.Config, error) {
		merged, _, err := config.Reload(started, started, next)
		return merged, err
	})
	if err == nil {
		t.Fatal("reload raising check_cpu_tokens above running [capacity.check] succeeded, want refusal")
	}
	if !strings.Contains(err.Error(), "check_cpu_tokens") {
		t.Fatalf("refusal %q does not name check_cpu_tokens", err)
	}
}
