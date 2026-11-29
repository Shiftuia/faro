// Package engine is Faro's single writer: the scheduling and deadline loop, the
// application of every input, and the deterministic derived-ID source.
package engine

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"time"

	"github.com/Shiftuia/faro/contract"
)

const maxUUIDv7Millis = (1 << 48) - 1

// DerivedIDs produces deterministic UUIDv7 identifiers derived from one input
// event's ID, timestamp, and a one-based cursor shared across Apply and notify.For (FR-27).
type DerivedIDs struct {
	inputID [16]byte
	unixMS  uint64
	cursor  uint64
}

// NewDerivedIDs creates a deterministic UUIDv7 source for the given input event.
func NewDerivedIDs(inputID contract.UUID, inputTS contract.Timestamp) (*DerivedIDs, error) {
	idBytes, err := parseUUIDv7(string(inputID))
	if err != nil {
		return nil, err
	}
	t, err := parseUTC(string(inputTS))
	if err != nil {
		return nil, err
	}
	ms := t.UnixMilli()
	if ms < 0 || ms > maxUUIDv7Millis {
		return nil, errors.New("engine: input timestamp outside UUIDv7 millisecond range")
	}
	return &DerivedIDs{
		inputID: idBytes,
		unixMS:  uint64(ms),
	}, nil
}

// Next returns the next derived UUIDv7 in the input's cursor sequence.
// The 48-bit timestamp field encodes inputTS in Unix milliseconds; the first 74 bits
// of SHA-256(inputID_bytes || uint64_be(cursor)) fill rand_a and rand_b in order.
func (d *DerivedIDs) Next() contract.UUID {
	d.cursor++
	var in [24]byte
	copy(in[0:16], d.inputID[:])
	binary.BigEndian.PutUint64(in[16:24], d.cursor)
	h := sha256.Sum256(in[:])

	var u [16]byte
	u[0] = byte(d.unixMS >> 40)
	u[1] = byte(d.unixMS >> 32)
	u[2] = byte(d.unixMS >> 24)
	u[3] = byte(d.unixMS >> 16)
	u[4] = byte(d.unixMS >> 8)
	u[5] = byte(d.unixMS)
	u[6] = 0x70 | (h[0] >> 4)
	u[7] = (h[0] << 4) | (h[1] >> 4)
	u[8] = 0x80 | ((h[1] & 0x0f) << 2) | (h[2] >> 6)
	for i := range 7 {
		u[9+i] = (h[2+i] << 2) | (h[3+i] >> 6)
	}
	return formatUUID(u)
}

func formatUUID(b [16]byte) contract.UUID {
	var dst [36]byte
	hex.Encode(dst[0:8], b[0:4])
	dst[8] = '-'
	hex.Encode(dst[9:13], b[4:6])
	dst[13] = '-'
	hex.Encode(dst[14:18], b[6:8])
	dst[18] = '-'
	hex.Encode(dst[19:23], b[8:10])
	dst[23] = '-'
	hex.Encode(dst[24:36], b[10:16])
	return contract.UUID(dst[:])
}

func parseUUIDv7(s string) ([16]byte, error) {
	var out [16]byte
	if len(s) != 36 || s[8] != '-' || s[13] != '-' || s[18] != '-' || s[23] != '-' {
		return out, errors.New("engine: invalid input UUIDv7 " + s)
	}
	if s[14] != '7' || (s[19] != '8' && s[19] != '9' && s[19] != 'a' && s[19] != 'b') {
		return out, errors.New("engine: input ID is not a canonical UUIDv7 " + s)
	}
	var raw [32]byte
	j := 0
	for i := range len(s) {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			continue
		}
		if !isLowerHex(s[i]) {
			return out, errors.New("engine: invalid hex in input UUIDv7 " + s)
		}
		raw[j] = s[i]
		j++
	}
	if _, err := hex.Decode(out[:], raw[:]); err != nil {
		return out, err
	}
	return out, nil
}

func isASCIIDigit(c byte) bool { return c >= '0' && c <= '9' }
func isLowerHex(c byte) bool   { return isASCIIDigit(c) || (c >= 'a' && c <= 'f') }

func isValidUTCTimestamp(s string) bool {
	if len(s) < 20 || s[4] != '-' || s[7] != '-' || s[10] != 'T' || s[13] != ':' || s[16] != ':' || s[len(s)-1] != 'Z' {
		return false
	}
	for _, i := range []int{0, 1, 2, 3, 5, 6, 8, 9, 11, 12, 14, 15, 17, 18} {
		if !isASCIIDigit(s[i]) {
			return false
		}
	}
	if s[0] == '0' && s[1] == '0' && s[2] == '0' && s[3] == '0' {
		return false
	}
	fracEnd := len(s) - 1
	if fracEnd > 19 {
		fracLen := fracEnd - 20
		if s[19] != '.' || fracLen < 1 || fracLen > 9 {
			return false
		}
		for i := 20; i < fracEnd; i++ {
			if !isASCIIDigit(s[i]) {
				return false
			}
		}
	}
	return true
}

func parseUTC(s string) (time.Time, error) {
	if !isValidUTCTimestamp(s) {
		return time.Time{}, errors.New("engine: invalid UTC timestamp " + s)
	}
	t, err := time.ParseInLocation(time.RFC3339Nano, s, time.UTC)
	if err != nil {
		return time.Time{}, errors.New("engine: invalid timestamp " + s)
	}
	if t.Year() < 1 || t.Year() > 9999 {
		return time.Time{}, errors.New("engine: timestamp out of contract range " + s)
	}
	return t, nil
}
