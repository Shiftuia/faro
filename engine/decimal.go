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
	// maxExponentDigits bounds the exponent text before it is read as a number.
	maxExponentDigits = 6
)

// decimal is mantissa times ten to the power of exp, mantissa never negative and
// without trailing zeros, so equal values have one form.
type decimal struct {
	mantissa *big.Int
	exp      int
}

// parseDecimal reads a non-negative JSON number. The exponent is judged on its
// text and its value before any digit is expanded, so a short literal with a huge
// exponent costs nothing (X-18).
func parseDecimal(text string) (decimal, error) {
	if len(text) == 0 || len(text) > maxCostBytes {
		return decimal{}, errors.New("engine: unreadable cost")
	}
	mantissa, exponent, hasExponent := strings.Cut(strings.ToLower(text), "e")
	exp := 0
	if hasExponent {
		digits := strings.TrimLeft(exponent, "+-")
		if len(exponent)-len(digits) > 1 || len(digits) == 0 || len(digits) > maxExponentDigits || !allDigits(digits) {
			return decimal{}, errors.New("engine: unreadable cost exponent")
		}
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
	return decimal{mantissa: value, exp: exp - len(fraction)}.normal(), nil
}

func allDigits(s string) bool {
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// normal strips trailing zeros of the mantissa into the exponent.
func (d decimal) normal() decimal {
	if d.mantissa.Sign() == 0 {
		return decimal{mantissa: d.mantissa, exp: 0}
	}
	ten := big.NewInt(10)
	var rem big.Int
	m := new(big.Int).Set(d.mantissa)
	exp := d.exp
	for {
		var q big.Int
		q.QuoRem(m, ten, &rem)
		if rem.Sign() != 0 {
			break
		}
		m.Set(&q)
		exp++
	}
	return decimal{mantissa: m, exp: exp}
}

// plus adds two decimals exactly. The sum is written in at most maxCostBytes, so
// operands whose exponents differ by more than that cannot both be kept; they are
// refused before either is scaled.
func (d decimal) plus(o decimal) (decimal, error) {
	switch {
	case o.mantissa.Sign() == 0:
		return d, nil
	case d.mantissa.Sign() == 0:
		return o, nil
	}
	hi, lo := d, o
	if lo.exp > hi.exp {
		hi, lo = lo, hi
	}
	if hi.exp-lo.exp > maxCostBytes {
		return decimal{}, errors.New("engine: the summed cost does not fit a number literal")
	}
	scaled := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(hi.exp-lo.exp)), nil)
	scaled.Mul(scaled, hi.mantissa)
	scaled.Add(scaled, lo.mantissa)
	return decimal{mantissa: scaled, exp: lo.exp}.normal(), nil
}

// literal writes the value as plain digits when that fits a number literal and as
// scientific notation otherwise.
func (d decimal) literal() (contract.Decimal, error) {
	if d.exp > maxCostExponent || d.exp < -maxCostExponent {
		return "", errors.New("engine: the summed cost does not fit a number literal")
	}
	digits := d.mantissa.String()
	plain := plainLength(len(digits), d.exp)
	if d.mantissa.Sign() == 0 {
		return "0", nil
	}
	if plain <= maxCostBytes {
		return contract.Decimal(plainDecimal(digits, d.exp)), nil
	}
	text := digits + "e" + strconv.Itoa(d.exp)
	if len(text) > maxCostBytes {
		return "", errors.New("engine: the summed cost does not fit a number literal")
	}
	return contract.Decimal(text), nil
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
	if s.cost == nil {
		s.cost = &value
		return nil
	}
	sum, err := s.cost.plus(value)
	if err != nil {
		return err
	}
	s.cost = &sum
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
