package step5_test

import (
	"testing"

	"github.com/Shiftuia/faro/contract"
)

const agentTable = `
[notify.agent]
target = "agent"
url = "https://hooks.invalid/faro"
secret_file = "/faro/webhook.secret"
`

// [notify.agent] adds the agent sink, a signed webhook, beside the chat one or alone; its
// templates default to every template. A target the chat already uses, an
// unknown or empty template list, a relative, non-http or host-less address and a
// relative secret path are refused; a config without the table loads as
// before.
func TestConfigLoadsTheAgentSink(t *testing.T) {
	src := toml(t, t.TempDir())
	cfg, err := load(t, src)
	check(t, err)
	if cfg.Notify.Agent != nil {
		t.Fatalf("a config without [notify.agent] has an agent sink: %+v", cfg.Notify.Agent)
	}

	cfg, err = load(t, src+agentTable+`templates = ["gate_opened", "task_ended"]`+"\n")
	check(t, err)
	w := cfg.Notify.Agent
	if w == nil {
		t.Fatal("[notify.agent] did not load")
	}
	equal(t, w.Target, "agent")
	equal(t, w.URL, "https://hooks.invalid/faro")
	equal(t, w.SecretFile, contract.AbsPath("/faro/webhook.secret"))
	equal(t, len(w.Templates), 2)
	equal(t, w.Templates[1], contract.NotificationTemplate("task_ended"))
	equal(t, *cfg.Notify.Target, "faro")

	cfg, err = load(t, src+agentTable)
	check(t, err)
	if cfg.Notify.Agent.Templates != nil {
		t.Errorf("omitted templates loaded as %v", cfg.Notify.Agent.Templates)
	}

	alone := replace(t, replace(t, src, `target = "faro"`, ""), `discord = {webhook_url_file = "/faro/discord"}`, "")
	cfg, err = load(t, alone+agentTable)
	check(t, err)
	if cfg.Notify.Target != nil || cfg.Notify.Discord != nil || cfg.Notify.Agent == nil {
		t.Errorf("an agent sink alone loaded as %+v", cfg.Notify)
	}

	for name, table := range map[string]string{
		"the chat's target":                  replace(t, agentTable, `target = "agent"`, `target = "faro"`),
		"an unknown template":                agentTable + `templates = ["task_done"]` + "\n",
		"no template":                        agentTable + "templates = []\n",
		"a repeated template":                agentTable + `templates = ["alert", "alert"]` + "\n",
		"a relative address":                 replace(t, agentTable, `url = "https://hooks.invalid/faro"`, `url = "hooks.invalid/faro"`),
		"a non-http address":                 replace(t, agentTable, `url = "https://hooks.invalid/faro"`, `url = "ftp://hooks.invalid/faro"`),
		"an address with no host, one slash": replace(t, agentTable, `url = "https://hooks.invalid/faro"`, `url = "https:/hooks/faro"`),
		"an address with no host, no slash":  replace(t, agentTable, `url = "https://hooks.invalid/faro"`, `url = "https:hooks.invalid/faro"`),
		"an address with an empty authority": replace(t, agentTable, `url = "https://hooks.invalid/faro"`, `url = "https:///hooks/faro"`),
		"an address with a port and no host": replace(t, agentTable, `url = "https://hooks.invalid/faro"`, `url = "http://:8080/hooks/faro"`),
		"a relative secret":                  replace(t, agentTable, `secret_file = "/faro/webhook.secret"`, `secret_file = "webhook.secret"`),
		"no secret":                          replace(t, agentTable, `secret_file = "/faro/webhook.secret"`, ""),
	} {
		if _, err := load(t, src+table); err == nil {
			t.Errorf("[notify.agent] with %s loaded", name)
		}
	}
}
