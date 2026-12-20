package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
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
	return e.createTask(ctx, actor, intakeOf(spec, submit), nil)
}

// intake is one request that creates a task: the key its repeats are matched by, the hash of what the caller sent,
// the spec the intake guard reads (its work type and repos), and the step that checks it against the current rules
// and builds the task.submitted payload, for the actor that submits it (whose roots a workdir is judged against).
type intake struct {
	key    contract.IdempotencyKey
	submit contract.SHA256
	spec   contract.TaskSpec
	admit  func(context.Context, *writer, contract.Actor) (contract.EventPayloadTaskSubmitted, declaration, *Refusal, error)
}

// intakeOf is the intake of a task spec the caller sent whole.
func intakeOf(spec contract.TaskSpec, submit contract.SHA256) intake {
	return intake{key: spec.IdempotencyKey, submit: submit, spec: spec,
		admit: func(ctx context.Context, w *writer, source contract.Actor) (contract.EventPayloadTaskSubmitted, declaration, *Refusal, error) {
			return w.admitIntake(ctx, spec, submit, source)
		}}
}

// InputsRoot is the directory a created task's input files live under, one directory per task named by its id
// without dashes; intake stages its streamed files beside them, so placing a task's files is a rename.
func InputsRoot(runRoot string) string { return filepath.Join(runRoot, "inputs") }

// TaskInputsDir is where the input files of task live.
func TaskInputsDir(runRoot string, task contract.UUID) string {
	return filepath.Join(InputsRoot(runRoot), strings.ReplaceAll(string(task), "-", ""))
}

// CreateTaskWithInputs is CreateTask for a spec whose input files intake already streamed into staged and checked
// against the manifest. A created task takes the directory as its input dir, in the transaction that records it, so
// no task exists without its files; a repeat or a refusal leaves staged to the caller to remove.
func (e *Engine) CreateTaskWithInputs(
	ctx context.Context,
	actor contract.Actor,
	spec contract.TaskSpec,
	submit contract.SHA256,
	staged string,
) (contract.IntakeResponse, error) {
	var placed string
	reply, err := e.createTask(ctx, actor, intakeOf(spec, submit), func(id contract.UUID) error {
		placed = TaskInputsDir(string(e.Config().Server.RunRoot), id)
		return os.Rename(staged, placed)
	})
	if err != nil && placed != "" {
		// The rename happened but the transaction did not commit: nothing names these files.
		_ = os.RemoveAll(placed)
	}
	return reply, err
}

// IntakeGuard names, for the repos of a spec, why they cannot take work, or "" when they can; needsDev says the
// spec's work type runs the repos' [dev] settings. It also returns each repo's declared model_data_use ceiling, nil
// for a repo that declares none or whose contract could not be read, so a failed read allows paid routes only
// (ADR 0037). It may read git and the network, so it runs outside the writer's transaction.
type IntakeGuard func(ctx context.Context, repos []contract.Key, needsDev bool) (ceilings []*contract.DataUse, refusal string)

// SetIntakeGuard makes intake and release refuse a spec whose repos the guard rejects. The composition root sets it
// before serving; a task whose idempotency key was already used still gets its original answer.
func (e *Engine) SetIntakeGuard(g IntakeGuard) { e.intakeGuard = g }

// repoGuard is what the intake guard made of a spec's repos: the refusal when it rejects them, else the joint
// model_data_use ceiling the task takes (the strictest of the repos', nil for paid routes only).
type repoGuard struct {
	refusal *Refusal
	ceiling *contract.DataUse
}

// guardRepos is the typed repo_contract_unusable refusal of spec's repos when the guard rejects them, else their
// joint ceiling. The work type is the current declaration's: an unknown one is admitSpec's refusal, so it is no need
// here.
func (e *Engine) guardRepos(ctx context.Context, spec contract.TaskSpec) (repoGuard, error) {
	if e.intakeGuard == nil || len(spec.Repos) == 0 {
		return repoGuard{}, nil
	}
	var needsDev bool
	err := store.ReadTx(ctx, e.db, func(tx *sql.Tx) error {
		_, decl, _, found, err := e.writer(tx).currentWorkType(ctx, spec.WorkType)
		needsDev = found && declNeedsDev(decl.decl)
		return err
	})
	if err != nil {
		return repoGuard{}, err
	}
	repos := make([]contract.Key, 0, len(spec.Repos))
	for _, r := range spec.Repos {
		repos = append(repos, r.RepoID)
	}
	ceilings, why := e.intakeGuard(ctx, repos, needsDev)
	if why != "" {
		return repoGuard{refusal: refuse(contract.ErrorCodeRepoContractUnusable, why)}, nil
	}
	return repoGuard{ceiling: task.JointDataUse(ceilings)}, nil
}

// declNeedsDev reports whether decl runs a repo's [dev] settings: an rw-main agent stage, a check or an integrate.
func declNeedsDev(decl contract.WorkType) bool {
	return declHasRwMainStage(decl) || slices.ContainsFunc(decl.Stages, func(s contract.WorkTypeStage) bool {
		return s.Check != nil || s.Integrate != nil
	})
}

func (e *Engine) createTask(
	ctx context.Context,
	actor contract.Actor,
	in intake,
	place func(contract.UUID) error,
) (contract.IntakeResponse, error) {
	var reply contract.IntakeResponse
	var tokenDir string
	guarded, err := e.guardRepos(ctx, in.spec)
	if err != nil {
		return contract.IntakeResponse{}, err
	}
	err = e.commit(ctx, func(w *writer) error {
		prior, found, err := w.prior(ctx, actor, in.key)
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
			if original.SubmitSHA256 != in.submit {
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
		payload, graphed, refusal, err := in.admit(ctx, w, actor)
		if err != nil {
			return err
		}
		e.observe()
		if refusal == nil {
			refusal = guarded.refusal
		}
		if refusal == nil {
			refusal = w.refuseModel(in.spec, graphed.decl, guarded.ceiling)
		}
		if refusal != nil {
			return refusal
		}
		payload.ModelDataUse = guarded.ceiling
		taskID := e.newID()
		ev := contract.EventRecord{
			ID:             e.newID(),
			Ts:             e.timestamp(),
			Kind:           contract.EventKindTaskSubmitted,
			TaskID:         &taskID,
			Actor:          actor,
			IdempotencyKey: &in.key,
		}
		result, err := w.applyTask(ctx, ev, payload, aggregate{graph: graphed.graph, notifyOnEnd: effectiveNotifyOnEnd(payload.Spec, graphed.decl)})
		if err != nil {
			return err
		}
		if result.rejected != nil {
			return fmt.Errorf("engine: fresh task rejected: %s", *result.rejected)
		}
		if place != nil {
			if err := place(taskID); err != nil {
				return fmt.Errorf("engine: place input files of task %s: %w", taskID, err)
			}
		}
		if len(in.spec.McpServers) > 0 {
			tokenDir = string(task.MCPTokenDir(w.cfg.Server.RunRoot, taskID))
			if err := placeMCPTokens(w.cfg.Server.RunRoot, taskID, in.spec.McpServers); err != nil {
				return fmt.Errorf("engine: place MCP tokens of task %s: %w", taskID, err)
			}
		}
		reply = intakeResponse(taskID, result.seq, task.InitialState(payload.Spec), payload, true)
		return nil
	})
	if err != nil {
		if tokenDir != "" {
			// Nothing names the files of a task whose transaction did not commit.
			_ = os.RemoveAll(tokenDir)
		}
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

// admitSpec checks a spec against the declarations, roles and repos of the latest config.applied: the work
// type it names exists, is no preview, and takes the spec, whose workdir lies under a root of source, the client
// that submitted it. It names the current declaration to pin, or why not.
func (w *writer) admitSpec(ctx context.Context, spec contract.TaskSpec, source contract.Actor) (contract.WorkTypeRef, declaration, *Refusal, error) {
	var none contract.WorkTypeRef
	ref, decl, alias, found, err := w.currentWorkType(ctx, spec.WorkType)
	if err != nil {
		return none, declaration{}, nil, err
	}
	if !found {
		return none, decl, refuse(contract.ErrorCodeUnknownWorkType, "unknown work type"), nil
	}
	if decl.decl.Status == contract.WorkTypeStatusPreview {
		return none, decl, refusePreview(ref.Name, decl.decl.Gaps), nil
	}
	if refusal := w.checkSpec(spec, ref.Name, decl, alias, source); refusal != nil {
		return none, decl, refusal, nil
	}
	return ref, decl, nil, nil
}

// admitIntake reads the current rules and either builds the task.submitted payload
// or names why the request is refused.
func (w *writer) admitIntake(
	ctx context.Context,
	spec contract.TaskSpec,
	submit contract.SHA256,
	source contract.Actor,
) (contract.EventPayloadTaskSubmitted, declaration, *Refusal, error) {
	var none contract.EventPayloadTaskSubmitted
	ref, decl, refusal, err := w.admitSpec(ctx, spec, source)
	if err != nil || refusal != nil {
		return none, decl, refusal, err
	}
	if spec.RerunOfTaskID != nil {
		found, err := w.q.TaskExists(ctx, string(*spec.RerunOfTaskID))
		if err != nil {
			return none, decl, nil, fmt.Errorf("engine: linked task %s: %w", *spec.RerunOfTaskID, err)
		}
		if !found {
			return none, decl, refuse(contract.ErrorCodeUnknownTask, "unknown linked task "+string(*spec.RerunOfTaskID)), nil
		}
	}
	if refusal, err := w.refuseIfPaused(ctx, spec); err != nil || refusal != nil {
		return none, decl, refusal, err
	}
	return contract.EventPayloadTaskSubmitted{Spec: withRedactedMCP(spec), WorkType: ref, SubmitSHA256: submit}, decl, nil, nil
}

// refuseIfPaused is the paused refusal of a spec that asks for it (reject_if_paused) while the pause switch is on:
// intake and release, the two writes that queue a spec, answer it alike.
func (w *writer) refuseIfPaused(ctx context.Context, spec contract.TaskSpec) (*Refusal, error) {
	switches, err := w.switches(ctx, activeSwitchesOnly)
	if err != nil || !spec.RejectIfPaused {
		return nil, err
	}
	for _, sw := range switches {
		if sw.Kind == contract.SwitchKindPause && sw.Value != nil && *sw.Value >= 1 {
			return refuse(contract.ErrorCodePaused, "faro is paused"), nil
		}
	}
	return nil, nil
}

// checkSpec applies the semantic rules of task-spec.v1, the declaration's intake
// and workspace rules, and the configured repos and roles.
func (w *writer) checkSpec(
	spec contract.TaskSpec,
	workType contract.Key,
	decl declaration,
	alias *contract.WorkTypeIntakeAliasesElem,
	source contract.Actor,
) *Refusal {
	invalid := func(detail string) *Refusal { return refuse(contract.ErrorCodeSchemaInvalid, detail) }
	if err := task.ValidateSpec(spec); err != nil {
		if errors.Is(err, task.ErrModelEffort) {
			return refuseAt(contract.ErrorCodeSchemaInvalid, "/model/effort", err.Error())
		}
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
		if !slices.ContainsFunc(w.cfg.Repos, func(r contract.ConfigReposElem) bool { return r.ID == repo.RepoID }) {
			return refuse(contract.ErrorCodeUnknownRepo, "unknown repo "+string(repo.RepoID))
		}
		if repo.BaseBranch != nil && (repo.Kind != contract.RepoKindPrimary || !declHasRwMainStage(decl.decl)) {
			return refuse(contract.ErrorCodeOptionNotAllowed, "base_branch is only allowed on the primary repo of a work type with an rw-main stage")
		}
	}
	count := repoCountFor(len(spec.Repos))
	if !decl.graph.AcceptsRepoCount(count) || !aliasAllows(alias, count) {
		return refuse(contract.ErrorCodeRepoCount, "the work type does not take this number of repos")
	}
	if refusal := refuseClientResult(spec, decl.decl); refusal != nil {
		return refusal
	}
	if spec.Options != nil && spec.Options.Web != nil && *spec.Options.Web && !declHasWebStage(decl.decl) {
		return refuse(contract.ErrorCodeOptionNotAllowed, "no agent stage of this work type declares web")
	}
	if refusal := w.refuseWorkdir(spec, decl.decl, source); refusal != nil {
		return refusal
	}
	if refusal := w.refuseRoles(spec, workType, decl.decl); refusal != nil {
		return refusal
	}
	return w.refuseMCPRoutes(spec, decl.decl)
}

// refuseRoles judges every role the spec's stages would run in against agent-skills as read for this
// transaction: the spec's override where a stage takes one, else the stage's own. A role is no config's, so
// this is where a missing role, a work type it does not serve, rw outside roles.rw_allowed, an image with no
// row or a stage permission above the role's ceiling is refused (task.CheckRole).
func (w *writer) refuseRoles(spec contract.TaskSpec, workType contract.Key, decl contract.WorkType) *Refusal {
	if spec.Role != nil {
		if refusal := task.CheckRole(w.cfg, w.roles, string(*spec.Role), workType); refusal != nil {
			return refuse(refusal.Code, refusal.Detail)
		}
	}
	for _, stage := range decl.Stages {
		if stage.Agent == nil {
			continue
		}
		role := stage.Agent.Role
		if spec.Role != nil && stage.Agent.RoleOverride {
			role = *spec.Role
		}
		if refusal := task.CheckRole(w.cfg, w.roles, string(role), workType); refusal != nil {
			return refuse(refusal.Code, refusal.Detail)
		}
		for _, p := range stage.Agent.Permissions {
			if !slices.Contains(w.roles[string(role)].PermissionCeiling, p) {
				return refuse(contract.ErrorCodeRoleIncompatible, "the role's ceiling lacks a permission of stage "+string(stage.ID))
			}
		}
	}
	return nil
}

// effectiveNotifyOnEnd is the task spec's override when it gives one, else
// the declaration's own default, recorded on the task at intake since
// neither the spec nor the declaration is read again once it is queued.
func effectiveNotifyOnEnd(spec contract.TaskSpec, decl contract.WorkType) bool {
	if spec.NotifyOnEnd != nil {
		return *spec.NotifyOnEnd
	}
	return decl.NotifyOnEnd
}

// repoCountFor maps a task's repo count to the common.v1 repo_count enum: zero, one, or many
// (two or more).
func repoCountFor(n int) contract.RepoCount {
	switch n {
	case 0:
		return contract.RepoCountZero
	case 1:
		return contract.RepoCountOne
	default:
		return contract.RepoCountMany
	}
}

// refusePreview is intake's 409 work_type_preview: one detail per gap, in the declaration's own
// order (path /work_type, keyword gap, the gap as message); the message also names the gaps so a
// plain `faro submit` shows them without reading the details.
func refusePreview(name contract.Key, gaps []contract.Key) *Refusal {
	details := make([]contract.ErrorDetailsElem, 0, len(gaps))
	names := make([]string, 0, len(gaps))
	for _, gap := range gaps {
		details = append(details, contract.ErrorDetailsElem{Path: "/work_type", Keyword: "gap", Message: string(gap)})
		names = append(names, string(gap))
	}
	r := refuse(contract.ErrorCodeWorkTypePreview, "work type "+string(name)+" is a preview: "+strings.Join(names, ", "))
	r.Details = details
	return r
}

// declHasRwMainStage reports whether decl declares an agent stage whose one-repo workspace slot
// is rw-main: the only stage kind a task's base_branch means anything to.
func declHasRwMainStage(decl contract.WorkType) bool {
	for _, s := range decl.Stages {
		if s.Agent != nil && s.Agent.Workspace.One != nil && *s.Agent.Workspace.One == contract.WorkspaceKindRwMain {
			return true
		}
	}
	return false
}

// declHasWebStage reports whether decl declares an agent stage with permission web: the only
// stages a task's options.web means anything to.
func declHasWebStage(decl contract.WorkType) bool {
	for _, s := range decl.Stages {
		if s.Agent != nil && slices.Contains(s.Agent.Permissions, contract.PermissionWeb) {
			return true
		}
	}
	return false
}

// declHasWorkdirStage reports whether decl declares an agent stage whose zero-repo workspace is workdir: the only
// stages a task's workdir means anything to.
func declHasWorkdirStage(decl contract.WorkType) bool {
	for _, s := range decl.Stages {
		if s.Agent != nil && s.Agent.Workspace.Zero != nil && *s.Agent.Workspace.Zero == contract.WorkspaceKindWorkdir {
			return true
		}
	}
	return false
}

// refuseWorkdir is the refusal of a spec's workdir: option_not_allowed where no stage takes one, else
// workdir_refused unless it is a canonical directory strictly under a root of source, the submitting client.
func (w *writer) refuseWorkdir(spec contract.TaskSpec, decl contract.WorkType, source contract.Actor) *Refusal {
	if spec.Workdir == nil {
		return nil
	}
	if !declHasWorkdirStage(decl) {
		return refuse(contract.ErrorCodeOptionNotAllowed, "no agent stage of this work type takes a workdir")
	}
	roots := task.WorkdirRoots(w.cfg, source)
	granted := make([]string, len(roots))
	for i, r := range roots {
		granted[i] = string(r)
	}
	if _, err := decode.Granted(granted, string(*spec.Workdir)); err != nil {
		r := refuse(contract.ErrorCodeWorkdirRefused, err.Error())
		r.Details = []contract.ErrorDetailsElem{{Path: "/workdir", Keyword: "workdir", Message: err.Error()}}
		return r
	}
	return nil
}

func aliasAllows(alias *contract.WorkTypeIntakeAliasesElem, count contract.RepoCount) bool {
	if alias == nil {
		return true
	}
	return alias.Repos == count
}
