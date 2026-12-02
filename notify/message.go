package notify

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/Shiftuia/faro/contract"
)

// Message is one notification ready for a Notifier port to send: a chat
// message of a target, with the gate or task it concerns, if any.
type Message struct {
	ID             contract.UUID
	Target         string
	Kind           contract.NotificationTemplate
	Title, Body    string
	TaskID, GateID *contract.UUID
}

// Failure is a Notifier adapter's answer to a send it could not complete.
type Failure struct {
	Code   contract.EventPayloadCommandFinishedErrorCode
	Detail string
}

func (f *Failure) Error() string { return string(f.Code) + ": " + f.Detail }

// maxMessageRunes bounds a rendered message (title, newline, body).
const maxMessageRunes = 2000

// Gate is what RenderGateOpened needs of a gate and its task, read fresh by the
// caller: the gate itself does not change once answered, and a notification
// renders only an open one.
type Gate struct {
	ID            contract.UUID
	TaskTitle     string
	Stage         contract.Key
	Kind          contract.GateKind
	Question      string
	Options       []contract.Option
	DefaultOption contract.Key
	FailureClass  *contract.FailureClass
	Source        contract.ContextSource
}

// RenderGateOpened renders what the owner needs to answer a gate: kept parts
// (stage, failure class and source, the per-option answer commands and the
// default) first, then as much of the free-text question as still fits.
func RenderGateOpened(g Gate) (title, body string) {
	title = fmt.Sprintf("%s: %s", g.Kind, g.TaskTitle)
	var before strings.Builder
	fmt.Fprintf(&before, "stage %s\n", g.Stage)
	if g.FailureClass != nil {
		fmt.Fprintf(&before, "%s (%s)\n", *g.FailureClass, g.Source)
	}
	var after strings.Builder
	for _, o := range g.Options {
		fmt.Fprintf(&after, "\n%s: faro gate answer %s %s", o.Label, g.ID, o.ID)
	}
	fmt.Fprintf(&after, "\ndefault: %s", g.DefaultOption)
	body = clip(title, before.String(), g.Question, after.String())
	return title, body
}

// Alert is what RenderAlert needs of an alert's open condition, read fresh by
// the caller: a clearing reads the alert row for the kind and subject its own
// payload does not carry.
type Alert struct {
	Kind     contract.AlertKind
	Subject  string
	Severity contract.EventPayloadAlertRaisedSeverity
	Cleared  bool
}

// RenderAlert renders an alert's kind, subject and severity, or that it cleared.
func RenderAlert(a Alert) (title, body string) {
	title = fmt.Sprintf("%s: %s", a.Kind, a.Subject)
	state := string(a.Severity)
	if a.Cleared {
		state = "cleared"
	}
	body = clip(title, "subject "+a.Subject+"\n", state, "")
	return title, body
}

// BrokerEvent is what RenderBrokerEvent needs of an imported one-shot broker
// warning or alert.
type BrokerEvent struct {
	HostID   string
	Severity contract.BrokerEventRefSeverity
}

// RenderBrokerEvent renders an imported broker event's host and severity.
func RenderBrokerEvent(b BrokerEvent) (title, body string) {
	title = fmt.Sprintf("broker_event: %s", b.Severity)
	return title, fmt.Sprintf("host %s\n%s", b.HostID, b.Severity)
}

// SwitchExpired is what RenderSwitchExpired needs of the switch that expired
// back to its default.
type SwitchExpired struct {
	Kind contract.SwitchKind
}

// RenderSwitchExpired renders which switch expired back to its default.
func RenderSwitchExpired(s SwitchExpired) (title, body string) {
	title = fmt.Sprintf("switch_expired: %s", s.Kind)
	return title, fmt.Sprintf("switch %s expired back to its default", s.Kind)
}

// clip assembles before, freeText and after, cutting freeText on a rune
// boundary so title, a newline and the result together stay within
// maxMessageRunes; before and after are kept whole.
func clip(title, before, freeText, after string) string {
	fixed := utf8.RuneCountInString(title) + 1 + utf8.RuneCountInString(before) + utf8.RuneCountInString(after)
	budget := max(maxMessageRunes-fixed, 0)
	r := []rune(freeText)
	if len(r) > budget {
		freeText = string(r[:budget])
	}
	return before + freeText + after
}
