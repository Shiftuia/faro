package store

import (
	"context"
	"database/sql"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

func TestStoreUnitEdgeCases(t *testing.T) {
	if _, err := CanonicalTS("2026-11-26T00:00:00Z"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, err := CanonicalTS("0000-12-31T23:59:59Z"); err == nil {
		t.Fatal("accepted year 0000")
	}
	if got, err := nullStringFromAny(nil); err != nil || got.Valid {
		t.Fatalf("nullStringFromAny(nil) = (%+v, %v)", got, err)
	}
	if got, err := nullStringFromAny([]byte("2026-11-26T00:00:00.000000000Z")); err != nil || !got.Valid {
		t.Fatalf("nullStringFromAny([]byte) = (%+v, %v)", got, err)
	}
	if _, err := nullStringFromAny(int64(42)); err == nil {
		t.Fatal("accepted int64 in nullStringFromAny")
	}
	if err := ReadTx(context.Background(), nil, func(*sql.Tx) error { return nil }); err == nil {
		t.Fatal("ReadTx accepted nil db")
	}
	if err := CheckStartup(context.Background(), nil, contract.Config{}); err == nil {
		t.Fatal("CheckStartup accepted nil tx")
	}
}
