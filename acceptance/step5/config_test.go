package step5_test

import (
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/config"
	"github.com/Shiftuia/faro/contract"
)

func toml(t *testing.T, skills string) string {
	t.Helper()
	return configTOML(t, skills, shipped.PreviewWorkTypesDir(t))
}

func writeTokenFile(t *testing.T, name string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name+".token")
	writeFile(t, path, "CLAUDE_CODE_OAUTH_TOKEN=step5-fixture-"+name+"\n")
	return path
}

func configTOML(t *testing.T, skills, workTypes string) string {
	t.Helper()
	return strings.NewReplacer(
		"WORK_TYPES_DIR", workTypes,
		"SKILLS_DIR", skills,
		"TOKEN_FILE", writeTokenFile(t, "spare"),
	).Replace(string(readFile(t, "testdata/config.toml")))
}

func load(t *testing.T, contents string) (contract.Config, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.toml")
	writeFile(t, path, contents)
	return config.Load(path)
}

func replace(t *testing.T, src, old, new string) string {
	t.Helper()
	if strings.Count(src, old) != 1 {
		t.Fatalf("fixture needs exactly one %q", old)
	}
	return strings.Replace(src, old, new, 1)
}

func TestTOMLConfig(t *testing.T) {
	src := toml(t, t.TempDir())
	cfg, err := load(t, src)
	check(t, err)
	equal(t, cfg.Limits.AgentSlots, 1)
	equal(t, cfg.Hostres.SessionTtlS, 300)
	equal(t, cfg.Routing.Accounts[0].ID, "spare")
	equal(t, cfg.Routing.Table[0].Candidates[0].Model, "sonnet")
	equal(t, cfg.Roles["research"].DefaultModel.Model, "opus")
	// TOML has no null literal. Omission of a nullable setting represents null.
	for _, line := range []string{`http_listen = {host = "localhost", port = 9100}`, `live_path = "/faro/live"`,
		`default_model = {cli = "subscription", model = "opus", effort = "high"}`,
		`target = "faro"`, `discord = {webhook_url_file = "/faro/discord"}`} {
		src = replace(t, src, line, "")
	}
	cfg, err = load(t, src)
	check(t, err)
	if cfg.Server.HTTPListen != nil || cfg.Repos[0].LivePath != nil || cfg.Roles["research"].DefaultModel != nil ||
		cfg.Notify.Target != nil || cfg.Notify.Discord != nil {
		t.Errorf("omitted nullable settings acquired a value")
	}
}

// A notification target without an adapter would queue messages nothing
// sends, and an adapter without a target would never be given one.
func TestConfigPairsNotifyTargetWithAdapter(t *testing.T) {
	src := toml(t, t.TempDir())
	for _, line := range []string{`target = "faro"`, `discord = {webhook_url_file = "/faro/discord"}`} {
		if _, err := load(t, replace(t, src, line, "")); err == nil {
			t.Errorf("config without %s loaded", line)
		}
	}
}

// K-42. Config loading rejects seconds that cannot be represented as a
// time.Duration before the daemon converts the value for its fetch deadline.
func TestConfigRejectsGitFetchTimeoutOverflow(t *testing.T) {
	const maxSeconds = math.MaxInt64 / int64(time.Second)
	src := toml(t, t.TempDir())
	const setting = "git_fetch_s = 30"
	cfg, err := load(t, replace(t, src, setting, fmt.Sprintf("git_fetch_s = %d", maxSeconds)))
	check(t, err)
	equal(t, int64(cfg.Timeouts.GitFetchS), maxSeconds)

	cfg, err = load(t, replace(t, src, setting, fmt.Sprintf("git_fetch_s = %d", maxSeconds+1)))
	if err == nil {
		t.Fatalf("config accepted git_fetch_s = %d, which would convert to %v",
			cfg.Timeouts.GitFetchS, time.Duration(cfg.Timeouts.GitFetchS)*time.Second)
	}
}

func TestConfiguredWorkTypes(t *testing.T) {
	dir := t.TempDir()
	decl := string(shipped.WorkType(t, "research"))
	// Change the declaration and stage IDs while preserving their built-in kinds, role and output contracts.
	decl = strings.NewReplacer(`"name": "research"`, `"name": "survey"`, `"research.`, `"survey.`,
		`"id": "execute"`, `"id": "collect"`, `"entry": "execute"`, `"entry": "collect"`,
		`"from": "execute"`, `"from": "collect"`, `"input_from": ["execute"]`, `"input_from": ["collect"]`).Replace(decl)
	writeFile(t, filepath.Join(dir, "survey.json"), decl)
	shipped.WriteWorkTypes(t, dir, shipped.Schemas(t))
	src := replace(t, configTOML(t, t.TempDir(), dir), `work_types = ["research"]`, `work_types = ["survey"]`) +
		routeRow("survey", "collect", "*")
	_, err := load(t, src)
	check(t, err)
	if _, err := load(t, replace(t, src, `work_types = ["survey"]`, `work_types = ["research"]`)); err == nil {
		t.Error("accepted a role naming a work type absent from the configured directory")
	}
	// The selected declaration is still valid. Every other declaration must load too.
	broken := replace(t, decl, `"name": "survey"`, `"name": "broken"`)
	broken = strings.ReplaceAll(broken, `"survey.`, `"broken.`)
	writeFile(t, filepath.Join(dir, "broken.json"), replace(t, broken, `"entry": "collect"`, `"entry": "missing"`))
	if _, err := load(t, src); err == nil {
		t.Error("accepted a declaration with a missing entry stage alongside survey.json")
	}
}

func TestConfigRejectsMissingStageRole(t *testing.T) {
	repo, _ := skillsRepo(t)
	src := toml(t, repo)
	_, err := load(t, src)
	check(t, err)

	// The fixture already contains a valid manifest for the replacement bridge.
	renamed := replace(t, src, "[roles.research]", "[roles.unconfigured]")
	if _, err := load(t, renamed); err == nil {
		t.Fatal("config accepted research.execute's missing default role research")
	}
}

// INV-3
func TestConfigFailsClosed(t *testing.T) {
	base := toml(t, t.TempDir())
	const client = `{name = "reader", actor = {kind = "human", id = "maintainer"}, may = ["read"], token_sha256 = "%s"}`
	token := strings.Repeat("a", 64)
	validClient := fmt.Sprintf(client, token)
	_, err := load(t, replace(t, base, "clients = []", "clients = ["+validClient+"]"))
	check(t, err)
	for _, v := range []struct{ name, old, new string }{
		{"float slots", "agent_slots = 1", "agent_slots = 1.5"},
		{"empty listener", `http_listen = {host = "localhost", port = 9100}`, "http_listen = {}"},
		{"duplicate account ID", "[[routing.table]]", strings.Replace(disabledAccount(t), `id = "retired"`, `id = "spare"`, 1) + "\n[[routing.table]]"},
		{"duplicate repo ID", "[agent_skills]", `[[repos]]
id = "primary"
path = "/faro/other"
remote = "/faro/other-remote"
main_branch = "main"

[agent_skills]`},
		{"duplicate client name", "clients = []", "clients = [" + validClient + "," + fmt.Sprintf(client, strings.Repeat("b", 64)) + "]"},
		{"uppercase token digest", "clients = []", "clients = [" + fmt.Sprintf(client, strings.ToUpper(token)) + "]"},
		{"relative path", `data_dir = "/faro/data"`, `data_dir = "data"`},
		{"unclean path", `data_dir = "/faro/data"`, `data_dir = "/faro/../data"`},
		{"space in key", `main_branch = "main"`, `main_branch = "main branch"`},
		{"control in key", `main_branch = "main"`, `main_branch = "main\u0007"`},
		{"unknown root", "config_version = 1", "config_version = 1\nunknown = 1"},
		{"unknown nested", "agent_slots = 1", "agent_slots = 1\nagent_slot = 1"},
		{"unknown account key", "enabled = true", "enabled = true\nenable = true"},
		{"unknown bridge key", `permission_ceiling = ["ro"]`, `permission_ceiling = ["ro"]
permissions = ["ro"]`},
		{"unknown inline key", `model = "sonnet"`, `model = "sonnet", pool = "a"`},
		{"wrong type", "agent_slots = 1", `agent_slots = "1"`},
		{"slot range", "agent_slots = 1", "agent_slots = 0"},
		{"missing endpoint", `endpoint = "unix:///faro/hostres.sock"`, ""},
		{"missing boolean", "enabled = true", ""},
		{"invalid role ceiling", `permission_ceiling = ["ro"]`, `permission_ceiling = ["sudo"]`},
		{"duplicate key", "config_version = 1", "config_version = 1\nconfig_version = 1"},
	} {
		t.Run(v.name, func(t *testing.T) {
			if _, err := load(t, replace(t, base, v.old, v.new)); err == nil {
				t.Fatal("invalid TOML config accepted")
			}
		})
	}
}

// INV-3: effort is an open key in the contracts, so decoding takes any value; config load refuses one outside the
// build's known efforts wherever the config names an effort (a role's default model and every routing candidate),
// before the store's reference rows would refuse it at the first admission.
func TestConfigRejectsAnUnknownEffortAtEverySite(t *testing.T) {
	base := toml(t, t.TempDir())
	_, err := load(t, base)
	check(t, err)
	const site = `effort = "`
	parts := strings.Split(base, site)
	if len(parts) < 3 {
		t.Fatalf("fixture names %d efforts, want a default model and a routing candidate", len(parts)-1)
	}
	for i := 1; i < len(parts); i++ {
		_, rest, _ := strings.Cut(parts[i], `"`)
		mutated := slices.Clone(parts)
		mutated[i] = `ultra"` + rest
		t.Run(fmt.Sprintf("effort site %d", i), func(t *testing.T) {
			if _, err := load(t, strings.Join(mutated, site)); err == nil {
				t.Fatalf("config with effort ultra at site %d accepted", i)
			}
		})
	}
}

// the CLI vocabulary is open: config load takes any CLI key, and the Runner registry refuses one it has no
// runner for at startup (cmd/faro: TestServeAdmitsExactlyTheRegistrysRunners).
func TestConfigLoadLeavesTheCLIToTheRunnerRegistry(t *testing.T) {
	src := toml(t, t.TempDir())
	if !strings.Contains(src, `cli = "subscription"`) {
		t.Fatal("fixture names no subscription CLI")
	}
	cfg, err := load(t, strings.ReplaceAll(src, `cli = "subscription"`, `cli = "other"`))
	check(t, err)
	equal(t, string(cfg.Routing.Accounts[0].CLI), "other")
	equal(t, string(cfg.Routing.Table[0].Candidates[0].CLI), "other")
}

func TestConfigRejectsSharedClientDigest(t *testing.T) {
	first, second := strings.Repeat("a", 64), strings.Repeat("b", 64)
	clients := fmt.Sprintf(`clients = [
		{name = "reader", actor = {kind = "human", id = "reviewer"}, may = ["read"], token_sha256 = %q},
		{name = "operator", actor = {kind = "human", id = "maintainer"}, may = ["control"], token_sha256 = %q},
	]`, first, second)
	src := replace(t, toml(t, t.TempDir()), "clients = []", clients)
	_, err := load(t, src)
	check(t, err)

	shared := replace(t, src, second, first)
	if _, err := load(t, shared); err == nil {
		t.Fatal("config accepted different client identities with the same token_sha256")
	}
}

func routeRow(work, stage, tier string) string {
	return fmt.Sprintf(`
[[routing.table]]
work_type = %q
stage = %q
tier = %q
candidates = [{cli = "subscription", model = "alternate", effort = "low"}]
`, work, stage, tier)
}

func TestRoutingAtLoad(t *testing.T) {
	base := toml(t, t.TempDir())
	byWork := routeRow("research", "*", "*")
	byStage := routeRow("*", "execute", "*")
	for _, v := range []struct {
		name, src string
		ok        bool
	}{
		{"fallback with stronger match", base + byWork, true},
		{"disjoint at same specificity", base + routeRow("*", "*", "S") + routeRow("*", "*", "M"), true},
		{"fallback required", replace(t, base, `work_type = "*"`, `work_type = "research"`), false},
		{"duplicate selector", base + routeRow("*", "*", "*"), false},
		{"equal specificity overlap", base + byWork + byStage, false},
		{"disambiguated overlap", base + byWork + byStage + routeRow("research", "execute", "*"), true},
		{"specificity two overlap", base + routeRow("research", "execute", "*") + routeRow("research", "*", "S"), false},
		{"unknown wildcard stage", base + routeRow("*", "missing", "*"), false},
		{"reversed overlap", base + byStage + byWork, false},
		{"unknown work type", base + routeRow("missing", "*", "*"), false},
		{"unknown stage", base + routeRow("research", "missing", "*"), false},
		{"unknown tier", base + routeRow("*", "*", "XL"), false},
		{"candidate without enabled account", replace(t, base, "enabled = true", "enabled = false"), false},
	} {
		t.Run(v.name, func(t *testing.T) {
			_, err := load(t, v.src)
			if (err == nil) != v.ok {
				t.Fatalf("load error = %v, want accepted = %t", err, v.ok)
			}
		})
	}
}

func TestBrokerNoneLoadsWithoutAdapterSettings(t *testing.T) {
	src := toml(t, t.TempDir())
	start := strings.Index(src, "[hostres]")
	end := strings.Index(src, "[limits]")
	if start < 0 || end <= start {
		t.Fatal("config fixture is missing the adapter settings block")
	}
	src = replace(t, src[:start]+src[end:], `broker = "hostres"`, `broker = "none"`)
	cfg, err := load(t, src)
	check(t, err)
	equal(t, string(cfg.Broker), "none")
	if _, err := load(t, replace(t, src, `broker = "none"`, `broker = "missing"`)); err == nil {
		t.Fatal("config accepted an unknown broker")
	}
	if _, err := load(t, replace(t, src, `broker = "none"`, `broker = "hostres"`)); err == nil {
		t.Fatal("config accepted a selected hostres adapter with no settings")
	}
}

func TestConfiguredGateActorNameBounds(t *testing.T) {
	src := toml(t, t.TempDir())
	for _, tc := range []struct {
		name, actor string
		valid       bool
	}{
		{"free name", "Case Review β", true},
		{"64 characters within 255 bytes", strings.Repeat("界", 64), true},
		{"255 bytes", strings.Repeat("🦊", 63) + "界", true},
		{"empty", "", false},
		{"65 characters", strings.Repeat("a", 65), false},
		{"256 bytes", strings.Repeat("🦊", 64), false},
		{"slash", "team/reviewer", false},
		{"backslash", "team\\reviewer", false},
		{"dot", "team.reviewer", false},
		{"NUL", "team\x00reviewer", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			quoted := strings.ReplaceAll(fmt.Sprintf("%q", tc.actor), `\x00`, `\u0000`)
			text := replace(t, src, `decision = ["reviewer"]`, "decision = ["+quoted+"]")
			_, err := load(t, text)
			if (err == nil) != tc.valid {
				t.Fatalf("config.Load(%q) error = %v, valid = %v", tc.actor, err, tc.valid)
			}
		})
	}
}

// AC-1: a role may declare the toolchain image its runs use; config load decodes it and refuses one that names no
// configured [images.<key>] row, the reserved repo-toolchain key included, while a role without one is unchanged.
func TestConfigRejectsARoleImageNamingNoImageRow(t *testing.T) {
	base := toml(t, t.TempDir())
	const bridge = `permission_ceiling = ["ro"]`
	role := func(src, image string) string { return replace(t, src, bridge, bridge+"\nimage = \""+image+"\"") }
	const videoRow = "[images.video]\nref = \"localhost/faro-toolchain-video@sha256:" +
		"dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd\"\n\n[roles.research]"

	cfg, err := load(t, base)
	check(t, err)
	if cfg.Roles["research"].Image != nil {
		t.Errorf("a role without image decoded image %q", *cfg.Roles["research"].Image)
	}
	cfg, err = load(t, role(replace(t, base, "[roles.research]", videoRow), "video"))
	check(t, err)
	if got := cfg.Roles["research"].Image; got == nil || *got != "video" {
		t.Errorf("role image = %v, want video", got)
	}
	for _, image := range []string{"video", "repo-toolchain"} {
		t.Run(image, func(t *testing.T) {
			if _, err := load(t, role(base, image)); err == nil {
				t.Fatalf("config accepted a role image %q with no [images.%s] row", image, image)
			}
		})
	}
}
