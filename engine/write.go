package engine

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/ops"
	"github.com/Shiftuia/faro/store"
)

// Refusal is a write the engine did not accept, carrying the api-write.v1 code the
// caller receives. Any other error of a write method is an internal failure.
type Refusal struct {
	Code    contract.ErrorCode
	Detail  string
	Details []contract.ErrorDetailsElem
}

func (r *Refusal) Error() string { return string(r.Code) + ": " + r.Detail }

func refuse(code contract.ErrorCode, detail string) *Refusal {
	return &Refusal{Code: code, Detail: detail}
}

var errConflict = refuse(contract.ErrorCodeIdempotencyConflict, "the idempotency key was used for another request")

// CancelTask applies a caller's cancel request.
func (e *Engine) CancelTask(
	ctx context.Context,
	actor contract.Actor,
	taskID contract.UUID,
	req contract.CancelRequest,
) (contract.Accepted, error) {
	if err := checkID(taskID); err != nil {
		return contract.Accepted{}, err
	}
	ev := contract.EventRecord{Kind: contract.EventKindTaskCancelled, TaskID: &taskID, Actor: actor, IdempotencyKey: &req.IdempotencyKey}
	same := func(prior store.EventByIdempotencyKeyRow) (bool, error) {
		p, err := decodeStored[contract.EventPayloadTaskCancelled](
			"faro/event.v1#/$defs/payload/task_cancelled", []byte(prior.PayloadJson))
		return prior.TaskID.String == string(taskID) && p.Reason == req.Reason, err
	}
	return e.keyed(ctx, ev, contract.ErrorCodeUnknownTask, same, func(w *writer, ev contract.EventRecord) (func() (outcome, error), error) {
		payload := contract.EventPayloadTaskCancelled{Reason: req.Reason}
		agg, err := w.loadTaskForRead(ctx, string(taskID))
		if err != nil {
			return nil, err
		}
		if len(agg.state.Runs) > 0 {
			if err := agg.requireGraph(); err != nil {
				return nil, err
			}
		}
		return func() (outcome, error) {
			if agg.state.Task == nil {
				return w.rejectInput(ctx, ev, payload, contract.RejectReasonUnknownEntity)
			}
			return w.applyTask(ctx, ev, payload, agg)
		}, nil
	})
}

// AnswerGate applies a caller's gate answer.
func (e *Engine) AnswerGate(
	ctx context.Context,
	actor contract.Actor,
	gateID contract.UUID,
	req contract.AnswerRequest,
) (contract.Accepted, error) {
	if err := checkID(gateID); err != nil {
		return contract.Accepted{}, err
	}
	ev := contract.EventRecord{Kind: contract.EventKindGateAnswered, Actor: actor, IdempotencyKey: &req.IdempotencyKey}
	payload := contract.EventPayloadGateAnswered{
		GateID:        gateID,
		Option:        req.Option,
		Reason:        req.Reason,
		ExtendBudgetS: req.ExtendBudgetS,
	}
	same := func(prior store.EventByIdempotencyKeyRow) (bool, error) {
		p, err := decodeStored[contract.EventPayloadGateAnswered](
			"faro/event.v1#/$defs/payload/gate_answered", []byte(prior.PayloadJson))
		return p.GateID == gateID && p.Option == req.Option &&
			equal(p.Reason, req.Reason) && equal(p.ExtendBudgetS, req.ExtendBudgetS), err
	}
	return e.keyed(ctx, ev, contract.ErrorCodeNotFound, same, func(w *writer, ev contract.EventRecord) (func() (outcome, error), error) {
		taskID, err := w.q.GateTaskID(ctx, string(gateID))
		if errors.Is(err, sql.ErrNoRows) {
			return func() (outcome, error) {
				return w.rejectInput(ctx, ev, payload, contract.RejectReasonUnknownEntity)
			}, nil
		}
		if err != nil {
			return nil, fmt.Errorf("engine: gate %s: %w", gateID, err)
		}
		agg, err := w.loadTaskForRead(ctx, taskID)
		if err != nil {
			return nil, err
		}
		if err := agg.requireGraph(); err != nil {
			return nil, err
		}
		owner := contract.UUID(taskID)
		ev.TaskID = &owner
		return func() (outcome, error) { return w.applyTask(ctx, ev, payload, agg) }, nil
	})
}

// SetSwitch applies a caller's operator switch.
func (e *Engine) SetSwitch(
	ctx context.Context,
	actor contract.Actor,
	req contract.SwitchRequest,
) (contract.Accepted, error) {
	var expiresAt *contract.Timestamp
	if req.ExpiresAt != nil {
		ts, err := store.CanonicalTS(string(*req.ExpiresAt))
		if err != nil {
			return contract.Accepted{}, refuse(contract.ErrorCodeSchemaInvalid, "invalid expires_at")
		}
		canonical := contract.Timestamp(ts)
		expiresAt = &canonical
	}
	ev := contract.EventRecord{Kind: contract.EventKindSwitchSet, Actor: actor, IdempotencyKey: &req.IdempotencyKey}
	same := func(prior store.EventByIdempotencyKeyRow) (bool, error) {
		p, err := decodeStored[contract.EventPayloadSwitchSet](
			"faro/event.v1#/$defs/payload/switch_set", []byte(prior.PayloadJson))
		return p.Kind == req.Kind && p.Reason == req.Reason && equal(p.Value, req.Value) &&
			equal(p.Subject, req.Subject) && equal(p.ExpiresAt, expiresAt), err
	}
	// A switch has no target, so unknown_entity cannot come back for it.
	return e.keyed(ctx, ev, contract.ErrorCodeNotFound, same, func(w *writer, ev contract.EventRecord) (func() (outcome, error), error) {
		payload := contract.EventPayloadSwitchSet{
			SwitchID:  w.e.newID(),
			Kind:      req.Kind,
			Subject:   req.Subject,
			Value:     req.Value,
			Reason:    req.Reason,
			ExpiresAt: expiresAt,
			Cause:     contract.EventPayloadSwitchSetCauseOperator,
		}
		switches, err := w.switches(ctx, activeSwitchesOnly)
		if err != nil {
			return nil, err
		}
		return func() (outcome, error) {
			return w.applyOps(ctx, ev, payload, ops.State{Switches: switches}, nil, nil)
		}, nil
	})
}

// keyed runs one non-intake write. The (actor, key) lookup shared by all four
// write endpoints comes first: a matching repeat returns the original acceptance
// or error and a different request conflicts. A fresh domain rejection
// commits with its input, so it replays. unknown is the endpoint's code for an
// unknown target.
func (e *Engine) keyed(
	ctx context.Context,
	ev contract.EventRecord,
	unknown contract.ErrorCode,
	same func(store.EventByIdempotencyKeyRow) (bool, error),
	fresh func(*writer, contract.EventRecord) (func() (outcome, error), error),
) (contract.Accepted, error) {
	var reply contract.Accepted
	var refusal *Refusal
	err := e.commit(ctx, func(w *writer) error {
		prior, found, err := w.prior(ctx, ev.Actor, *ev.IdempotencyKey)
		if err != nil {
			return err
		}
		if found {
			e.observe()
			if prior.Kind != string(ev.Kind) {
				refusal = errConflict
				return nil
			}
			match, err := same(prior)
			if err != nil {
				return err
			}
			if !match {
				refusal = errConflict
				return nil
			}
			if prior.RejectedPayloadJson.Valid {
				rejected, err := decodeStored[contract.EventPayloadEventRejected](
					"faro/event.v1#/$defs/payload/event_rejected", []byte(prior.RejectedPayloadJson.String))
				if err != nil {
					return err
				}
				refusal, err = domainRefusal(rejected.ReasonCode, unknown)
				return err
			}
			reply = accepted(contract.UUID(prior.ID), contract.Seq(prior.Seq), true)
			return nil
		}
		ev.ID = e.newID()
		ev.Ts = e.timestamp()
		apply, err := fresh(w, ev)
		if err != nil {
			return err
		}
		e.observe()
		result, err := apply()
		if err != nil {
			return err
		}
		if result.rejected != nil {
			refusal, err = domainRefusal(*result.rejected, unknown)
			return err
		}
		reply = accepted(ev.ID, result.seq, false)
		return nil
	})
	if err != nil {
		return contract.Accepted{}, err
	}
	if refusal != nil {
		return contract.Accepted{}, refusal
	}
	return reply, nil
}

func (w *writer) prior(
	ctx context.Context,
	actor contract.Actor,
	key contract.IdempotencyKey,
) (store.EventByIdempotencyKeyRow, bool, error) {
	row, err := w.q.EventByIdempotencyKey(ctx, store.EventByIdempotencyKeyParams{
		ActorKind:      string(actor.Kind),
		ActorID:        actor.ID,
		IdempotencyKey: nullable(&key),
	})
	if errors.Is(err, sql.ErrNoRows) {
		return row, false, nil
	}
	if err != nil {
		return row, false, fmt.Errorf("engine: idempotency lookup: %w", err)
	}
	return row, true, nil
}

// domainRefusal maps a recorded rejection to its API error (api-write.v1).
func domainRefusal(reason contract.RejectReason, unknown contract.ErrorCode) (*Refusal, error) {
	var code contract.ErrorCode
	switch reason {
	case contract.RejectReasonUnknownEntity:
		code = unknown
	case contract.RejectReasonInvalidTransition:
		code = contract.ErrorCodeInvalidTransition
	case contract.RejectReasonNotAllowedActor:
		code = contract.ErrorCodeNotAllowedActor
	case contract.RejectReasonGateClosed:
		code = contract.ErrorCodeGateClosed
	case contract.RejectReasonUnknownOption:
		code = contract.ErrorCodeUnknownOption
	case contract.RejectReasonSchemaInvalid:
		code = contract.ErrorCodeSchemaInvalid
	case contract.RejectReasonPaused:
		code = contract.ErrorCodePaused
	case contract.RejectReasonStaleAttempt, contract.RejectReasonStaleRun:
		return nil, errors.New("engine: a caller write was rejected as " + string(reason))
	default:
		return nil, errors.New("engine: unknown reject reason " + string(reason))
	}
	return refuse(code, "the request was rejected: "+string(reason)), nil
}

func accepted(id contract.UUID, seq contract.Seq, replayed bool) contract.Accepted {
	return contract.Accepted{Schema: "faro.api.v1.accepted", EventID: id, Seq: seq, Replayed: replayed}
}

// checkID refuses a path identifier that is not a UUIDv7 before any key is used.
func checkID(id contract.UUID) error {
	if _, err := parseUUIDv7(string(id)); err != nil {
		return refuse(contract.ErrorCodeSchemaInvalid, "the path id is not a UUIDv7")
	}
	return nil
}

func equal[T comparable](a, b *T) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}
