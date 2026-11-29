package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/task"
)

// createEscalated submits the task an escalation creates, inside the transaction
// that ends its parent: both commit or neither does. The target is the currently
// configured work type; when it cannot take the task the whole report fails and
// writes nothing, so the parent stays open until the configuration or a cancel
// settles it.
func (w *writer) createEscalated(
	ctx context.Context,
	parent contract.EventRecord,
	escalate task.Escalate,
	ids task.IDSource,
) error {
	spec := escalate.Spec
	ref, decl, alias, found, err := w.currentWorkType(ctx, spec.WorkType)
	if err != nil {
		return err
	}
	if !found || alias != nil {
		return errors.New("engine: escalation target " + string(spec.WorkType) + " is not a configured work type")
	}
	if refusal := w.checkSpec(spec, ref.Name, decl, nil); refusal != nil {
		return fmt.Errorf("engine: escalation to %s: %w", spec.WorkType, refusal)
	}
	raw, err := json.Marshal(spec)
	if err != nil {
		return fmt.Errorf("engine: encode escalated spec: %w", err)
	}
	sum := sha256.Sum256(raw)
	payload := contract.EventPayloadTaskSubmitted{
		Spec: spec, WorkType: ref, SubmitSHA256: contract.SHA256(hex.EncodeToString(sum[:])),
	}
	// The parent's spec and result together may pass the size a stored document
	// is read back with.
	if err := validPayload[contract.EventPayloadTaskSubmitted](
		"faro/event.v1#/$defs/payload/task_submitted", payload); err != nil {
		return fmt.Errorf("engine: escalation to %s: %w", spec.WorkType, err)
	}
	taskID := ids.Next()
	ev := contract.EventRecord{
		ID:             ids.Next(),
		Ts:             parent.Ts,
		Kind:           contract.EventKindTaskSubmitted,
		TaskID:         &taskID,
		Actor:          systemActor,
		IdempotencyKey: &spec.IdempotencyKey,
	}
	result, err := w.applyTask(ctx, ev, payload, aggregate{graph: decl.graph})
	if err != nil {
		return err
	}
	if result.rejected != nil {
		return fmt.Errorf("engine: escalated task rejected: %s", *result.rejected)
	}
	return nil
}
