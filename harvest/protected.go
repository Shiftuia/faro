package harvest

import (
	"slices"
	"strings"

	"github.com/Shiftuia/faro/contract"
)

// MatchesProtected reports whether components, a checkout path split on "/", matches entry under
// run-isolation's protected-path rule: an entry without "/" matches components' own last element;
// one with "/" (a trailing "/" allowed) matches components exactly, anchored at the root. Shared
// by the harvest's own check and worker/prepare's read-only mount list, so a checkout path is
// judged the same way by both.
func MatchesProtected(entry contract.RelPath, components []string) bool {
	s := string(entry)
	// Anchoring is decided from the entry exactly as spelled: a trailing "/" alone still counts,
	// so trimming it first would read an entry such as "lib/" as the bare, any-depth name "lib".
	anchored := strings.Contains(s, "/")
	s = strings.TrimSuffix(s, "/")
	if !anchored {
		return len(components) > 0 && components[len(components)-1] == s
	}
	return slices.Equal(components, strings.Split(s, "/"))
}

// MatchesAnyProtected reports whether components matches any of protected.
func MatchesAnyProtected(protected []contract.RelPath, components []string) bool {
	for _, entry := range protected {
		if MatchesProtected(entry, components) {
			return true
		}
	}
	return false
}

// Protects reports whether path, a checkout path, is one the harvest would refuse an edit of: under an entry of
// protected at any depth by the component rule, or equal to a protected output's path in exact.
func Protects(protected, exact []contract.RelPath, path string) bool {
	return matchesAny(protected, strings.Split(path, "/")) || slices.Contains(exact, contract.RelPath(path))
}
