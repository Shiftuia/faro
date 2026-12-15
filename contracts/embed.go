// Package contracts embeds faro's authoritative JSON Schema files.
package contracts

import "embed"

// Faro holds faro's own contracts/*.v1.json, *.v2.json and *.v4.json schemas, the result envelope included.
//
//go:embed *.v1.json *.v2.json *.v4.json
var Faro embed.FS
