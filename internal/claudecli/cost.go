package claudecli

import (
	"math/big"
	"strconv"
	"strings"

	"github.com/Shiftuia/faro/contract"
)

// The bounds of a cost literal: the record's length, and exponents and decimal
// places far beyond any price.
const (
	maxCostBytes    = 32
	maxCostExponent = 20
	maxCostPlaces   = 40
)

// StartingCost is what a session had cost before a process, nil when that is
// unknown. A session that starts has cost nothing; one that is resumed stands at
// the total the job carries.
func StartingCost(session contract.AgentSpecSession, fresh bool) *big.Rat {
	if fresh {
		return new(big.Rat)
	}
	if session.PreviousTotalCostUSD == nil {
		return nil
	}
	if before, ok := amount(string(*session.PreviousTotalCostUSD)); ok {
		return before
	}
	return nil
}

// Charge reads the cumulative cost the CLI reported for a session and returns it
// with what the process added to it. Both are nil for a total that cannot be
// read. The change alone is nil when the start is unknown or the total went down:
// the reader of the records adds the changes up, so none may be a guess.
func Charge(before *big.Rat, literal string) (total, change *contract.Decimal) {
	now, ok := amount(literal)
	if !ok {
		return nil, nil
	}
	reported := contract.Decimal(literal)
	if before == nil || now.Cmp(before) < 0 {
		return &reported, nil
	}
	return &reported, decimal(new(big.Rat).Sub(now, before))
}

// amount reads a non-negative JSON number literal exactly.
func amount(literal string) (*big.Rat, bool) {
	if literal == "" || len(literal) > maxCostBytes || literal[0] < '0' || literal[0] > '9' ||
		strings.Trim(literal, "0123456789.eE+-") != "" {
		return nil, false
	}
	// An unbounded exponent would be expanded digit by digit.
	if i := strings.IndexAny(literal, "eE"); i >= 0 {
		exponent, err := strconv.Atoi(literal[i+1:])
		if err != nil || exponent > maxCostExponent || exponent < -maxCostExponent {
			return nil, false
		}
	}
	return new(big.Rat).SetString(literal)
}

// decimal writes an amount with a finite decimal expansion in full, nil when it
// does not fit a record.
func decimal(value *big.Rat) *contract.Decimal {
	scale, ten := big.NewInt(1), big.NewInt(10)
	for places := range maxCostPlaces + 1 {
		if new(big.Int).Rem(scale, value.Denom()).Sign() == 0 {
			out := contract.Decimal(value.FloatString(places))
			if len(out) > maxCostBytes {
				return nil
			}
			return &out
		}
		scale.Mul(scale, ten)
	}
	return nil
}
