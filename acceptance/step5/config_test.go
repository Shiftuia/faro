package step5_test

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/config"
	"github.com/Shiftuia/faro/contract"
)

func toml(t *testing.T, skills string) string {
	t.Helper()
	workTypes, err := filepath.Abs("../../config/work-types")
	check(t, err)
	return strings.NewReplacer("WORK_TYPES_DIR", workTypes, "SKILLS_DIR", skills).Replace(string(readFile(t, "testdata/config.toml")))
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
	equal(t, cfg.Roles["dev"].DefaultModel.Model, "opus")
	// TOML has no null literal. Omission of a nullable setting represents null.
	for _, line := range []string{`http_listen = {host = "localhost", port = 9100}`, `live_path = "/faro/live"`,
		`default_model = {cli = "claude", model = "opus", effort = "high"}`,
		`discord = {webhook_url_file = "/faro/discord", default_target = "faro"}`} {
		src = replace(t, src, line, "")
	}
	cfg, err = load(t, src)
	check(t, err)
	if cfg.Server.HTTPListen != nil || cfg.Repos[0].LivePath != nil || cfg.Roles["dev"].DefaultModel != nil || cfg.Notify.Discord != nil {
		t.Errorf("omitted nullable settings acquired a value")
	}
}

func TestConfigFailsClosed(t *testing.T) {
	base := toml(t, t.TempDir())
	for _, v := range []struct{ name, old, new string }{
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
		{"unknown CLI", `cli = "claude", model = "sonnet"`, `cli = "other", model = "sonnet"`},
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

func routeRow(work, stage, tier string) string {
	return fmt.Sprintf(`
[[routing.table]]
work_type = %q
stage = %q
tier = %q
candidates = [{cli = "claude", model = "alternate", effort = "low"}]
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
