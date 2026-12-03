package step3_test

import (
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worktype"
)

func TestWorkTypeStageKeysUseCommonRule(t *testing.T) {
	key := dig(schemaJSON(t, "common.v1.json"), "$defs", "key").(map[string]any)
	minLength, maxLength := int(key["minLength"].(float64)), int(key["maxLength"].(float64))
	for _, tc := range []struct {
		name, id string
		valid    bool
	}{
		{"punctuation", "stage.v1_x-y", true},
		{"min length", strings.Repeat("д", minLength), true},
		{"max length", strings.Repeat("д", maxLength), true},
		{"below min", strings.Repeat("д", minLength-1), false},
		{"over max", strings.Repeat("д", maxLength+1), false},
		{"internal space", "ex ec", false},
		{"leading space", " exec", false},
		{"trailing space", "exec ", false},
		{"ASCII tab", "ex\tec", false},
		{"ASCII newline", "ex\nec", false},
		{"ASCII NUL", "ex\x00ec", false},
		{"ASCII DEL", "ex\x7fec", false},
	} {
		for _, old := range []string{"execute", "deliver"} {
			t.Run(old+"/"+tc.name, func(t *testing.T) {
				d := decodeAs[contract.WorkType](t, "faro/work-type.v2", researchBytes(t))
				from, to := contract.Key(old), contract.Key(tc.id)
				if d.Entry == from {
					d.Entry = to
				}
				for i := range d.Stages {
					if d.Stages[i].ID == from {
						d.Stages[i].ID = to
					}
					for j, input := range d.Stages[i].InputFrom {
						if input == from {
							d.Stages[i].InputFrom[j] = to
						}
					}
				}
				for i := range d.Edges {
					if d.Edges[i].From == from {
						d.Edges[i].From = to
					}
					if d.Edges[i].To.Stage != nil && *d.Edges[i].To.Stage == from {
						d.Edges[i].To.Stage = ptr(to)
					}
				}
				loaded, err := worktype.Load(shipped.WithSchemas(t, map[string][]byte{"research.json": mustJSON(t, d)}))
				if !tc.valid {
					if err == nil || len(loaded) != 0 {
						t.Fatal("loader accepted a fully connected graph with an invalid stage key")
					}
					return
				}
				if err != nil || len(loaded) != 1 {
					t.Fatalf("loader refused a valid key: %v", err)
				}
				if stage, ok := loaded[0].Graph.Stage(to); !ok || stage.ID != to {
					t.Fatalf("loaded graph lost renamed stage %q", to)
				}
			})
		}
	}
}
