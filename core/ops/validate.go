package ops

import (
	"errors"
	"time"
	"unicode/utf8"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/task"
)

func validateApplyArgs(s State, in task.Input, ids task.IDSource) (time.Time, error) {
	if ids == nil {
		return time.Time{}, errors.New("ops: nil IDSource")
	}
	if !validActorKind(in.Event.Actor.Kind) {
		return time.Time{}, errors.New("ops: unknown actor kind " + string(in.Event.Actor.Kind))
	}
	if in.Event.CausationKind != nil && !validCausationKind(*in.Event.CausationKind) {
		return time.Time{}, errors.New("ops: unknown causation kind " + string(*in.Event.CausationKind))
	}
	inTS, err := parseUTC(in.Event.Ts)
	if err != nil {
		return time.Time{}, err
	}
	if err := validateState(s); err != nil {
		return time.Time{}, err
	}
	return inTS, nil
}

func validateState(s State) error {
	type switchKey struct {
		kind    contract.SwitchKind
		subject string
	}
	activeByKey := make(map[switchKey]bool)
	for _, sw := range s.Switches {
		if !validSwitchKind(sw.Kind) {
			return errors.New("ops: unknown switch kind in state " + string(sw.Kind))
		}
		if !ValidSwitch(sw.Kind, sw.Subject, sw.Value) {
			return errors.New("ops: invalid switch value or subject in state")
		}
		createdTS, err := parseUTC(sw.CreatedAt)
		if err != nil {
			return err
		}
		if sw.ExpiresAt != nil {
			if _, err := parseUTC(*sw.ExpiresAt); err != nil {
				return err
			}
		}
		if sw.SupersededAt != nil {
			supTS, err := parseUTC(*sw.SupersededAt)
			if err != nil {
				return err
			}
			if supTS.Before(createdTS) {
				return errors.New("ops: switch superseded_at before created_at")
			}
		} else {
			key := switchKey{sw.Kind, sw.Subject}
			if activeByKey[key] {
				return errors.New("ops: multiple active switches for kind " + string(sw.Kind))
			}
			activeByKey[key] = true
		}
	}
	type alertKey struct {
		kind    contract.AlertKind
		subject string
	}
	seenAlerts := make(map[alertKey]bool, len(s.Alerts))
	for k, a := range s.Alerts {
		if a.AlertID != k {
			return errors.New("ops: alert map key does not match alert_id")
		}
		if !validAlertKind(a.Kind) {
			return errors.New("ops: unknown alert kind in state " + string(a.Kind))
		}
		if !validAlertSeverity(a.Severity) {
			return errors.New("ops: unknown alert severity in state " + string(a.Severity))
		}
		if !validText(a.Subject, false, 1, subjectMaxRunes) {
			return errors.New("ops: invalid alert subject in state")
		}
		ak := alertKey{kind: a.Kind, subject: a.Subject}
		if seenAlerts[ak] {
			return errors.New("ops: duplicate open alert condition in state")
		}
		seenAlerts[ak] = true
	}
	return nil
}

// ValidSwitch is the one rule of a switch row, shared with core/queue: pause takes 0 off, 1 no claims
// or 2 halt; agent_slots an optional override; account_off and cli_off 0 or 1 and a subject; the
// global kinds no subject.
func ValidSwitch(kind contract.SwitchKind, subject string, value *int) bool {
	switch kind {
	case contract.SwitchKindPause:
		return subject == "" && value != nil && *value >= 0 && *value <= 2
	case contract.SwitchKindAgentSlots:
		return subject == "" && (value == nil || (*value >= 0 && *value <= switchSlotsMax))
	case contract.SwitchKindAccountOff, contract.SwitchKindCLIOff:
		return subject != "" && value != nil && (*value == 0 || *value == 1)
	default:
		return false
	}
}

func validText(s string, allowLineBreaks bool, minRunes, maxRunes int) bool {
	if !utf8.ValidString(s) {
		return false
	}
	n := 0
	for _, r := range s {
		n++
		if n > maxRunes {
			return false
		}
		if r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			return false
		}
		if r < 0x20 {
			if allowLineBreaks && (r == '\t' || r == '\n' || r == '\r') {
				continue
			}
			return false
		}
	}
	return n >= minRunes
}

func validActorKind(k contract.ActorKind) bool {
	switch k {
	case contract.ActorKindHuman, contract.ActorKindAgent,
		contract.ActorKindSystem, contract.ActorKindExternal:
		return true
	default:
		return false
	}
}

func validCausationKind(k contract.EventRecordCausationKind) bool {
	switch k {
	case contract.EventRecordCausationKindCommand, contract.EventRecordCausationKindEvent:
		return true
	default:
		return false
	}
}

func validSwitchKind(k contract.SwitchKind) bool {
	switch k {
	case contract.SwitchKindPause, contract.SwitchKindAgentSlots, contract.SwitchKindAccountOff, contract.SwitchKindCLIOff:
		return true
	default:
		return false
	}
}

func validSwitchCause(c contract.EventPayloadSwitchSetCause) bool {
	switch c {
	case contract.EventPayloadSwitchSetCauseOperator, contract.EventPayloadSwitchSetCauseExpired:
		return true
	default:
		return false
	}
}

// validAlertKind enforces common.v1 $defs/alert_kind: open, the key rule
// applies. Whether k is registered is the store's job.
func validAlertKind(k contract.AlertKind) bool {
	return validKey(string(k))
}

// validKey enforces common.v1 $defs/key: 1..64 valid UTF-8 runes with no
// ASCII whitespace or control bytes (0x00..0x20, 0x7F), checked byte by byte
// (no regex, INV-2).
func validKey(s string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	n := utf8.RuneCountInString(s)
	if n < 1 || n > 64 {
		return false
	}
	for i := range len(s) {
		b := s[i]
		if b <= 0x20 || b == 0x7f {
			return false
		}
	}
	return true
}

func validAlertSeverity(s contract.EventPayloadAlertRaisedSeverity) bool {
	switch s {
	case contract.EventPayloadAlertRaisedSeverityWarning, contract.EventPayloadAlertRaisedSeverityAlert:
		return true
	default:
		return false
	}
}

func validCommandErrorCode(c contract.EventPayloadCommandFinishedErrorCode) bool {
	switch c {
	case contract.EventPayloadCommandFinishedErrorCodeTimeout,
		contract.EventPayloadCommandFinishedErrorCodeUnavailable,
		contract.EventPayloadCommandFinishedErrorCodeRejected,
		contract.EventPayloadCommandFinishedErrorCodeInternal:
		return true
	default:
		return false
	}
}

func isASCIIDigit(c byte) bool { return c >= '0' && c <= '9' }

func isValidUTCTimestamp(s string) bool {
	if len(s) < 20 || s[4] != '-' || s[7] != '-' || s[10] != 'T' || s[13] != ':' || s[16] != ':' || s[len(s)-1] != 'Z' {
		return false
	}
	for _, i := range []int{0, 1, 2, 3, 5, 6, 8, 9, 11, 12, 14, 15, 17, 18} {
		if !isASCIIDigit(s[i]) {
			return false
		}
	}
	if s[0] == '0' && s[1] == '0' && s[2] == '0' && s[3] == '0' {
		return false
	}
	fracEnd := len(s) - 1
	if fracEnd > 19 {
		fracLen := fracEnd - 20
		if s[19] != '.' || fracLen < 1 || fracLen > 9 {
			return false
		}
		for i := 20; i < fracEnd; i++ {
			if !isASCIIDigit(s[i]) {
				return false
			}
		}
	}
	return true
}

func parseUTC(ts contract.Timestamp) (time.Time, error) {
	s := string(ts)
	if !isValidUTCTimestamp(s) {
		return time.Time{}, errors.New("ops: invalid UTC timestamp " + s)
	}
	t, err := time.ParseInLocation(time.RFC3339Nano, s, time.UTC)
	if err != nil {
		return time.Time{}, errors.New("ops: invalid timestamp " + s)
	}
	if t.Year() < 1 || t.Year() > 9999 {
		return time.Time{}, errors.New("ops: timestamp out of contract range " + s)
	}
	return t, nil
}

func formatUTC(t time.Time) contract.Timestamp {
	return contract.Timestamp(t.UTC().Format(canonicalUTCLayout))
}

func addSecondsChecked(base time.Time, secs int) (contract.Timestamp, error) {
	if secs < 0 {
		return "", errors.New("ops: negative duration seconds")
	}
	if base.Before(minContractTS) || base.After(maxContractTS) {
		return "", errors.New("ops: base timestamp outside contract range")
	}
	maxDelta := maxContractTS.Unix() - base.Unix()
	delta := int64(secs)
	if delta > maxDelta || (delta == maxDelta && base.Nanosecond() > 0) {
		return "", errors.New("ops: computed timestamp exceeds contract range")
	}
	out := base
	rem := delta
	for rem > maxDurationStepS {
		out = out.Add(time.Duration(maxDurationStepS) * time.Second)
		rem -= maxDurationStepS
	}
	out = out.Add(time.Duration(rem) * time.Second)
	if out.Before(minContractTS) || out.After(maxContractTS) {
		return "", errors.New("ops: computed timestamp outside contract range")
	}
	return formatUTC(out), nil
}
