// Package contracts embeds faro's authoritative Ф3 JSON Schema files.
package contracts

import "embed"

// Faro holds faro's own contracts/*.v1.json schemas.
//
//go:embed *.v1.json
var Faro embed.FS

// Wire holds the agent-facing wire copies in contracts/wire/*.json.
//
//go:embed wire/*.json
var Wire embed.FS
