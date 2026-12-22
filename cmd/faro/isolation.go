package main

import (
	"strings"
)

// The environment variables every unit carries for a Deliverer adapter's own
// settings (ADR 0031): the unit payload reads no config.
const (
	gitCredentialHelperEnv = "FARO_GIT_CREDENTIAL_HELPER"
	gitSEnv                = "FARO_GIT_S"
	gitFetchSEnv           = "FARO_GIT_FETCH_S"
)

// gitleaksEnv carries [harvest].gitleaks to the unit payload (ADR 0031): an rw-main run's harvest
// reads no config. Unset makes the payload's harvest fail loudly (no scanner).
const gitleaksEnv = "FARO_GITLEAKS"

// agyEnv carries the agy the daemon found on its own PATH to the unit payload, whose explicit
// environment may hold none: the payload asks it for an account's usage. Unset means no lookup.
const agyEnv = "FARO_AGY"

func isLowerHex(s string) bool {
	if s == "" {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// isUUID checks the canonical lowercase UUIDv7 format without regex
// (INV-2): every id faro itself generates is a UUIDv7 (INV-6), so
// its version and variant nibbles, not only its shape, are what a forged or
// truncated one would get wrong.
func isUUID(s string) bool {
	return len(s) == 36 && s[8] == '-' && s[13] == '-' && s[18] == '-' && s[23] == '-' &&
		isLowerHex(s[0:8]) && isLowerHex(s[9:13]) && isLowerHex(s[14:18]) && isLowerHex(s[19:23]) && isLowerHex(s[24:36]) &&
		s[14] == '7' && strings.ContainsRune("89ab", rune(s[19]))
}
