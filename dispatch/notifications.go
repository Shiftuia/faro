package dispatch

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
	"github.com/Shiftuia/faro/notify"
	"github.com/Shiftuia/faro/store"
)

// Notifier sends one rendered message through a chat tool and returns the
// adapter's reference to it, or a *notify.Failure naming why it could not.
type Notifier interface {
	Send(ctx context.Context, m notify.Message) (string, error)
}

// NotifyWriter is the writer port Notifications claims attempts and submits
// their outcome through; *engine.Engine satisfies it.
type NotifyWriter interface {
	ClaimCommandAttempt(ctx context.Context, id string, seen int64, now string) (int64, error)
	Submit(ctx context.Context, input contract.EventRecord) error
}

// notificationsActor names the process that renders and sends notifications,
// distinct from the worker that reports stage runs.
var notificationsActor = contract.Actor{Kind: contract.ActorKindSystem, ID: "engine"}

// Notifications sends due send_notification commands one at a time in seq
// order: claim through the writer, send, then submit the command.finished
// (INV-16), so a crash after the claim but before the record sends the
// message again (X-54 residual).
type Notifications struct {
	db  *sql.DB
	w   NotifyWriter
	n   Notifier
	cfg contract.Config
	now func() time.Time
}

// NewNotifications builds Notifications over db, claiming and recording
// through w and sending through n.
func NewNotifications(db *sql.DB, w NotifyWriter, n Notifier, cfg contract.Config, now func() time.Time) *Notifications {
	return &Notifications{db: db, w: w, n: n, cfg: cfg, now: now}
}

// Once claims and sends every due send_notification row. The due rows and the
// per-template last-sent times are both read once at the start of the pass
// (rows are read in full before any claim, so no read holds a connection the
// writer needs), then each row is skipped without claiming, sent, or left for
// a retry queued elsewhere; a send within the pass updates its template's
// last-sent time so a burst of due rows of one template still spreads out one
// interval apart (gate_opened stays exempt).
func (s *Notifications) Once(ctx context.Context) error {
	now, err := store.CanonicalTS(s.now().UTC().Format(time.RFC3339Nano))
	if err != nil {
		return err
	}
	nowTime, err := time.Parse(time.RFC3339Nano, now)
	if err != nil {
		return err
	}
	q := store.New(s.db)
	due, err := q.DueNotifications(ctx, now)
	if err != nil {
		return fmt.Errorf("dispatch: due notifications: %w", err)
	}
	sentAt, err := q.LastSentNotificationAt(ctx)
	if err != nil {
		return fmt.Errorf("dispatch: last sent notifications: %w", err)
	}
	lastSent := make(map[string]time.Time, len(sentAt))
	for _, r := range sentAt {
		at, err := time.Parse(time.RFC3339Nano, r.At)
		if err != nil {
			return fmt.Errorf("dispatch: last sent %s: %w", r.Template, err)
		}
		lastSent[r.Template] = at
	}
	interval := time.Duration(s.cfg.Notify.PerKindMinIntervalS) * time.Second
	for _, row := range due {
		decoded, err := decode.Decode("faro/command.v1#/$defs/payload/send_notification", []byte(row.PayloadJson))
		if err != nil {
			return fmt.Errorf("dispatch: command %s payload: %w", row.ID, err)
		}
		payload := *decoded.(*contract.CommandPayloadSendNotification)
		if payload.Template != contract.NotificationTemplateGateOpened {
			if at, ok := lastSent[string(payload.Template)]; ok && nowTime.Sub(at) < interval {
				continue
			}
		}
		claimed, err := s.w.ClaimCommandAttempt(ctx, row.ID, row.Attempts, now)
		if err != nil {
			return fmt.Errorf("dispatch: claim %s: %w", row.ID, err)
		}
		if claimed != 1 {
			continue
		}
		ok, err := s.sendClaimed(ctx, q, row.ID, row.TaskID, row.Attempts+1, now, payload)
		if err != nil {
			return err
		}
		if ok && payload.Template != contract.NotificationTemplateGateOpened {
			lastSent[string(payload.Template)] = nowTime
		}
	}
	return nil
}

// Serve claims and sends due notifications in repeated passes, a second
// apart, until ctx ends. A failed pass is logged, never fatal: the next pass
// or the next daemon tries again.
func (s *Notifications) Serve(ctx context.Context) error {
	ticker := time.NewTicker(serveInterval)
	defer ticker.Stop()
	for {
		if err := s.Once(ctx); err != nil && ctx.Err() == nil {
			slog.WarnContext(ctx, "notifications_pass_failed", "error", err.Error())
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

// sendClaimed renders, sends and records the result of one claimed attempt,
// and reports whether the send succeeded.
func (s *Notifications) sendClaimed(
	ctx context.Context,
	q *store.Queries,
	id string,
	taskID sql.NullString,
	attempt int64,
	now string,
	payload contract.CommandPayloadSendNotification,
) (bool, error) {
	msg, err := s.render(ctx, q, payload)
	if err != nil {
		return false, err
	}
	ref, sendErr := s.n.Send(ctx, msg)
	finished := contract.EventPayloadCommandFinished{
		CommandID: contract.UUID(id), Kind: contract.EventPayloadCommandFinishedKindSendNotification,
	}
	if sendErr == nil {
		finished.Ok = true
		finished.Result = contract.NotificationResult{MessageRef: nonEmpty(ref)}
	} else {
		finished.Error = commandErrorOf(sendErr)
	}
	raw, err := json.Marshal(finished)
	if err != nil {
		return false, fmt.Errorf("dispatch: encode command.finished: %w", err)
	}
	var wirePayload contract.EventRecordPayload
	if err := json.Unmarshal(raw, &wirePayload); err != nil {
		return false, fmt.Errorf("dispatch: encode command.finished: %w", err)
	}
	causationKind := contract.EventRecordCausationKindCommand
	causationID := contract.UUID(id)
	attemptInt := int(attempt)
	ev := contract.EventRecord{
		Schema: "faro.event.v1", Kind: contract.EventKindCommandFinished, Ts: contract.Timestamp(now),
		Actor: notificationsActor, CausationID: &causationID, CausationKind: &causationKind,
		CausationAttempt: &attemptInt, Payload: wirePayload, TaskID: taskIDOf(taskID),
	}
	if err := s.w.Submit(ctx, ev); err != nil {
		return false, err
	}
	return sendErr == nil, nil
}

// taskIDOf is the command's task_id, carried onto its command.finished so a
// gate notification's attempts, outcomes and retries stay in the task's
// history.
func taskIDOf(id sql.NullString) *contract.UUID {
	if !id.Valid {
		return nil
	}
	u := contract.UUID(id.String)
	return &u
}

// nonEmpty is the adapter's message reference, null when it gives none.
func nonEmpty(ref string) *string {
	if ref == "" {
		return nil
	}
	return &ref
}

// commandErrorOf maps a Notifier's answer to the command.finished error: a
// *notify.Failure names its own code, a context deadline is a timeout,
// anything else internal with no detail to keep an adapter's own wording out
// of the stored event.
func commandErrorOf(err error) *contract.EventPayloadCommandFinishedError {
	var failure *notify.Failure
	switch {
	case errors.As(err, &failure):
		return &contract.EventPayloadCommandFinishedError{
			Code: failure.Code, Detail: label(failure.Detail), Retryable: failure.Code != contract.EventPayloadCommandFinishedErrorCodeRejected,
		}
	case errors.Is(err, context.DeadlineExceeded):
		return &contract.EventPayloadCommandFinishedError{Code: contract.EventPayloadCommandFinishedErrorCodeTimeout, Retryable: true}
	default:
		return &contract.EventPayloadCommandFinishedError{Code: contract.EventPayloadCommandFinishedErrorCodeInternal, Retryable: true}
	}
}

func label(s string) *contract.Label {
	if s == "" {
		return nil
	}
	l := contract.Label(s)
	return &l
}

// render reads the fresh facts a template's message needs and renders it
// through notify's pure functions.
func (s *Notifications) render(ctx context.Context, q *store.Queries, payload contract.CommandPayloadSendNotification) (notify.Message, error) {
	msg := notify.Message{ID: payload.NotificationID, Target: payload.Target, Kind: payload.Template}
	switch payload.Template {
	case contract.NotificationTemplateGateOpened:
		gate, err := renderGate(ctx, q, payload.AboutEventID)
		if err != nil {
			return notify.Message{}, err
		}
		msg.Title, msg.Body = notify.RenderGateOpened(gate.g)
		msg.TaskID, msg.GateID = &gate.taskID, &gate.g.ID
	case contract.NotificationTemplateAlert:
		alert, err := renderAlert(ctx, q, payload.AboutEventID)
		if err != nil {
			return notify.Message{}, err
		}
		msg.Title, msg.Body = notify.RenderAlert(alert)
	case contract.NotificationTemplateBrokerEvent:
		event, err := renderBrokerEvent(ctx, q, payload.AboutEventID)
		if err != nil {
			return notify.Message{}, err
		}
		msg.Title, msg.Body = notify.RenderBrokerEvent(event)
	case contract.NotificationTemplateSwitchExpired:
		expired, err := renderSwitchExpired(ctx, q, payload.AboutEventID)
		if err != nil {
			return notify.Message{}, err
		}
		msg.Title, msg.Body = notify.RenderSwitchExpired(expired)
	default:
		return notify.Message{}, fmt.Errorf("dispatch: unknown notification template %q", payload.Template)
	}
	return msg, nil
}

type gateMessage struct {
	g      notify.Gate
	taskID contract.UUID
}

func renderGate(ctx context.Context, q *store.Queries, eventID contract.UUID) (gateMessage, error) {
	row, err := q.NotificationGate(ctx, string(eventID))
	if err != nil {
		return gateMessage{}, fmt.Errorf("dispatch: notification gate of %s: %w", eventID, err)
	}
	var options []contract.Option
	if err := json.Unmarshal([]byte(row.OptionsJson), &options); err != nil {
		return gateMessage{}, fmt.Errorf("dispatch: gate %s options: %w", row.ID, err)
	}
	var gateContext contract.Context
	if err := json.Unmarshal([]byte(row.ContextJson), &gateContext); err != nil {
		return gateMessage{}, fmt.Errorf("dispatch: gate %s context: %w", row.ID, err)
	}
	return gateMessage{
		g: notify.Gate{
			ID: contract.UUID(row.ID), TaskTitle: row.TaskTitle, Stage: contract.Key(row.Stage),
			Kind: contract.GateKind(row.Kind), Question: row.Question, Options: options,
			DefaultOption: contract.Key(row.DefaultOption), FailureClass: gateContext.FailureClass, Source: gateContext.Source,
		},
		taskID: contract.UUID(row.TaskID),
	}, nil
}

func renderAlert(ctx context.Context, q *store.Queries, eventID contract.UUID) (notify.Alert, error) {
	event, err := q.NotificationEvent(ctx, string(eventID))
	if err != nil {
		return notify.Alert{}, fmt.Errorf("dispatch: notification event %s: %w", eventID, err)
	}
	switch {
	case contract.EventKind(event.Kind) == contract.EventKindAlertRaised:
		var raised contract.EventPayloadAlertRaised
		if err := json.Unmarshal([]byte(event.PayloadJson), &raised); err != nil {
			return notify.Alert{}, fmt.Errorf("dispatch: alert.raised %s: %w", eventID, err)
		}
		return notify.Alert{Kind: raised.Kind, Subject: raised.Subject, Severity: raised.Severity}, nil
	case contract.EventKind(event.Kind) == contract.EventKindAlertCleared:
		var cleared contract.EventPayloadAlertCleared
		if err := json.Unmarshal([]byte(event.PayloadJson), &cleared); err != nil {
			return notify.Alert{}, fmt.Errorf("dispatch: alert.cleared %s: %w", eventID, err)
		}
		alert, err := q.AlertByID(ctx, string(cleared.AlertID))
		if err != nil {
			return notify.Alert{}, fmt.Errorf("dispatch: alert %s: %w", cleared.AlertID, err)
		}
		return notify.Alert{
			Kind: contract.AlertKind(alert.Kind), Subject: alert.Subject,
			Severity: contract.EventPayloadAlertRaisedSeverity(alert.Severity), Cleared: true,
		}, nil
	default:
		return notify.Alert{}, fmt.Errorf("dispatch: notification event %s is %s, not an alert", eventID, event.Kind)
	}
}

func renderBrokerEvent(ctx context.Context, q *store.Queries, eventID contract.UUID) (notify.BrokerEvent, error) {
	event, err := q.NotificationEvent(ctx, string(eventID))
	if err != nil {
		return notify.BrokerEvent{}, fmt.Errorf("dispatch: notification event %s: %w", eventID, err)
	}
	var imported contract.EventPayloadBrokerEventImported
	if err := json.Unmarshal([]byte(event.PayloadJson), &imported); err != nil {
		return notify.BrokerEvent{}, fmt.Errorf("dispatch: broker.event_imported %s: %w", eventID, err)
	}
	return notify.BrokerEvent{HostID: imported.Event.HostID, Severity: imported.Event.Severity}, nil
}

func renderSwitchExpired(ctx context.Context, q *store.Queries, eventID contract.UUID) (notify.SwitchExpired, error) {
	event, err := q.NotificationEvent(ctx, string(eventID))
	if err != nil {
		return notify.SwitchExpired{}, fmt.Errorf("dispatch: notification event %s: %w", eventID, err)
	}
	var set contract.EventPayloadSwitchSet
	if err := json.Unmarshal([]byte(event.PayloadJson), &set); err != nil {
		return notify.SwitchExpired{}, fmt.Errorf("dispatch: switch.set %s: %w", eventID, err)
	}
	return notify.SwitchExpired{Kind: set.Kind}, nil
}
