package config

import (
	"testing"
	"time"
)

func TestConfigHelpers(t *testing.T) {
	if _, err := normalizeTOMLValue("agent_slots", float64(1.0)); err == nil {
		t.Fatal("accepted whole-number float64")
	}
	if _, err := normalizeTOMLValue("ts", time.Now()); err == nil {
		t.Fatal("accepted TOML time.Time")
	}
	if validAbsPath("relative/path") || validAbsPath("/a/../b") || validAbsPath("/a/\x00b") {
		t.Fatal("accepted invalid abs_path")
	}
	if !validAbsPath("/faro/data") {
		t.Fatal("rejected valid abs_path")
	}
	if validKey("") || validKey("has space") || validKey("has\x07bell") {
		t.Fatal("accepted invalid key")
	}
	if validLowerHex64("ABCDEF0123456789abcdef0123456789abcdef0123456789abcdef0123456789") {
		t.Fatal("accepted uppercase hex digest")
	}
}
