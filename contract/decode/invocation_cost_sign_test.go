package decode

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// An invocation's cost is never negative: a stage_run.ended reporting one is refused at the wire, while every
// spelling of zero, a signed one included, decodes as "0".
func TestStageRunEndedRefusesANegativeInvocationCost(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "contracts", "examples", "event.stage-run-ended-succeeded.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ literal, want string }{
		{"0", "0"}, {"-0", "0"}, {"-0.000e+2", "0"}, {"0.91", "0.91"}, {"-0.91", ""},
	} {
		var example struct {
			Instance map[string]any `json:"instance"`
		}
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		if err := dec.Decode(&example); err != nil {
			t.Fatal(err)
		}
		payload := example.Instance["payload"].(map[string]any)
		costField := payload["invocations"].([]any)[0].(map[string]any)["usage"].(map[string]any)
		costField["cost_usd"] = json.Number(tc.literal)
		body, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		v, err := Decode("faro/event.v1#/$defs/payload/stage_run_ended", body)
		if tc.want == "" {
			if err == nil {
				t.Errorf("cost %s decoded, want it refused", tc.literal)
			}
			continue
		}
		if err != nil {
			t.Errorf("cost %s refused: %v", tc.literal, err)
			continue
		}
		usage := v.(*contract.EventPayloadStageRunEnded).Invocations[0].Usage
		if usage.CostUSD == nil || string(*usage.CostUSD) != tc.want {
			t.Errorf("cost %s decoded as %v, want %s", tc.literal, usage.CostUSD, tc.want)
		}
		// Normalizing the cost leaves every other count of the shipped row as it was.
		usage.CostUSD = nil
		if want := (contract.Usage{InputTokens: 12000, OutputTokens: 3400, CacheReadTokens: 80000, CacheWriteTokens: 9000}); usage != want {
			t.Errorf("cost %s: usage decoded as %+v, want %+v", tc.literal, usage, want)
		}
	}
}
