package engine

import (
	"errors"
	"math/big"
	"strconv"
	"strings"

	"github.com/Shiftuia/faro/contract"
)

const (
	// maxCostBytes is the longest number literal a faro message carries.
	maxCostBytes = 32
	// maxCostExponent is the largest exponent magnitude the strict decoder accepts.
	maxCostExponent = 1000
)

// decimal is mantissa times ten to the power of exp, mantissa never negative.
type decimal struct {
	mantissa *big.Int
	exp      int
}

// parseDecimal reads a non-negative JSON number. The exponent is judged by its
// value, however it is padded, before any digit is expanded, so a short literal
// with a huge exponent costs nothing.
func parseDecimal(text string) (decimal, error) {
	if len(text) == 0 || len(text) > maxCostBytes {
		return decimal{}, errors.New("engine: unreadable cost")
	}
	mantissa, exponent, hasExponent := strings.Cut(strings.ToLower(text), "e")
	exp := 0
	if hasExponent {
		// Atoi refuses what an int cannot hold, so nothing wraps into range.
		n, err := strconv.Atoi(exponent)
		if err != nil || n > maxCostExponent || n < -maxCostExponent {
			return decimal{}, errors.New("engine: cost exponent out of range")
		}
		exp = n
	}
	whole, fraction, _ := strings.Cut(mantissa, ".")
	digits := whole + fraction
	if len(digits) == 0 || !allDigits(digits) {
		return decimal{}, errors.New("engine: unreadable cost")
	}
	value, ok := new(big.Int).SetString(digits, 10)
	if !ok {
		return decimal{}, errors.New("engine: unreadable cost")
	}
	return decimal{mantissa: value, exp: exp - len(fraction)}, nil
}

func allDigits(s string) bool {
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// plus adds two decimals exactly. Parsed exponents are bounded, so scaling one
// operand to the other stays small. Whether the result fits a number literal is
// judged only on the final sum: a later operand may carry it back into range.
func (d decimal) plus(o decimal) decimal {
	hi, lo := d, o
	if lo.exp > hi.exp {
		hi, lo = lo, hi
	}
	scaled := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(hi.exp-lo.exp)), nil)
	scaled.Mul(scaled, hi.mantissa)
	return decimal{mantissa: scaled.Add(scaled, lo.mantissa), exp: lo.exp}
}

// wholeDollars is the value rounded half up to a whole number, as digits.
func (d decimal) wholeDollars() string {
	if d.exp >= 0 {
		return new(big.Int).Mul(d.mantissa, new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(d.exp)), nil)).String()
	}
	scale := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(-d.exp)), nil)
	twice := new(big.Int).Mul(d.mantissa, big.NewInt(2))
	twice.Add(twice, scale)
	return twice.Div(twice, new(big.Int).Mul(scale, big.NewInt(2))).String()
}

// literal writes the value as plain digits when that fits a number literal and in
// scientific notation otherwise. A value that neither can carry exactly is
// refused.
func (d decimal) literal() (contract.Decimal, error) {
	if d.mantissa.Sign() == 0 {
		return "0", nil
	}
	all := d.mantissa.String()
	digits := strings.TrimRight(all, "0")
	exp := d.exp + len(all) - len(digits)
	if plainLength(len(digits), exp) <= maxCostBytes {
		return contract.Decimal(plainDecimal(digits, exp)), nil
	}
	// The written exponent is the value's own where that is in bounds, and else the
	// nearest bound, the mantissa taking the rest. Below the bounds, one step above
	// the lowest exponent is a byte shorter.
	for _, written := range []int{min(max(exp, -maxCostExponent), maxCostExponent), 1 - maxCostExponent} {
		if text, ok := scientific(digits, exp, written); ok {
			return contract.Decimal(text), nil
		}
	}
	return "", errors.New("engine: the summed cost does not fit a number literal")
}

// scientific writes digits times ten to exp with the exponent written, if that
// fits a number literal. The length is judged before anything is padded.
func scientific(digits string, exp, written int) (string, bool) {
	suffix := "e" + strconv.Itoa(written)
	shift := exp - written
	if plainLength(len(digits), shift)+len(suffix) > maxCostBytes {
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

// usageSum adds invocation usage exactly. Cost and reasoning tokens stay null
// when no invocation reported them.
type usageSum struct {
	total contract.Usage
	cost  *decimal
	// counted is how many invocations were added.
	counted int
}

func (s *usageSum) add(u contract.Usage) error {
	s.counted++
	s.total.InputTokens += u.InputTokens
	s.total.OutputTokens += u.OutputTokens
	s.total.CacheReadTokens += u.CacheReadTokens
	s.total.CacheWriteTokens += u.CacheWriteTokens
	s.total.Partial = s.total.Partial || u.Partial
	if u.ReasoningTokens != nil {
		sum := *u.ReasoningTokens
		if s.total.ReasoningTokens != nil {
			sum += *s.total.ReasoningTokens
		}
		s.total.ReasoningTokens = &sum
	}
	if u.CostUSD == nil {
		return nil
	}
	value, err := parseDecimal(string(*u.CostUSD))
	if err != nil {
		return err
	}
	if s.cost != nil {
		value = s.cost.plus(value)
	}
	s.cost = &value
	return nil
}

func (s *usageSum) usage() (contract.Usage, error) {
	out := s.total
	if s.cost == nil {
		return out, nil
	}
	text, err := s.cost.literal()
	if err != nil {
		return out, err
	}
	out.CostUSD = &text
	return out, nil
}
