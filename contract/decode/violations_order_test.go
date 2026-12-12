package decode

import (
	"encoding/json"
	"slices"
	"testing"
)

// A message with two independent defects lists them in (instance path, keyword) order, the same on
// every decode, so a loader that reports the first one names the same defect every time.
func TestViolationsListIndependentDefectsInAStableOrder(t *testing.T) {
	cfg := loadConfigExample(t)
	hostres := cfg["hostres"].(map[string]any)
	hostres["session_ttl_s"], hostres["endpoint"] = "no", "ftp://host/path"
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var first []Violation
	for i := range 20 {
		_, err := Decode("faro/config.v1", raw)
		got := Violations(err)
		if i == 0 {
			first = got
		}
		if !slices.Equal(got, first) {
			t.Fatalf("decode %d lists %v, decode 0 listed %v", i, got, first)
		}
	}
	paths := make([]string, len(first))
	for i, v := range first {
		paths[i] = v.Path
	}
	if !slices.Equal(paths, []string{"/hostres/endpoint", "/hostres/session_ttl_s"}) {
		t.Errorf("violations at %v, want the endpoint then the session TTL", paths)
	}
}
