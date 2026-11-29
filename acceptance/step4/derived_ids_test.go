package step4_test

import (
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/engine"
)

// These vectors use the UUID's 16 bytes followed by the one-based
// cursor as a big-endian uint64. The first 74 digest bits fill rand_a and rand_b
// in order around the UUIDv7 version and variant bits.
// INV-6
func TestFR27ProductionDerivedIDs(t *testing.T) {
	const (
		inputID = "0193a1b2-c3d4-7e5f-8a9b-000000000012"
		inputTS = "2026-11-26T10:01:02.345999000Z"
	)
	for _, tc := range []struct {
		name string
		id   contract.UUID
		ts   contract.Timestamp
		want [3]contract.UUID
	}{
		{"fixed input", inputID, inputTS, [3]contract.UUID{
			"01a2174d-2889-7522-8e97-5742f60e8765",
			"01a2174d-2889-7235-8a01-427404ee8635",
			"01a2174d-2889-7ed2-8ad7-ac31682dfacf",
		}},
		{"different input ID", "0193a1b2-c3d4-7e5f-8a9b-000000000013", inputTS, [3]contract.UUID{
			"01a2174d-2889-7ddb-95dc-a6ed5bc5b089",
			"01a2174d-2889-7010-bf69-3913e113f098",
			"01a2174d-2889-7f43-b165-cf673c8cbe2b",
		}},
		{"different input timestamp", inputID, "2026-11-26T10:01:02.346999000Z", [3]contract.UUID{
			"01a2174d-288a-7522-8e97-5742f60e8765",
			"01a2174d-288a-7235-8a01-427404ee8635",
			"01a2174d-288a-7ed2-8ad7-ac31682dfacf",
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for range 2 {
				source, err := engine.NewDerivedIDs(tc.id, tc.ts)
				if err != nil {
					t.Fatal(err)
				}
				for i, want := range tc.want {
					if got := source.Next(); got != want {
						t.Errorf("cursor %d: got %s, want %s", i+1, got, want)
					}
				}
			}
		})
	}
}
