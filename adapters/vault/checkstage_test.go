package vault

import (
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// The vault renders research results into notes and takes no params of its own, so at startup it accepts a deliver
// stage only with empty params and research as every source; anything else would fail at the first delivery.
func TestVaultCheckStageAcceptsOnlyWhatItRenders(t *testing.T) {
	a := New(Settings{})
	research := contract.OutputContract("faro/result.research.v2")
	triage := contract.OutputContract("faro/result.triage.v1")
	if err := a.CheckStage(contract.StageDeliverParams{}, []contract.OutputContract{research}); err != nil {
		t.Fatalf("vault refused research with empty params: %v", err)
	}
	for name, tc := range map[string]struct {
		params  contract.StageDeliverParams
		sources []contract.OutputContract
	}{
		"params":                  {contract.StageDeliverParams{"notes_dir": "elsewhere"}, []contract.OutputContract{research}},
		"no source":               {contract.StageDeliverParams{}, nil},
		"another schema":          {contract.StageDeliverParams{}, []contract.OutputContract{triage}},
		"research beside another": {contract.StageDeliverParams{}, []contract.OutputContract{research, triage}},
	} {
		t.Run(name, func(t *testing.T) {
			if err := a.CheckStage(tc.params, tc.sources); err == nil {
				t.Fatal("vault accepted a stage it cannot deliver")
			}
		})
	}
}
