// Package money is exact decimal arithmetic for the sums faro reports: costs and prices, never a float
// (ADR 0004). A leaf of the pure core: the standard library without math/big, whose closure the core may not
// have, so the digits are added and scaled here.
package money

import (
	"errors"
	"slices"
	"strconv"
	"strings"
)

const (
	// MaxLiteralBytes is the longest number literal a faro message carries.
	MaxLiteralBytes = 32
	// maxExponent is the largest exponent magnitude the strict decoder accepts.
	maxExponent = 1000
)

// Decimal is digits times ten to the power of exp, never negative. digits has no leading zero, and none at all
// is zero. A Decimal's zero value is zero.
type Decimal struct {
	digits string
	exp    int
}

// Zero is the sum of nothing.
func Zero() Decimal { return Decimal{} }

// Parse reads a non-negative JSON number. The exponent is judged by its
// value, however it is padded, before any digit is expanded, so a short literal
// with a huge exponent costs nothing.
func Parse(text string) (Decimal, error) {
	if len(text) == 0 || len(text) > MaxLiteralBytes {
		return Decimal{}, errors.New("money: unreadable decimal")
	}
	mantissa, exponent, hasExponent := strings.Cut(strings.ToLower(text), "e")
	exp := 0
	if hasExponent {
		// Atoi refuses what an int cannot hold, so nothing wraps into range.
		n, err := strconv.Atoi(exponent)
		if err != nil || n > maxExponent || n < -maxExponent {
			return Decimal{}, errors.New("money: exponent out of range")
		}
		exp = n
	}
	whole, fraction, _ := strings.Cut(mantissa, ".")
	digits := whole + fraction
	if len(digits) == 0 || !allDigits(digits) {
		return Decimal{}, errors.New("money: unreadable decimal")
	}
	return Decimal{digits: strings.TrimLeft(digits, "0"), exp: exp - len(fraction)}, nil
}

func allDigits(s string) bool {
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// Positive reports whether the value is above zero.
func (d Decimal) Positive() bool { return d.digits != "" }

// Times multiplies by a token count and divides by 10^shift exactly, the form of
// "tokens x USD per million tokens".
func (d Decimal) Times(n, shift int) Decimal {
	if n <= 0 || d.digits == "" {
		return Decimal{}
	}
	out := make([]byte, 0, len(d.digits)+20)
	carry := 0
	for i := len(d.digits) - 1; i >= 0; i-- {
		carry += int(d.digits[i]-'0') * n
		out = append(out, byte('0'+carry%10))
		carry /= 10
	}
	for ; carry > 0; carry /= 10 {
		out = append(out, byte('0'+carry%10))
	}
	slices.Reverse(out)
	return Decimal{digits: string(out), exp: d.exp - shift}
}

// Plus adds two decimals exactly. Parsed exponents are bounded, so scaling one
// operand to the other stays small. Whether the result fits a number literal is
// judged only on the final sum: a later operand may carry it back into range.
func (d Decimal) Plus(o Decimal) Decimal {
	hi, lo := d, o
	if lo.exp > hi.exp {
		hi, lo = lo, hi
	}
	if hi.digits == "" {
		return lo
	}
	a := hi.digits + strings.Repeat("0", hi.exp-lo.exp)
	b := lo.digits
	n := max(len(a), len(b))
	out := make([]byte, 0, n+1)
	carry := 0
	for i := range n {
		if i < len(a) {
			carry += int(a[len(a)-1-i] - '0')
		}
		if i < len(b) {
			carry += int(b[len(b)-1-i] - '0')
		}
		out = append(out, byte('0'+carry%10))
		carry /= 10
	}
	if carry > 0 {
		out = append(out, byte('0'+carry))
	}
	slices.Reverse(out)
	return Decimal{digits: string(out), exp: lo.exp}
}

// WholeDollars is the value rounded half up to a whole number, as digits.
func (d Decimal) WholeDollars() string {
	if d.digits == "" {
		return "0"
	}
	if d.exp >= 0 {
		return d.digits + strings.Repeat("0", d.exp)
	}
	keep := len(d.digits) + d.exp
	if keep < 0 {
		return "0"
	}
	whole := strings.TrimLeft(d.digits[:keep], "0")
	// Half up: the first dropped digit decides, and only one more is ever carried.
	if d.digits[keep] >= '5' {
		whole = Decimal{digits: whole}.Plus(Decimal{digits: "1"}).digits
	}
	if whole == "" {
		return "0"
	}
	return whole
}

// Literal writes the value as plain digits when that fits a number literal and in
// scientific notation otherwise. A value that neither can carry exactly is
// refused.
func (d Decimal) Literal() (string, error) {
	if d.digits == "" {
		return "0", nil
	}
	all := d.digits
	digits := strings.TrimRight(all, "0")
	exp := d.exp + len(all) - len(digits)
	if plainLength(len(digits), exp) <= MaxLiteralBytes {
		return plainDecimal(digits, exp), nil
	}
	// The written exponent is the value's own where that is in bounds, and else the
	// nearest bound, the mantissa taking the rest. Below the bounds, one step above
	// the lowest exponent is a byte shorter.
	for _, written := range []int{min(max(exp, -maxExponent), maxExponent), 1 - maxExponent} {
		if text, ok := scientific(digits, exp, written); ok {
			return text, nil
		}
	}
	return "", errors.New("money: the value does not fit a number literal")
}

// scientific writes digits times ten to exp with the exponent written, if that
// fits a number literal. The length is judged before anything is padded.
func scientific(digits string, exp, written int) (string, bool) {
	suffix := "e" + strconv.Itoa(written)
	shift := exp - written
	if plainLength(len(digits), shift)+len(suffix) > MaxLiteralBytes {
		return "", false
	}
	return plainDecimal(digits, shift) + suffix, true
}

// plainLength is the length of the plain form of digits times ten to exp,
// computed without writing it.
func plainLength(n, exp int) int {
	switch {
	case exp >= 0:
		return n + exp
	case n > -exp:
		return n + 1
	default:
		return 2 - exp
	}
}

func plainDecimal(digits string, exp int) string {
	switch {
	case exp >= 0:
		return digits + strings.Repeat("0", exp)
	case len(digits) > -exp:
		return digits[:len(digits)+exp] + "." + digits[len(digits)+exp:]
	default:
		return "0." + strings.Repeat("0", -exp-len(digits)) + digits
	}
}
