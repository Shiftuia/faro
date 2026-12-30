// Package pricing is faro's one model catalog: the names of each model, the efforts each CLI takes for it, and
// the rule that derives an invocation's list-price estimate from its stored tokens and the price in force when it
// started. No estimate is stored: a corrected or added price re-prices history on the next read. Pure: no clock,
// no I/O.
package pricing

import (
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/money"
)

// dateLayout is the written form of a price's effective_from, a UTC date.
const dateLayout = "2006-01-02"

// maxRateBytes keeps every priced invocation and every sum of them inside a number literal (money.MaxLiteralBytes):
// a rate's digits times a token count must fit.
const maxRateBytes = 16

// rates are one price row's rates, each exact; nil is a class the row has no rate for.
type rates struct {
	input, output                    money.Decimal
	cacheRead, cacheWrite, reasoning *money.Decimal
}

// price is one dated row of a model.
type price struct {
	from  time.Time
	rates rates
}

// Catalog resolves model names and finds the price in force. The zero value is the empty catalog.
type Catalog struct {
	// names maps every id and alias to its canonical id.
	names map[contract.Key]contract.Key
	// prices holds each model's rows by effective_from, oldest first.
	prices map[contract.Key][]price
	// models are the catalog's models in file order.
	models []contract.ModelEntry
	// efforts holds, by canonical id, the efforts of each CLI the model states any for.
	efforts map[contract.Key]contract.CatalogModelEfforts
}

// New validates a catalog document and names the row of every refusal.
func New(c contract.ModelCatalog) (Catalog, error) {
	out := Catalog{
		names: map[contract.Key]contract.Key{}, prices: map[contract.Key][]price{},
		efforts: map[contract.Key]contract.CatalogModelEfforts{},
	}
	for i, m := range c.Models {
		if err := checkEfforts(m.Efforts); err != nil {
			return Catalog{}, errors.New("pricing: models[" + strconv.Itoa(i) + "] " + string(m.ID) + ": " + err.Error())
		}
		out.efforts[m.ID] = m.Efforts
		out.models = append(out.models, contract.ModelEntry{ID: m.ID, Family: m.Family, Label: m.Label})
		for _, name := range append([]contract.Key{m.ID}, m.Aliases...) {
			if owner, taken := out.names[name]; taken {
				return Catalog{}, errors.New("pricing: models[" + strconv.Itoa(i) + "] " + string(m.ID) + ": the name " + string(name) + " is already the id or alias of " + string(owner))
			}
			out.names[name] = m.ID
		}
	}
	known := map[contract.Key]bool{}
	for _, m := range c.Models {
		known[m.ID] = true
	}
	for i, p := range c.Prices {
		row, err := parsePrice(p, known)
		if err != nil {
			return Catalog{}, errors.New(priceRow(i, p) + err.Error())
		}
		if slices.ContainsFunc(out.prices[p.Model], func(o price) bool { return o.from.Equal(row.from) }) {
			return Catalog{}, errors.New(priceRow(i, p) + "a second price of the model on that date")
		}
		out.prices[p.Model] = append(out.prices[p.Model], row)
	}
	for _, rows := range out.prices {
		slices.SortFunc(rows, func(a, b price) int { return a.from.Compare(b.from) })
	}
	return out, nil
}

// checkEfforts holds a model's effort lists to the rules the schema leaves open.
func checkEfforts(efforts contract.CatalogModelEfforts) error {
	for _, cli := range slices.Sorted(maps.Keys(efforts)) {
		if !isKey(cli) {
			return errors.New("efforts: " + strconv.Quote(cli) + " is no cli key")
		}
		for i, e := range efforts[cli] {
			switch {
			case e == contract.EffortNone || !slices.Contains(contract.KnownEffortValues, e):
				return errors.New("efforts." + cli + ": " + strconv.Quote(string(e)) + " is no effort a list can hold")
			case slices.Contains(efforts[cli][:i], e):
				return errors.New("efforts." + cli + ": " + string(e) + " is listed twice")
			}
		}
	}
	return nil
}

// isKey is common.v1's key rule: 1..64 runes, no ASCII whitespace or control byte.
func isKey(s string) bool {
	if n := utf8.RuneCountInString(s); !utf8.ValidString(s) || n < 1 || n > 64 {
		return false
	}
	return !strings.ContainsFunc(s, func(r rune) bool { return r <= ' ' || r == 0x7f })
}

// Accepts reports whether cli takes effort for the model a route names. none passes no effort and so is always
// taken; a model the catalog does not hold, and a CLI its row does not name, state no restriction.
func (c Catalog) Accepts(cli contract.CLI, name contract.Key, effort contract.Effort) bool {
	id, ok := c.names[name]
	if !ok || effort == contract.EffortNone {
		return true
	}
	list, stated := c.efforts[id][string(cli)]
	return !stated || slices.Contains(list, effort)
}

// EffortFor is the effort a turn of cli on the model runs at when a route asks for effort: effort itself, or none
// where the pair does not take it.
func (c Catalog) EffortFor(cli contract.CLI, name contract.Key, effort contract.Effort) contract.Effort {
	if c.Accepts(cli, name, effort) {
		return effort
	}
	return contract.EffortNone
}

// priceRow names a price row in an error: its position, model and date.
func priceRow(i int, p contract.CatalogPrice) string {
	return "pricing: prices[" + strconv.Itoa(i) + "] " + string(p.Model) + " " + p.EffectiveFrom + ": "
}

func parsePrice(p contract.CatalogPrice, known map[contract.Key]bool) (price, error) {
	if !known[p.Model] {
		return price{}, errors.New("the model is no id in models (an alias is not one)")
	}
	from, err := time.ParseInLocation(dateLayout, p.EffectiveFrom, time.UTC)
	if err != nil {
		return price{}, errors.New("effective_from is no YYYY-MM-DD date")
	}
	if !isHTTPS(p.Source) {
		return price{}, errors.New("source is no https URL")
	}
	if strings.TrimSpace(p.Note) == "" {
		return price{}, errors.New("note is empty")
	}
	r := rates{}
	if r.input, err = parseRate("input", string(p.USDPerMtok.Input)); err != nil {
		return price{}, err
	}
	if r.output, err = parseRate("output", string(p.USDPerMtok.Output)); err != nil {
		return price{}, err
	}
	for _, opt := range []struct {
		class string
		from  *contract.PriceRate
		into  **money.Decimal
	}{
		{"cache_read", p.USDPerMtok.CacheRead, &r.cacheRead},
		{"cache_write", p.USDPerMtok.CacheWrite, &r.cacheWrite},
		{"reasoning", p.USDPerMtok.Reasoning, &r.reasoning},
	} {
		if opt.from == nil {
			continue
		}
		d, err := parseRate(opt.class, string(*opt.from))
		if err != nil {
			return price{}, err
		}
		*opt.into = &d
	}
	return price{from: from, rates: r}, nil
}

// isHTTPS is a deliberately small check, the core having no URL parser: the https scheme and a host.
func isHTTPS(text string) bool {
	rest, ok := strings.CutPrefix(text, "https://")
	return ok && rest != "" && rest[0] != '/' && !strings.ContainsAny(rest, " \t\r\n")
}

func parseRate(class, text string) (money.Decimal, error) {
	if len(text) > maxRateBytes {
		return money.Decimal{}, errors.New(class + " rate " + strconv.Quote(text) + " is longer than " + strconv.Itoa(maxRateBytes) + " characters")
	}
	d, err := money.Parse(text)
	if err != nil {
		return money.Decimal{}, errors.New(class + " rate " + strconv.Quote(text) + " is no non-negative decimal")
	}
	return d, nil
}

// Resolve gives the canonical id of an id or alias, by exact match.
func (c Catalog) Resolve(name contract.Key) (contract.Key, bool) {
	id, ok := c.names[name]
	return id, ok
}

// Family is the family of the model an id or alias names.
func (c Catalog) Family(name contract.Key) (contract.Key, bool) {
	id, ok := c.names[name]
	for _, m := range c.models {
		if ok && m.ID == id {
			return m.Family, true
		}
	}
	return "", false
}

// Models are the catalog's models, id, family and label, in file order.
func (c Catalog) Models() []contract.ModelEntry { return slices.Clone(c.models) }

// ModelName is the name an invocation's estimate and groupings use: the model the CLI reported, else the route's.
// A reported name that does not resolve never falls back to the route's.
func ModelName(routeModel contract.Key, inv contract.Invocation) contract.Key {
	if inv.ModelReported != nil && *inv.ModelReported != "" {
		return *inv.ModelReported
	}
	return routeModel
}

// priceAt is the model's row with the greatest effective_from at or before the instant.
func (c Catalog) priceAt(id contract.Key, at time.Time) (rates, bool) {
	rows := c.prices[id]
	for i := len(rows) - 1; i >= 0; i-- {
		if !rows[i].from.After(at) {
			return rows[i].rates, true
		}
	}
	return rates{}, false
}

// Estimate derives one invocation's list price from its tokens and the price in force at its start.
func (c Catalog) Estimate(routeModel contract.Key, inv contract.Invocation) contract.CostEstimate {
	name := ModelName(routeModel, inv)
	id, ok := c.Resolve(name)
	if !ok {
		return unpriced(name, contract.UnpricedModelReasonUnresolved)
	}
	started, err := time.ParseInLocation(time.RFC3339Nano, string(inv.StartedAt), time.UTC)
	if err != nil {
		return unpriced(name, contract.UnpricedModelReasonNoPrice)
	}
	r, ok := c.priceAt(id, started.UTC())
	if !ok {
		return unpriced(name, contract.UnpricedModelReasonNoPrice)
	}
	u := inv.Usage
	output, reasoning := u.OutputTokens, 0
	if r.reasoning != nil && u.ReasoningTokens != nil {
		// reasoning_tokens is part of output_tokens.
		reasoning = min(*u.ReasoningTokens, output)
		output -= reasoning
	}
	total := r.input.Times(u.InputTokens, 6).Plus(r.output.Times(output, 6))
	lower := u.Partial
	for _, class := range []struct {
		rate   *money.Decimal
		tokens int
	}{{r.cacheRead, u.CacheReadTokens}, {r.cacheWrite, u.CacheWriteTokens}, {r.reasoning, reasoning}} {
		switch {
		case class.tokens == 0:
		case class.rate == nil:
			lower = true
		default:
			total = total.Plus(class.rate.Times(class.tokens, 6))
		}
	}
	return priced(total, lower)
}

func priced(total money.Decimal, lower bool) contract.CostEstimate {
	text, err := total.Literal()
	if err != nil {
		// shortcut: unreachable while a rate is at most maxRateBytes long; refuse by dropping the figure, not
		// guessing it, and mark it a lower bound.
		return contract.CostEstimate{LowerBound: true, Unpriced: []contract.UnpricedModel{}}
	}
	usd := contract.Decimal(text)
	return contract.CostEstimate{USD: &usd, LowerBound: lower, Unpriced: []contract.UnpricedModel{}}
}

func unpriced(name contract.Key, reason contract.UnpricedModelReason) contract.CostEstimate {
	return contract.CostEstimate{Unpriced: []contract.UnpricedModel{{Name: name, Reason: reason}}}
}

// Sum adds estimates exactly: usd is the sum of the priced parts, null when none was priced; the result is a
// lower bound when any part is, or when a part is unpriced while usd is not null. unpriced lists each distinct
// name and reason once, by name then reason.
func Sum(parts ...contract.CostEstimate) contract.CostEstimate {
	total, any, lower, missing := money.Zero(), false, false, false
	list := []contract.UnpricedModel{}
	for _, p := range parts {
		lower = lower || p.LowerBound
		for _, m := range p.Unpriced {
			if !slices.Contains(list, m) {
				list = append(list, m)
			}
		}
		if p.USD == nil {
			missing = true
			continue
		}
		d, err := money.Parse(string(*p.USD))
		if err != nil {
			// A part this package wrote always parses; one that does not is not counted as priced.
			missing = true
			continue
		}
		total, any = total.Plus(d), true
	}
	slices.SortFunc(list, func(a, b contract.UnpricedModel) int {
		if c := strings.Compare(string(a.Name), string(b.Name)); c != 0 {
			return c
		}
		return strings.Compare(string(a.Reason), string(b.Reason))
	})
	if !any {
		return contract.CostEstimate{Unpriced: list}
	}
	out := priced(total, lower || missing)
	out.Unpriced = list
	return out
}
