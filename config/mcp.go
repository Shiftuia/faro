package config

import (
	"fmt"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/mcp"
)

// LoadMCPRegistry reads the MCP registry file (faro/mcp-registry.v1, TOML): strict decode, then the registry's own
// row checks over sources, each refusal naming its row. It is read at start, on every reload and by config validate.
func LoadMCPRegistry(path string, sources map[contract.McpSourceKind]mcp.Source) (mcp.Registry, error) {
	doc, err := loadDocument[contract.McpRegistry](path, "MCP registry", "faro/mcp-registry.v1")
	if err != nil {
		return mcp.Registry{}, err
	}
	registry, err := mcp.New(*doc, sources)
	if err != nil {
		return mcp.Registry{}, fmt.Errorf("config: MCP registry %s: %w", path, err)
	}
	return registry, nil
}
