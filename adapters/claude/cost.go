package claude

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"math/big"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/Shiftuia/faro/contract"
)

const (
	// ledgerDir holds, in the account home beside the CLI's sessions, the last
	// cumulative cost each session reported. It lives as long as a session can be
	// resumed.
	ledgerDir = "faro-session-costs"
	// The bounds of a cost literal: the record's length, and exponents and decimal
	// places far beyond any price.
	maxCostBytes    = 32
	maxCostExponent = 20
	maxCostPlaces   = 40
)

// ledger turns the CLI's cumulative cost of a session into the charge of one
// process. The reader of the records adds the charges up, so they must not
// overlap, also across the runs that resume one session.
type ledger struct {
	path string
	// before is what the session had cost when the process started, nil when that
	// is unknown.
	before *big.Rat
}

// openLedger reads where a session's cost stands. A session that starts has cost
// nothing, and says so on disk at once: if its process dies before it reports,
// the next one that resumes it is charged for both.
func openLedger(home, session string, fresh bool) ledger {
	sum := sha256.Sum256([]byte(session))
	out := ledger{path: filepath.Join(home, ledgerDir, hex.EncodeToString(sum[:]))}
	if fresh {
		out.before = new(big.Rat)
		// A mark that cannot be written leaves a later resume's charge unknown.
		_ = out.write("0")
		return out
	}
	if raw, err := os.ReadFile(out.path); err == nil {
		out.before, _ = amount(string(raw))
	}
	return out
}

// charge records the session's new total and returns what this process added to
// it. It is nil, unknown, when the total cannot be read, the start is unknown, the
// total went down, or the total cannot be recorded: a charge counted twice would
// be worse than one left to the next process.
func (l ledger) charge(literal string) *contract.Decimal {
	total, ok := amount(literal)
	if !ok || (l.before != nil && total.Cmp(l.before) < 0) {
		return nil
	}
	if l.write(literal) != nil || l.before == nil {
		return nil
	}
	return decimal(new(big.Rat).Sub(total, l.before))
}

func (l ledger) write(literal string) (err error) {
	if err := os.Mkdir(filepath.Dir(l.path), 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(l.path), ".tmp-*")
	if err != nil {
		return err
	}
	_, err = tmp.WriteString(literal)
	if err = errors.Join(err, tmp.Sync(), tmp.Close()); err == nil {
		err = os.Rename(tmp.Name(), l.path)
	}
	if err != nil {
		return errors.Join(err, os.Remove(tmp.Name()))
	}
	return nil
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
