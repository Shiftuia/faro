package store

import (
	"database/sql"
	"fmt"
	"time"
)

const canonicalZeroFraction = "000000000"

func isASCIIDigit(c byte) bool { return c >= '0' && c <= '9' }

// CanonicalTS validates an RFC 3339 UTC timestamp with 0..9 fractional digits
// (uppercase T/Z, years 0001..9999) and normalizes it to Faro's fixed 30-char
// SQLite representation ("2006-01-02T15:04:05.000000000Z", D-116, NFR-12).
func CanonicalTS(wire string) (string, error) {
	if len(wire) < 20 || len(wire) > 30 {
		return "", fmt.Errorf("store: invalid timestamp %q", wire)
	}
	if wire[4] != '-' || wire[7] != '-' || wire[10] != 'T' ||
		wire[13] != ':' || wire[16] != ':' || wire[len(wire)-1] != 'Z' {
		return "", fmt.Errorf("store: invalid timestamp %q", wire)
	}
	for _, i := range []int{0, 1, 2, 3, 5, 6, 8, 9, 11, 12, 14, 15, 17, 18} {
		if !isASCIIDigit(wire[i]) {
			return "", fmt.Errorf("store: invalid timestamp %q", wire)
		}
	}
	if wire[0] == '0' && wire[1] == '0' && wire[2] == '0' && wire[3] == '0' {
		return "", fmt.Errorf("store: timestamp year out of range %q", wire)
	}
	frac := ""
	if len(wire) > 20 {
		if wire[19] != '.' || len(wire) == 21 {
			return "", fmt.Errorf("store: invalid timestamp fraction %q", wire)
		}
		frac = wire[20 : len(wire)-1]
		for i := range len(frac) {
			if !isASCIIDigit(frac[i]) {
				return "", fmt.Errorf("store: invalid timestamp fraction %q", wire)
			}
		}
	}
	if _, err := time.ParseInLocation("2006-01-02T15:04:05Z", wire[:19]+"Z", time.UTC); err != nil {
		return "", fmt.Errorf("store: invalid timestamp %q: %w", wire, err)
	}
	return wire[:19] + "." + frac + canonicalZeroFraction[len(frac):] + "Z", nil
}

func canonicalRange(from, to string) (string, string, error) {
	f, err := CanonicalTS(from)
	if err != nil {
		return "", "", err
	}
	t, err := CanonicalTS(to)
	if err != nil {
		return "", "", err
	}
	return f, t, nil
}

func nullStringFromAny(v any) (sql.NullString, error) {
	switch x := v.(type) {
	case nil:
		return sql.NullString{}, nil
	case string:
		return sql.NullString{String: x, Valid: true}, nil
	case []byte:
		return sql.NullString{String: string(x), Valid: true}, nil
	default:
		return sql.NullString{}, fmt.Errorf("store: unexpected nullable string type %T", v)
	}
}
