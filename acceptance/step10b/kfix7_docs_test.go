package step10b_test

import (
	"os"
	"strings"
	"testing"
)

// Keep status, ADR 0027, and the worker and roles skills accurate to the
// production wiring after kfix7 closes K-87 and K-91 through K-97.
func TestKfix7DocsMatchProductionWiring(t *testing.T) {
	readDoc := func(rel string) string {
		t.Helper()
		raw, err := os.ReadFile(rel)
		kfix7Must(t, err)
		return string(raw)
	}

	workerSkill := readDoc("../../.agents/skills/worker/SKILL.md")
	for _, stale := range []string{
		"Ports without a real implementation yet: `Systemd`, `Instructions`",
		"accepts only the broker `none`",
		"fills a missing `Checkout` with `RepoCheckout`",
	} {
		if strings.Contains(workerSkill, stale) {
			t.Errorf("worker skill still contains stale stub claim %q", stale)
		}
	}

	rolesSkill := readDoc("../../.agents/skills/roles-and-permissions/SKILL.md")
	for _, stale := range []string{
		"whose loader over `roles` is not built",
		"nothing installs them yet",
	} {
		if strings.Contains(rolesSkill, stale) {
			t.Errorf("roles-and-permissions skill still contains stale stub claim %q", stale)
		}
	}

	adr := strings.ToLower(readDoc("../../docs/decisions/0027-systemd-dbus-adapter-and-production-wiring.md"))
	if !strings.Contains(adr, "handshake") && !strings.Contains(adr, "connection setup") {
		t.Error("ADR 0027 must explicitly document that D-Bus connection setup / handshake is bounded by timeouts.systemd_s")
	}

	status := readDoc("../../docs/status.md")
	_, afterKnown, ok := strings.Cut(status, "## Known defects")
	if !ok {
		t.Fatal("docs/status.md is missing ## Known defects")
	}
	knownSection, _, _ := strings.Cut(afterKnown, "## Not verified")
	for _, closed := range []string{"**K-87**", "**K-91**", "**K-92**", "**K-93**", "**K-94**", "**K-95**", "**K-96**", "**K-97**"} {
		if strings.Contains(knownSection, closed) {
			t.Errorf("docs/status.md Known defects still leaves %s open", closed)
		}
	}
}
