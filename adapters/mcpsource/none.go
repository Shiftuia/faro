package mcpsource

import (
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/mcp"
)

// none reaches a server that asks for no credential.
type none struct{ registered }

func (none) Check(entry contract.McpRegistryEntry) error { return check(entry, false) }

func (none) Access(entry contract.McpRegistryEntry, _ mcp.Session) contract.AgentSpecMcpServersElem {
	return access(entry)
}
