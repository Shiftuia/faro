package config

import (
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worktype"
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

// A role image must name a configured row, and repo-toolchain stays reserved even when an owner configures a row
// under that key.
func TestRoleImageRefusesTheReservedKeyEvenWithARow(t *testing.T) {
	reserved := worktype.ReservedToolchainImageKey
	cfg := contract.Config{
		Images: contract.ConfigImages{string(reserved): {Ref: "localhost/x@sha256:" + strings.Repeat("a", 64)}},
		Roles:  contract.ConfigRoles{"designer": {Image: &reserved}},
	}
	err := validateRolesAndRouting(cfg, nil)
	if err == nil || !strings.Contains(err.Error(), "designer") {
		t.Fatalf("validateRolesAndRouting error = %v, want one naming the role", err)
	}
}
