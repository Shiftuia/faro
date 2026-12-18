package step9_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// AC-2: a turn given MCP servers pre-approves exactly their tools, one mcp__<server> entry per server in
// --allowedTools beside --strict-mcp-config, for ro and rw alike; everything else it pre-approves is what the same
// turn without servers would. A turn given none names no mcp__ entry. No recorded capture holds a real MCP tool
// call, so the replayed stream is the structured one and the first real run is the residual check.
func TestClaudeRunnerPreapprovesTheTurnsMCPServers(t *testing.T) {
	requireLinuxRunner(t)
	withProductionRunner(t, func(t *testing.T) {
		capture := research(t, forSession(fixture(t, "structured-ok"), "a1"))
		cases := []struct {
			name    string
			rw      bool
			servers []string
			want    []string
		}{
			{"ro with servers", false, []string{"studio-media", "notes"}, []string{"mcp__notes", "mcp__studio-media"}},
			{"rw with servers", true, []string{"studio-media", "notes"}, []string{"Bash", "Edit", "Write", "mcp__notes", "mcp__studio-media"}},
			{"ro without servers", false, nil, nil},
			{"rw without servers", true, nil, []string{"Bash", "Edit", "Write"}},
		}
		plans := make([]replay, len(cases))
		for i := range plans {
			plans[i] = replay{stdout: capture}
		}
		f := fakeClaude(t, plans...)
		tokens := t.TempDir()
		for n, c := range cases {
			in := invocation(t, f)
			in.Job.Spec.Agent.Permissions = []contract.Permission{contract.PermissionRo}
			if c.rw {
				in.Job.WorkspaceKind = contract.WorkspaceKindRwMain
				in.Job.Spec.Agent.Permissions = []contract.Permission{contract.PermissionRw}
			}
			for _, name := range c.servers {
				token := filepath.Join(tokens, name+".token")
				must(t, os.WriteFile(token, []byte("step9-mcp-"+name), 0o600))
				in.Job.Spec.Agent.McpServers = append(in.Job.Spec.Agent.McpServers, contract.AgentSpecMcpServersElem{
					Name: contract.McpServerName(name), URL: "http://host.containers.internal:8790/mcp", TokenFile: contract.AbsPath(token)})
			}
			got, err := bind().run(f.testContext(t), in)
			must(t, err)
			if got.Failure != nil || got.Result == nil {
				t.Fatalf("%s: failure %v, candidate %t; want the capture's candidate", c.name, got.Failure, got.Result != nil)
			}
			argv := withoutSchema(f.argv(t, n+1))
			allowed := slices.Sorted(slices.Values(toolList(argv, "--allowedTools")))
			if !slices.Equal(allowed, c.want) {
				t.Errorf("%s pre-approves %q, want %q: %q", c.name, allowed, c.want, argv)
			}
			if len(c.servers) > 0 && !slices.Contains(argv, "--strict-mcp-config") {
				t.Errorf("%s without --strict-mcp-config: %q", c.name, argv)
			}
			if denied := toolList(argv, "--disallowedTools"); len(denied) != 0 {
				t.Errorf("%s denies %q, want no denied tool", c.name, denied)
			}
			for _, arg := range argv {
				if strings.Contains(arg, "dangerously") || strings.Contains(arg, "bypassPermissions") {
					t.Errorf("%s bypasses permissions with %q", c.name, arg)
				}
			}
		}
	})
}
