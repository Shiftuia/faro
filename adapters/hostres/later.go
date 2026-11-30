package hostres

import (
	"bytes"
	"encoding/json"
	"slices"
	"strconv"

	wire "github.com/Shiftuia/hostres/contractv1"
)

const leaseSchema = "lease.schema.json"

// knownStates are the lease states of the pinned contract.
var knownStates = []wire.LeaseState{
	wire.LeaseStateQueued, wire.LeaseStateGranted, wire.LeaseStateDraining, wire.LeaseStateReleased,
	wire.LeaseStateExpired, wire.LeaseStateCancelled, wire.LeaseStateTimedOut, wire.LeaseStateRejected,
	wire.LeaseStateRevoked,
}

// decodeReply decodes a reply of the pinned schema, ignoring unknown fields.
func decodeReply(schema string, raw []byte) (any, error) {
	decoded, err := wire.DecodeLenient(schema, raw)
	if err != nil && schema == leaseSchema {
		if later, ok := laterState(raw); ok {
			return later, nil
		}
	}
	return decoded, err
}

// laterState reads a lease view naming a state this pin does not know, which the
// pinned decoder refuses. The view is read only if it is valid as a view of some
// known state in every other respect, and it keeps the state it came with.
func laterState(raw []byte) (*wire.LeaseView, bool) {
	start, end, state, ok := stateSpan(raw)
	if !ok || slices.Contains(knownStates, state) {
		return nil, false
	}
	for _, known := range knownStates {
		candidate := slices.Concat(raw[:start], []byte(strconv.Quote(string(known))), raw[end:])
		decoded, err := wire.DecodeLenient(leaseSchema, candidate)
		if view, isView := decoded.(*wire.LeaseView); err == nil && isView {
			view.State = state
			return view, true
		}
	}
	return nil, false
}

// stateSpan finds the value of the top-level state member of raw.
func stateSpan(raw []byte) (start, end int, state wire.LeaseState, ok bool) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if opening, err := dec.Token(); err != nil || opening != json.Delim('{') {
		return 0, 0, "", false
	}
	for dec.More() {
		name, err := dec.Token()
		var value json.RawMessage
		if err != nil || dec.Decode(&value) != nil {
			return 0, 0, "", false
		}
		if name != "state" {
			continue
		}
		if json.Unmarshal(value, &state) != nil || state == "" {
			return 0, 0, "", false
		}
		end = int(dec.InputOffset())
		return end - len(value), end, state, true
	}
	return 0, 0, "", false
}
