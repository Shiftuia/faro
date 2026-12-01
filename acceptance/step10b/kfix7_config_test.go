package step10b_test

import (
	"bytes"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/Shiftuia/faro/config"
)

// Reject timeouts.systemd_s values that overflow time.Duration (which would wrap
// negative and disable the systemd D-Bus deadline).
// INV-3
func TestKfix7ConfigRejectsSystemdTimeoutOverflow(t *testing.T) {
	maxSec := math.MaxInt64 / int64(time.Second)

	typesDir := filepath.Join(t.TempDir(), "types")
	researchBytes, err := os.ReadFile("../../config/work-types/research.json")
	kfix7Must(t, err)
	kfix7Write(t, filepath.Join(typesDir, "research.json"), researchBytes)

	tokenFile := filepath.Join(t.TempDir(), "account.token")
	kfix7Write(t, tokenFile, []byte("CLAUDE_CODE_OAUTH_TOKEN=kfix7-fixture-token\n"))

	encodeConfig := func(systemdS int64) []byte {
		raw, err := os.ReadFile("../../contracts/examples/config.example.json")
		kfix7Must(t, err)
		var box struct {
			Instance map[string]any `json:"instance"`
		}
		kfix7Must(t, json.Unmarshal(raw, &box))
		cfg := box.Instance
		cfg["work_types_dir"] = typesDir
		cfg["routing"].(map[string]any)["accounts"].([]any)[0].(map[string]any)["token_file"] = tokenFile
		timeouts := cfg["timeouts"].(map[string]any)
		timeouts["systemd_s"] = systemdS
		delete(cfg["notify"].(map[string]any), "discord")
		var out bytes.Buffer
		kfix7Must(t, toml.NewEncoder(&out).Encode(stripNullsAndInts(cfg)))
		return out.Bytes()
	}

	if _, _, err := config.LoadDataWithTypes("boundary.toml", encodeConfig(maxSec)); err != nil {
		t.Fatalf("maximum representable timeouts.systemd_s (%d) was rejected: %v", maxSec, err)
	}
	for _, overflow := range []int64{maxSec + 1, math.MaxInt64} {
		if _, _, err := config.LoadDataWithTypes("overflow.toml", encodeConfig(overflow)); err == nil {
			t.Errorf("config accepted overflowing timeouts.systemd_s=%d", overflow)
		}
	}
}

func stripNullsAndInts(v any) any {
	switch x := v.(type) {
	case map[string]any:
		for k, item := range x {
			if item == nil {
				delete(x, k)
			} else {
				x[k] = stripNullsAndInts(item)
			}
		}
	case []any:
		for i, item := range x {
			x[i] = stripNullsAndInts(item)
		}
	case float64:
		return int64(x)
	}
	return v
}
