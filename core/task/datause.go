package task

import "github.com/Shiftuia/faro/contract"

// dataUseRank orders the third-party data terms of a model, least to most permissive: none, retains,
// trains (ADR 0037). The switch is exhaustive, so a new term cannot ship without its rank.
func dataUseRank(d contract.DataUse) int {
	switch d {
	case contract.DataUseNone:
		return 0
	case contract.DataUseRetains:
		return 1
	case contract.DataUseTrains:
		return 2
	}
	return 3
}

// within reports whether a candidate may run for a task whose ceiling is ceiling: a candidate that
// declares no data_use runs under its account's own paid terms and always may; any other needs a
// ceiling at least as permissive as its terms, and a nil ceiling allows paid routes only (ADR 0037).
func within(c contract.Candidate, ceiling *contract.DataUse) bool {
	if c.DataUse == nil {
		return true
	}
	return ceiling != nil && dataUseRank(*c.DataUse) <= dataUseRank(*ceiling)
}

// CandidatesWithin splits cands, in order, into those a task with the given data-use ceiling may use
// and those above it. Admission and the limit failover both call it, so they cannot disagree.
func CandidatesWithin(cands []contract.Candidate, ceiling *contract.DataUse) (inside, above []contract.Candidate) {
	inside, above = []contract.Candidate{}, []contract.Candidate{}
	for _, c := range cands {
		if within(c, ceiling) {
			inside = append(inside, c)
		} else {
			above = append(above, c)
		}
	}
	return inside, above
}

// JointDataUse is the ceiling a task over several repos obeys: the strictest of theirs. A repo with no
// ceiling allows paid routes only and so makes the joint one nil, as does no repo at all.
func JointDataUse(ceilings []*contract.DataUse) *contract.DataUse {
	if len(ceilings) == 0 {
		return nil
	}
	var joint *contract.DataUse
	for i, c := range ceilings {
		switch {
		case c == nil:
			return nil
		case i == 0 || dataUseRank(*c) < dataUseRank(*joint):
			joint = c
		}
	}
	d := *joint
	return &d
}
