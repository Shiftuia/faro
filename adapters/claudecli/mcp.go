package claudecli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
)

// mcpConfigFile is the --mcp-config file's name under the run's CLI directory, which the container mounts at the
// same path.
const mcpConfigFile = "mcp.json"

// mcpConfig is the file a turn's MCP servers are handed to the CLI in: tokens ride in this owner-only file and
// never in an argv. The zero value is no file.
type mcpConfig struct {
	path string
	body []byte
}

type mcpServer struct {
	Type    string            `json:"type"`
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers,omitempty"`
}

// planMCP reads each server's token file, where it names one, and builds the config naming exactly these servers,
// so a token file that is gone or unusable refuses the job before any process starts. A server without one gets no
// header.
func planMCP(home string, servers []contract.AgentSpecMcpServersElem) (mcpConfig, error) {
	cfg := struct {
		Servers map[string]mcpServer `json:"mcpServers"`
	}{map[string]mcpServer{}}
	for _, s := range servers {
		server := mcpServer{Type: "http", URL: string(s.URL)}
		if s.TokenFile != nil {
			raw, err := os.ReadFile(string(*s.TokenFile))
			// A secret file written by hand ends in a newline; a token never does.
			token := strings.TrimSuffix(string(raw), "\n")
			if err != nil || token == "" {
				return mcpConfig{}, fmt.Errorf("adapters/claudecli: %w: the token file of MCP server %s is unreadable or empty", worker.ErrRefused, s.Name)
			}
			server.Headers = map[string]string{"Authorization": "Bearer " + token}
		}
		cfg.Servers[string(s.Name)] = server
	}
	body, err := json.Marshal(cfg)
	if err != nil {
		return mcpConfig{}, fmt.Errorf("adapters/claudecli: MCP config: %w", err)
	}
	return mcpConfig{path: filepath.Join(home, mcpConfigFile), body: body}, nil
}

// write creates the file owner-only, never over another: a leftover of a crashed turn is replaced.
func (c mcpConfig) write() error {
	if c.path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(c.path), 0o700); err != nil {
		return err
	}
	if err := os.Remove(c.path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	f, err := os.OpenFile(c.path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(c.body)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// remove deletes the file once the process is over, so no token outlives its turn.
func (c mcpConfig) remove() {
	if c.path != "" {
		_ = os.Remove(c.path)
	}
}
