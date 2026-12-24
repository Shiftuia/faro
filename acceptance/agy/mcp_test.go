package agy_test

import (
	"errors"
	"path/filepath"
	"slices"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/mcptest"
	"github.com/Shiftuia/faro/adapters/agycli"
	"github.com/Shiftuia/faro/adapters/claudecli"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
)

// AC-1, AC-3: agy's runner gives a turn no MCP servers. The registry's MCP CLIs, which intake admits a task naming
// MCP servers on, hold Claude's and not agy's; a job that names an MCP server anyway is refused before any agy
// process starts, never run without its servers.
func TestAgyGivesNoMCPServersAndRefusesAJobNamingOne(t *testing.T) {
	clis := worker.MCPCLIs(map[contract.CLI]worker.Runner{contract.CLISubscription: claudecli.New(), contract.CLIAgy: agycli.New()})
	if kinds := slices.Sorted(slices.Values(clis[contract.CLISubscription])); len(clis) != 1 ||
		!slices.Equal(kinds, slices.Sorted(slices.Values(mcptest.Kinds()))) {
		t.Errorf("MCP CLIs %v, want Claude's alone, with every credential kind", clis)
	}

	f := newFakeAgy(t)
	job := agyJob(t, f.root, newAccount(t, f.root), geminiModel)
	tokenFile := filepath.Join(f.root, "studio.token")
	write(t, tokenFile, []byte("studio-agy-bearer"))
	token := contract.AbsPath(tokenFile)
	job.Spec.Agent.McpServers = []contract.AgentSpecMcpServersElem{{
		Name: "studio", URL: "http://host.containers.internal:8790/mcp", TokenFile: &token,
	}}
	f.plan(t, succeed(t, researchBody(t)))
	if _, err := agycli.New().Turn(worker.Invocation{Job: job, Runner: agycli.New(), Stdin: []byte(prompt)}); !errors.Is(err, worker.ErrRefused) {
		t.Fatalf("Turn of a job naming an MCP server: %v, want ErrRefused", err)
	}
	if n := f.calls(t); n != 0 {
		t.Errorf("agy ran %d times for a refused job", n)
	}
}
