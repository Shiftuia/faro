package main

import (
	_ "embed"
	"strings"
)

//go:embed keyrule.go
var keyRuleSource string

// keyRuleFunc returns the source of validKey from keyrule.go, so the generator and core/task share
// one key rule instead of keeping separate copies that could drift apart.
func keyRuleFunc() string {
	start := strings.Index(keyRuleSource, "// validKey enforces")
	if start < 0 {
		panic("contractgen: keyrule.go lost its validKey doc comment")
	}
	return keyRuleSource[start:]
}
