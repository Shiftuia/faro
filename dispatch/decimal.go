package dispatch

import (
	"database/sql"
	"errors"
	"math/big"
	"strconv"
	"strings"

	"github.com/Shiftuia/faro/contract"
)

// maxCostBytes bounds a decimal literal invocations report, the same bound
// store's write path checked before it was stored.
const maxCostBytes = 32

// decimal is mantissa times ten to the power of exp, mantissa never negative:
// enough to sum the already-valid cost_usd literals invocations reported,
// without the rounding error float64 addition would carry into a stored sum.
type decimal struct {
	mantissa *big.Int
	exp      int
}

func parseCostUSD(text string) (decimal, error) {
	mantissa, exponent, hasExponent := strings.Cut(strings.ToLower(text), "e")
	exp := 0
	if hasExponent {
		n, err := strconv.Atoi(exponent)
		if err != nil {
			return decimal{}, errors.New("dispatch: unreadable cost exponent")
		}
		exp = n
	}
	whole, fraction, _ := strings.Cut(mantissa, ".")
	digits := whole + fraction
	if len(digits) == 0 || len(digits) > maxCostBytes {
		return decimal{}, errors.New("dispatch: unreadable cost")
	}
	value, ok := new(big.Int).SetString(digits, 10)
	if !ok {
		return decimal{}, errors.New("dispatch: unreadable cost")
	}
	return decimal{mantissa: value, exp: exp - len(fraction)}, nil
}

func (d decimal) plus(o decimal) decimal {
	hi, lo := d, o
	if lo.exp > hi.exp {
		hi, lo = lo, hi
	}
	scaled := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(hi.exp-lo.exp)), nil)
	scaled.Mul(scaled, hi.mantissa)
	return decimal{mantissa: scaled.Add(scaled, lo.mantissa), exp: lo.exp}
}

// literal writes the value as a plain decimal number literal.
func (d decimal) literal() contract.Decimal {
	if d.mantissa.Sign() == 0 {
		return "0"
	}
	digits := d.mantissa.String()
	switch {
	case d.exp >= 0:
		return contract.Decimal(digits + strings.Repeat("0", d.exp))
	case len(digits) > -d.exp:
		return contract.Decimal(digits[:len(digits)+d.exp] + "." + digits[len(digits)+d.exp:])
	default:
		return contract.Decimal("0." + strings.Repeat("0", -d.exp-len(digits)) + digits)
	}
}

// sumCostUSD adds every reported invocation cost exactly, null when none
// reported one.
func sumCostUSD(costs []sql.NullString) (*contract.Decimal, error) {
	var sum *decimal
	for _, c := range costs {
		if !c.Valid {
			continue
		}
		value, err := parseCostUSD(c.String)
		if err != nil {
			return nil, err
		}
		if sum != nil {
			value = sum.plus(value)
		}
		sum = &value
	}
	if sum == nil {
		return nil, nil
	}
	text := sum.literal()
	return &text, nil
}
