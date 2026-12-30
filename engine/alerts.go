package engine

import (
	"context"
	"fmt"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/ops"
	"github.com/Shiftuia/faro/store"
)

// RaiseAlert opens the alert of one condition, unless it is already open.
func (e *Engine) RaiseAlert(ctx context.Context, kind contract.AlertKind, subject string) error {
	return e.commit(ctx, func(w *writer) error {
		return w.raiseAlert(ctx, kind, subject, nil)
	})
}

// raiseAlert opens the alert unless it is already open; detail is what the raiser knows beyond the subject, nil for
// nothing more.
func (w *writer) raiseAlert(ctx context.Context, kind contract.AlertKind, subject string, detail *string) error {
	state, open, err := w.alerts(ctx, kind, subject)
	if err != nil {
		return err
	}
	w.e.observe()
	if open != "" {
		return nil
	}
	payload := contract.EventPayloadAlertRaised{
		AlertID: w.e.newID(), Kind: kind, Subject: subject, Detail: detail,
		Severity: contract.EventPayloadAlertRaisedSeverityAlert,
	}
	ev := contract.EventRecord{ID: w.e.newID(), Ts: w.e.timestamp(), Kind: contract.EventKindAlertRaised, Actor: systemActor}
	_, err = w.applyOps(ctx, ev, payload, state, nil, func() error {
		return w.q.InsertAlert(ctx, store.InsertAlertParams{
			ID: string(payload.AlertID), Kind: string(kind), Subject: subject,
			Severity: string(payload.Severity), RaisedEventID: string(ev.ID),
		})
	})
	return err
}

// ClearAlert closes the open alert of one condition, if there is one.
func (e *Engine) ClearAlert(ctx context.Context, kind contract.AlertKind, subject string) error {
	return e.commit(ctx, func(w *writer) error {
		return w.clearAlert(ctx, kind, subject)
	})
}

func (w *writer) clearAlert(ctx context.Context, kind contract.AlertKind, subject string) error {
	state, open, err := w.alerts(ctx, kind, subject)
	if err != nil {
		return err
	}
	w.e.observe()
	if open == "" {
		return nil
	}
	ev := contract.EventRecord{ID: w.e.newID(), Ts: w.e.timestamp(), Kind: contract.EventKindAlertCleared, Actor: systemActor}
	_, err = w.applyOps(ctx, ev, contract.EventPayloadAlertCleared{AlertID: open}, state, nil, func() error {
		n, err := w.q.ClearAlert(ctx, store.ClearAlertParams{ID: string(open), ClearedEventID: nullable(&ev.ID)})
		return oneRow(n, err, "alert "+string(open))
	})
	return err
}

// alerts loads the open alerts and the id of the one for (kind, subject), if open.
func (w *writer) alerts(
	ctx context.Context,
	kind contract.AlertKind,
	subject string,
) (ops.State, contract.UUID, error) {
	rows, err := w.q.OpenAlerts(ctx)
	if err != nil {
		return ops.State{}, "", fmt.Errorf("engine: open alerts: %w", err)
	}
	state := ops.State{Alerts: map[contract.UUID]contract.EventPayloadAlertRaised{}}
	var open contract.UUID
	for _, r := range rows {
		id := contract.UUID(r.ID)
		state.Alerts[id] = contract.EventPayloadAlertRaised{
			AlertID: id, Kind: contract.AlertKind(r.Kind), Subject: r.Subject,
			Severity: contract.EventPayloadAlertRaisedSeverity(r.Severity),
		}
		if r.Kind == string(kind) && r.Subject == subject {
			open = id
		}
	}
	return state, open, nil
}
