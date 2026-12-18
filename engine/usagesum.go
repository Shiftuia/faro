package engine

import (
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/money"
)

// usageSum adds invocation usage exactly. Cost and reasoning tokens stay null
// when no invocation reported them.
type usageSum struct {
	total contract.Usage
	cost  *money.Decimal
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
	value, err := money.Parse(string(*u.CostUSD))
	if err != nil {
		return err
	}
	if s.cost != nil {
		value = s.cost.Plus(value)
	}
	s.cost = &value
	return nil
}

func (s *usageSum) usage() (contract.Usage, error) {
	out := s.total
	if s.cost == nil {
		return out, nil
	}
	text, err := s.cost.Literal()
	if err != nil {
		return out, err
	}
	literal := contract.Decimal(text)
	out.CostUSD = &literal
	return out, nil
}
