// Package contracts embeds faro's authoritative Ф3 JSON Schema files and vendored hostres schemas.
package contracts

import "embed"

// Faro holds faro's own contracts/*.v1.json schemas.
//
//go:embed *.v1.json
var Faro embed.FS

// HostresV1 holds the vendored contracts/hostres/v1/*.schema.json schemas.
//
//go:embed hostres/v1/*.schema.json
var HostresV1 embed.FS

// Wire holds the agent-facing wire copies in contracts/wire/*.json.
//
//go:embed wire/*.json
var Wire embed.FS
