package engine

import (
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/task"
)

var _ task.IDSource = (*DerivedIDs)(nil)

func TestNewDerivedIDsValidation(t *testing.T) {
	const (
		validID = contract.UUID("0193a1b2-c3d4-7e5f-8a9b-000000000012")
		validTS = contract.Timestamp("2026-11-26T10:01:02.345999000Z")
	)

	for _, tc := range []struct {
		name string
		id   contract.UUID
		ts   contract.Timestamp
	}{
		{"empty id", "", validTS},
		{"uppercase hex id", "0193A1B2-c3d4-7e5f-8a9b-000000000012", validTS},
		{"non-v7 version", "0193a1b2-c3d4-4e5f-8a9b-000000000012", validTS},
		{"bad variant", "0193a1b2-c3d4-7e5f-ca9b-000000000012", validTS},
		{"invalid timestamp", validID, "not-a-timestamp"},
		{"pre-epoch timestamp", validID, "1969-12-31T23:59:59.999000000Z"},
		{"non-UTC offset", validID, "2026-11-26T10:01:02+02:00"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if src, err := NewDerivedIDs(tc.id, tc.ts); err == nil || src != nil {
				t.Fatalf("expected error, got src=%+v err=%v", src, err)
			}
		})
	}

	t.Run("epoch zero accepted", func(t *testing.T) {
		src, err := NewDerivedIDs(validID, "1970-01-01T00:00:00Z")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		got := string(src.Next())
		if got[:15] != "00000000-0000-7" {
			t.Fatalf("unexpected epoch UUIDv7 prefix: %s", got)
		}
	})
}
