package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/task"
	"github.com/Shiftuia/faro/store"
)

// CreateTask applies a schema-validated intake request whose canonical form hashes
// to submit. A repeat with the same hash returns the existing task,
// whatever the current rules say. A fresh request is checked against the current
// declarations, roles, repos and pause inside the transaction that creates it; a
// refusal stores nothing and consumes no key.
func (e *Engine) CreateTask(
	ctx context.Context,
	actor contract.Actor,
	spec contract.TaskSpec,
	submit contract.SHA256,
) (contract.IntakeResponse, error) {
	var reply contract.IntakeResponse
	err := e.commit(ctx, func(w *writer) error {
		prior, found, err := w.prior(ctx, actor, spec.IdempotencyKey)
		if err != nil {
			return err
		}
		if found {
			e.observe()
			if prior.Kind != string(contract.EventKindTaskSubmitted) {
				return errConflict
			}
			original, err := decodeStored[contract.EventPayloadTaskSubmitted](
				"faro/event.v1#/$defs/payload/task_submitted", []byte(prior.PayloadJson))
			if err != nil {
				return err
			}
			if original.SubmitSHA256 != submit {
				return errConflict
			}
			existing, err := w.q.GetTask(ctx, prior.TaskID.String)
			if err != nil {
				return fmt.Errorf("engine: replayed task %s: %w", prior.TaskID.String, err)
			}
			reply = intakeResponse(contract.UUID(existing.ID), contract.Seq(existing.Seq),
				contract.TaskState(existing.State), original, false)
			return nil
		}
		payload, graphed, refusal, err := w.admitIntake(ctx, spec, submit)
		if err != nil {
			return err
		}
		e.observe()
		if refusal != nil {
			return refusal
		}
		taskID := e.newID()
		ev := contract.EventRecord{
			ID:             e.newID(),
			Ts:             e.timestamp(),
			Kind:           contract.EventKindTaskSubmitted,
			TaskID:         &taskID,
			Actor:          actor,
			IdempotencyKey: &spec.IdempotencyKey,
		}
		result, err := w.applyTask(ctx, ev, payload, aggregate{graph: graphed.graph})
		if err != nil {
			return err
		}
		if result.rejected != nil {
			return fmt.Errorf("engine: fresh task rejected: %s", *result.rejected)
		}
		reply = intakeResponse(taskID, result.seq, contract.TaskStateQueued, payload, true)
		return nil
	})
	if err != nil {
		return contract.IntakeResponse{}, err
	}
	return reply, nil
}

func intakeResponse(
	taskID contract.UUID,
	seq contract.Seq,
	state contract.TaskState,
	submitted contract.EventPayloadTaskSubmitted,
	created bool,
) contract.IntakeResponse {
	return contract.IntakeResponse{
		Schema:       "faro.api.v1.intake_response",
		TaskID:       taskID,
		Seq:          seq,
		State:        state,
		Created:      created,
		SubmitSHA256: submitted.SubmitSHA256,
		WorkType:     submitted.WorkType,
	}
}

// currentWorkType resolves a name or intake alias among the declarations of the
// latest config.applied.
func (w *writer) currentWorkType(
	ctx context.Context,
	name contract.Key,
) (contract.WorkTypeRef, declaration, *contract.WorkTypeIntakeAliasesElem, bool, error) {
	var none contract.WorkTypeRef
	raw, err := w.q.LatestConfigApplied(ctx)
	if err != nil {
		return none, declaration{}, nil, false, fmt.Errorf("engine: applied config: %w", err)
	}
	var applied struct {
		WorkTypes []contract.WorkTypeRef `json:"work_types"`
	}
	if err := json.Unmarshal([]byte(raw), &applied); err != nil {
		return none, declaration{}, nil, false, fmt.Errorf("engine: applied config: %w", err)
	}
	for _, ref := range applied.WorkTypes {
		decl, err := w.declaration(ctx, string(ref.SHA256))
		if err != nil {
			return none, declaration{}, nil, false, err
		}
		if decl.decl.Name == name {
			return ref, decl, nil, true, nil
		}
		for _, alias := range decl.decl.Intake.Aliases {
			if alias.Name == name {
				return ref, decl, &alias, true, nil
			}
		}
	}
	return none, declaration{}, nil, false, nil
}

// admitIntake reads the current rules and either builds the task.submitted payload
// or names why the request is refused.
func (w *writer) admitIntake(
	ctx context.Context,
	spec contract.TaskSpec,
	submit contract.SHA256,
) (contract.EventPayloadTaskSubmitted, declaration, *Refusal, error) {
	var none contract.EventPayloadTaskSubmitted
	ref, decl, alias, found, err := w.currentWorkType(ctx, spec.WorkType)
	if err != nil {
		return none, declaration{}, nil, err
	}
	switches, err := w.switches(ctx, activeSwitchesOnly)
	if err != nil {
		return none, declaration{}, nil, err
	}
	if !found {
		return none, decl, refuse(contract.ErrorCodeUnknownWorkType, "unknown work type"), nil
	}
	expanded := expandAlias(spec, alias)
	if spec.Escalation != nil {
		return none, decl, refuse(contract.ErrorCodeSchemaInvalid, "only faro sets escalation"), nil
	}
	if refusal := w.checkSpec(expanded, ref.Name, decl, alias); refusal != nil {
		return none, decl, refusal, nil
	}
	for _, linked := range []*contract.UUID{spec.ParentTaskID, spec.RerunOfTaskID} {
		if linked == nil {
			continue
		}
		found, err := w.q.TaskExists(ctx, string(*linked))
		if err != nil {
			return none, decl, nil, fmt.Errorf("engine: linked task %s: %w", *linked, err)
		}
		if !found {
			return none, decl, refuse(contract.ErrorCodeUnknownTask, "unknown linked task "+string(*linked)), nil
		}
	}
	if spec.RerunOfTaskID != nil {
		refusal, err := w.checkRerun(ctx, *spec.RerunOfTaskID, spec.ParentTaskID)
		if err != nil || refusal != nil {
			return none, decl, refusal, err
		}
	}
	if spec.RejectIfPaused {
		for _, sw := range switches {
			if sw.Kind == contract.SwitchKindPause && sw.Value != nil && *sw.Value == 1 {
				return none, decl, refuse(contract.ErrorCodePaused, "faro is paused"), nil
			}
		}
	}
	return contract.EventPayloadTaskSubmitted{Spec: expanded, WorkType: ref, SubmitSHA256: submit}, decl, nil, nil
}

// checkRerun refuses a rerun of an escalated task that does not also link to the
// task the escalation created: the chain would lose that step.
func (w *writer) checkRerun(ctx context.Context, rerunOf contract.UUID, parent *contract.UUID) (*Refusal, error) {
	link, err := w.q.EscalationRerunLink(ctx, store.EscalationRerunLinkParams{
		RerunOfID: string(rerunOf), ChildID: nullable(parent),
	})
	if err != nil {
		return nil, fmt.Errorf("engine: rerun of task %s: %w", rerunOf, err)
	}
	if link.Escalated == 1 && link.Linked == 0 {
		return refuse(contract.ErrorCodeSchemaInvalid,
			"a rerun of an escalated task names the task its escalation created as parent_task_id"), nil
	}
	return nil, nil
}

// expandAlias adds the options an intake alias implies.
func expandAlias(spec contract.TaskSpec, alias *contract.WorkTypeIntakeAliasesElem) contract.TaskSpec {
	if alias == nil || !slices.Contains(alias.ImpliesOptions, contract.OptionAllowedWeb) {
		return spec
	}
	web := true
	spec.Options = &contract.TaskSpecOptions{Web: &web}
	return spec
}

// checkSpec applies the semantic rules of task-spec.v1, the declaration's intake
// and workspace rules, and the configured repos and roles.
func (w *writer) checkSpec(
	spec contract.TaskSpec,
	workType contract.Key,
	decl declaration,
	alias *contract.WorkTypeIntakeAliasesElem,
) *Refusal {
	invalid := func(detail string) *Refusal { return refuse(contract.ErrorCodeSchemaInvalid, detail) }
	if err := task.ValidateSpec(spec); err != nil {
		return invalid(err.Error())
	}
	for i, ac := range spec.Acceptance {
		if int(ac.N) != i+1 {
			return invalid("acceptance items must be numbered 1..k in order")
		}
	}
	if len(spec.Acceptance) < decl.decl.Intake.AcceptanceMin {
		return invalid("the work type requires more acceptance items")
	}
	primaries := 0
	seen := map[contract.Key]bool{}
	for _, repo := range spec.Repos {
		if seen[repo.RepoID] {
			return invalid("a repo is listed twice")
		}
		seen[repo.RepoID] = true
		if repo.Kind == contract.RepoKindPrimary {
			primaries++
		}
	}
	if len(spec.Repos) > 0 && primaries != 1 {
		return invalid("exactly one repo must be primary")
	}
	for _, repo := range spec.Repos {
		if !slices.ContainsFunc(w.e.cfg.Repos, func(r contract.ConfigReposElem) bool { return r.ID == repo.RepoID }) {
			return refuse(contract.ErrorCodeUnknownRepo, "unknown repo "+string(repo.RepoID))
		}
	}
	if _, ok := decl.graph.WorkspaceKind(len(spec.Repos)); !ok || !aliasAllows(alias, len(spec.Repos)) {
		return refuse(contract.ErrorCodeRepoCount, "the work type does not take this number of repos")
	}
	if spec.Options != nil && spec.Options.Web != nil && *spec.Options.Web &&
		!slices.Contains(decl.decl.Intake.OptionsAllowed, contract.OptionAllowedWeb) {
		return refuse(contract.ErrorCodeOptionNotAllowed, "the work type does not allow web")
	}
	if spec.Role != nil {
		bridge, ok := w.e.cfg.Roles[string(*spec.Role)]
		if !ok {
			return refuse(contract.ErrorCodeUnknownRole, "unknown role "+string(*spec.Role))
		}
		if !slices.Contains(bridge.WorkTypes, workType) {
			return refuse(contract.ErrorCodeRoleIncompatible, "the role does not allow this work type")
		}
	}
	return nil
}

func aliasAllows(alias *contract.WorkTypeIntakeAliasesElem, repos int) bool {
	if alias == nil {
		return true
	}
	switch alias.Repos {
	case contract.WorkTypeIntakeAliasesElemReposZero:
		return repos == 0
	case contract.WorkTypeIntakeAliasesElemReposOne:
		return repos == 1
	case contract.WorkTypeIntakeAliasesElemReposMany:
		return repos > 1
	default:
		return false
	}
}
