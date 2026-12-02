//go:build linux

package main

import (
	"slices"
	"strings"
	"testing"
)

func TestStep10bImageReleasePinsAndRefreshHost(t *testing.T) {
	recipe := string(round2Read(t, "../../images/agent/Containerfile"))
	// The Docker Registry manifest for debian:13-slim returned this digest, also
	// computed over the returned OCI index. The integrity-checked npm artifact
	// for 2.1.332 Linux x64 contains both flags Faro passes and this refresh URL.
	const base = "docker.io/library/debian:13-slim@sha256:8aa5a7bf5a1955bddbe7d74fcdd0b91ab30e74362a8b73af672b0481b35b44a0"
	const version = "2.1.332"
	const oauth = "platform.claude.com"
	from, arg := false, false
	for line := range strings.SplitSeq(recipe, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		from = from || (fields[0] == "FROM" && fields[1] == base)
		arg = arg || (fields[0] == "ARG" && fields[1] == "CLAUDE_CODE_VERSION="+version)
	}
	if !from {
		t.Error("agent image base does not match the resolved debian:13-slim OCI index digest")
	}
	if !arg || !strings.Contains(recipe, "@anthropic-ai/claude-code@${CLAUDE_CODE_VERSION}") {
		t.Errorf("agent image must install the verified Claude Code release %s", version)
	}
	got := slices.Clone(modelProxyAllowlist)
	slices.Sort(got)
	if !slices.Equal(got, []string{"api.anthropic.com", oauth}) {
		t.Errorf("production proxy allowlist = %v, want only the model API and release %s refresh host %s", got, version, oauth)
	}
}
