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
	// Seq is the concerning task's seq, set for every task notification.
	Seq *contract.Seq
	// TaskEnd is set exactly for a task_ended notification.
	TaskEnd *contract.TaskEnd
	// NotifyRef is the concerning task's notify_ref, set when the task has one.
	NotifyRef *contract.NotifyRef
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
		fmt.Fprintf(&after, "\n%s: %s", o.Label, AnswerCommand(g.Kind, string(g.ID), o.ID))
	}
	fmt.Fprintf(&after, "\ndefault: %s", g.DefaultOption)
	body = clip(title, before.String(), g.Question, after.String())
	return title, body
}

// AnswerCommand is the copy-paste command that answers a gate with option. The
// gate kind table owns which option takes seconds (the CLI refuses it without
// the flag) or a note, so the hint carries a placeholder for exactly those.
func AnswerCommand(kind contract.GateKind, gateID string, option contract.Key) string {
	cmd := "faro gate answer " + gateID + " " + string(option)
	if spec, ok := contract.GateKindTable(kind); ok {
		for _, fo := range spec.FixedOptions {
			if fo.ID != option {
				continue
			}
			if fo.NeedsExtendBudgetS {
				cmd += " --extend-budget-s <seconds>"
			}
			if fo.NeedsReason {
				cmd += " --reason <note>"
			}
		}
	}
	return cmd
}

// Alert is what RenderAlert needs of an alert's open condition, read fresh by
// the caller: a clearing reads the alert row for the kind and subject its own
// payload does not carry.
type Alert struct {
	Kind     contract.AlertKind
	Subject  string
	Severity contract.EventPayloadAlertRaisedSeverity
	// Detail is what a raise says beyond the subject; a clearing carries none.
	Detail  string
	Cleared bool
}

// RenderAlert renders an alert's kind, subject, severity and detail, or that it cleared.
func RenderAlert(a Alert) (title, body string) {
	title = fmt.Sprintf("%s: %s", a.Kind, a.Subject)
	state := string(a.Severity)
	if a.Cleared {
		state = "cleared"
	}
	detail := ""
	if a.Detail != "" {
		detail = "\n" + a.Detail
	}
	body = clip(title, "subject "+a.Subject+"\n"+state, detail, "")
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

// Halt is what RenderHalt needs of an operator switch that turned the halt on or off.
type Halt struct {
	On     bool
	Actor  string
	Reason string
}

// RenderHalt renders the emergency stop going on or off, with who did it and why.
func RenderHalt(h Halt) (title, body string) {
	title = "halt: off"
	if h.On {
		title = "halt: on"
	}
	return title, clip(title, "set by "+h.Actor+"\nreason: ", h.Reason, "")
}

// TaskEnded is what RenderTaskEnded needs to report a task's end.
type TaskEnded struct {
	TaskID contract.UUID
	Seq    contract.Seq
	End    contract.TaskEnd
}

// outRefPrefix starts the ref of a run's recorded output. An end that names one (a spent bound's, common.v1
// outcome.delivery_ref) left work `faro task resume` can continue.
const outRefPrefix = "refs/faro/out/"

// RenderTaskEnded renders a task's end: its title, seq, work type, outcome,
// delivery ref, failure class, cost, duration, the resume that continues it when
// it recorded work, and the command that shows it.
func RenderTaskEnded(e TaskEnded) (title, body string) {
	title = fmt.Sprintf("%s: %s", e.End.Outcome.Code, e.End.Title)
	var b strings.Builder
	fmt.Fprintf(&b, "task %d %s\n", e.Seq, e.End.WorkType)
	fmt.Fprintf(&b, "outcome %s\n", e.End.Outcome.Code)
	if e.End.Outcome.DeliveryRef != nil {
		fmt.Fprintf(&b, "delivery %s\n", *e.End.Outcome.DeliveryRef)
	}
	if e.End.FailureClass != nil {
		fmt.Fprintf(&b, "failure %s\n", *e.End.FailureClass)
	}
	if e.End.CostUSD != nil {
		fmt.Fprintf(&b, "cost_usd %s\n", *e.End.CostUSD)
	}
	fmt.Fprintf(&b, "duration_s %d\n", e.End.DurationS)
	if ref := e.End.Outcome.DeliveryRef; ref != nil && strings.HasPrefix(*ref, outRefPrefix) {
		fmt.Fprintf(&b, "next: faro task resume #%d\n", e.Seq)
	}
	fmt.Fprintf(&b, "faro task show %s", e.TaskID)
	return title, b.String()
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
