// Package task implements faro's pure task, stage-run, and gate state machine.
package task

import (
	"slices"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/graph"
	"github.com/Shiftuia/faro/core/mcp"
	"github.com/Shiftuia/faro/core/pricing"
)

// Task holds the task record and its queue ordering sequence.
type Task struct {
	Record     contract.TaskRecord
	EnqueueSeq contract.Seq
}

// Run holds one stage run record, the broker history generation of its stored capacity observation and the landing
// batch it rides (empty for none).
type Run struct {
	Record      contract.StageRunRecord
	CapacityGen int
	Batch       contract.UUID
}

// State is the task aggregate: the task, all its stage runs in creation order, and all its gates in opening order.
type State struct {
	Task  *Task
	Runs  []Run
	Gates []contract.GateRecord
}

// Env supplies the read-only context for Apply: the task's pinned graph and active config snapshot.
type Env struct {
	Graph             *graph.Graph
	Config            contract.Config
	AgentSkillsCommit contract.GitSHA
	// Roles is the bridge of every role agent-skills holds at AgentSkillsCommit: a role is not config's.
	Roles map[string]contract.RoleBridge
	// Models is the model catalog in force, which resolves a model request and the CLI's spellings of a model.
	Models pricing.Catalog
	// OffAccounts and OffCLIs are the accounts and clis the runtime switches turn off now, the same
	// ones the router skips: a limit's failover must not count a route it cannot use.
	OffAccounts, OffCLIs map[string]bool
	// SignedOut are the accounts whose login expired: the router skips them too.
	SignedOut map[string]bool
	// MCP is the MCP registry in force, which resolves the servers a task names.
	MCP mcp.Registry
	// ClientOutputSchema is the applied task's result_schema in RFC 8785 form, set by the writer because core
	// imports no encoding/json (INV-1); nil for a task without one.
	ClientOutputSchema *string
	// Members are the job parts of the batch an admitted integrate run carries, in fold order, built by the writer
	// from each member's aggregate (MemberSpec); empty for a run that lands its own task alone.
	Members []contract.IntegrateMemberSpec
}

// IDSource provides deterministic derived UUIDv7 values outside the pure core.
type IDSource interface {
	Next() contract.UUID
}

// Input is one appended input event and its strictly decoded typed payload value.
type Input struct {
	Event   contract.EventRecord
	Payload any
}

// Derived is one event produced by Apply (Event.Payload stays nil; Payload holds the typed struct value).
type Derived struct {
	Event   contract.EventRecord
	Payload any
}

// Command is one outbox command produced by Apply (Record.Payload stays nil; Payload holds the typed struct value).
type Command struct {
	Record  contract.CommandRecord
	Payload any
}

// CloseRun directs the writer to close every open outbox command for a terminal stage run.
type CloseRun struct {
	StageRunID         contract.UUID
	ReportingCommandID *contract.UUID
}

// Output is the complete deterministic result of Apply.
type Output struct {
	State    State
	Derived  []Derived
	Commands []Command
	CloseRun *CloseRun
}

func ptr[T any](v T) *T { return &v }

func copyPtr[T any](p *T) *T {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func cloneState(s State) State {
	out := State{}
	if s.Task != nil {
		t := cloneTask(*s.Task)
		out.Task = &t
	}
	if s.Runs != nil {
		out.Runs = make([]Run, len(s.Runs))
		for i, r := range s.Runs {
			out.Runs[i] = cloneRun(r)
		}
	}
	if s.Gates != nil {
		out.Gates = make([]contract.GateRecord, len(s.Gates))
		for i, g := range s.Gates {
			out.Gates[i] = cloneGate(g)
		}
	}
	return out
}

func cloneTask(t Task) Task {
	rec := t.Record
	rec.ClosedAt = copyPtr(rec.ClosedAt)
	rec.ArchivedAt = copyPtr(rec.ArchivedAt)
	rec.Labels = slices.Clone(rec.Labels)
	rec.RerunOfTaskID = copyPtr(rec.RerunOfTaskID)
	rec.Resume = copyPtr(rec.Resume)
	rec.CurrentStage = copyPtr(rec.CurrentStage)
	rec.Outcome = cloneOutcome(rec.Outcome)
	rec.PendingIntent = copyPtr(rec.PendingIntent)
	rec.ModelDataUse = copyPtr(rec.ModelDataUse)
	rec.Spec = cloneTaskSpec(rec.Spec)
	return Task{Record: rec, EnqueueSeq: t.EnqueueSeq}
}

func cloneTaskSpec(spec contract.TaskSpec) contract.TaskSpec {
	out := spec
	if spec.Acceptance != nil {
		out.Acceptance = slices.Clone(spec.Acceptance)
	}
	if spec.Repos != nil {
		out.Repos = make([]contract.TaskRepo, len(spec.Repos))
		for i, r := range spec.Repos {
			r.BaseBranch = copyPtr(r.BaseBranch)
			out.Repos[i] = r
		}
	}
	out.Role = copyPtr(spec.Role)
	out.Release = copyPtr(spec.Release)
	out.Labels = slices.Clone(spec.Labels)
	out.GateOnFailure = slices.Clone(spec.GateOnFailure)
	if spec.Options != nil {
		opts := contract.TaskSpecOptions{Web: copyPtr(spec.Options.Web)}
		out.Options = &opts
	}
	out.RerunOfTaskID = copyPtr(spec.RerunOfTaskID)
	return out
}

// cloneOutput is o with its own test_weakening items, each with its own name and detail.
func cloneOutput(o *contract.StageOutput) *contract.StageOutput {
	if o == nil {
		return nil
	}
	out := *o
	if o.TestWeakening != nil {
		out.TestWeakening = make([]contract.TestWeakening, len(o.TestWeakening))
		for i, w := range o.TestWeakening {
			w.Name, w.Detail = copyPtr(w.Name), copyPtr(w.Detail)
			out.TestWeakening[i] = w
		}
	}
	return &out
}

// clonePartial is p with its own start and protected edit.
func clonePartial(p *contract.PartialOutput) *contract.PartialOutput {
	if p == nil {
		return nil
	}
	out := *p
	out.Start = copyPtr(p.Start)
	if pe := p.ProtectedEdit; pe != nil {
		cp := *pe
		cp.Paths = slices.Clone(pe.Paths)
		out.ProtectedEdit = &cp
	}
	return &out
}

func cloneOutcome(o *contract.Outcome) *contract.Outcome {
	if o == nil {
		return nil
	}
	return &contract.Outcome{
		Code:        o.Code,
		DeliveryRef: copyPtr(o.DeliveryRef),
		GateID:      copyPtr(o.GateID),
	}
}

func cloneRun(r Run) Run {
	rec := r.Record
	rec.AgentSkillsCommit = copyPtr(rec.AgentSkillsCommit)
	rec.CLIVersion = copyPtr(rec.CLIVersion)
	rec.EndedAt = copyPtr(rec.EndedAt)
	rec.FailureClass = copyPtr(rec.FailureClass)
	rec.FailureSignature = copyPtr(rec.FailureSignature)
	rec.FailureDetail = copyPtr(rec.FailureDetail)
	rec.BrokerRef = cloneRef(rec.BrokerRef)
	rec.Invocations = cloneInvocations(rec.Invocations)
	rec.Capacity = cloneObservation(rec.Capacity)
	rec.Output = cloneOutput(rec.Output)
	rec.PartialOutput = clonePartial(rec.PartialOutput)
	rec.PromptSHA256 = copyPtr(rec.PromptSHA256)
	rec.RepoLeaseFencingToken = copyPtr(rec.RepoLeaseFencingToken)
	if rec.Result != nil {
		m := contract.StageRunRecordResult(cloneMap(map[string]any(*rec.Result)))
		rec.Result = &m
	}
	rec.ResultSchema = copyPtr(rec.ResultSchema)
	rec.ResumedFrom = copyPtr(rec.ResumedFrom)
	rec.RetryAfter = copyPtr(rec.RetryAfter)
	rec.Role = copyPtr(rec.Role)
	rec.Route = copyPtr(rec.Route)
	rec.RoutingKey = copyPtr(rec.RoutingKey)
	rec.RunDir = copyPtr(rec.RunDir)
	rec.SessionID = copyPtr(rec.SessionID)
	rec.StartedAt = copyPtr(rec.StartedAt)
	rec.StopCause = copyPtr(rec.StopCause)
	rec.TempDir = copyPtr(rec.TempDir)
	rec.Transcript = copyPtr(rec.Transcript)
	rec.TreeSHA = copyPtr(rec.TreeSHA)
	rec.Unit = copyPtr(rec.Unit)
	rec.Usage = cloneUsage(rec.Usage)
	rec.WorkspacePath = copyPtr(rec.WorkspacePath)
	return Run{Record: rec, CapacityGen: r.CapacityGen, Batch: r.Batch}
}

func cloneInvocations(in []contract.Invocation) []contract.Invocation {
	out := make([]contract.Invocation, len(in))
	for i, inv := range in {
		c := inv
		c.EndedAt = copyPtr(inv.EndedAt)
		c.ExitCode = copyPtr(inv.ExitCode)
		c.ModelReported = copyPtr(inv.ModelReported)
		c.SessionID = copyPtr(inv.SessionID)
		c.Usage = cloneUsageValue(inv.Usage)
		c.ReportedTotalCostUSD = copyPtr(inv.ReportedTotalCostUSD)
		out[i] = c
	}
	return out
}

func cloneUsage(u *contract.Usage) *contract.Usage {
	if u == nil {
		return nil
	}
	v := cloneUsageValue(*u)
	return &v
}

func cloneUsageValue(u contract.Usage) contract.Usage {
	out := u
	if u.CostUSD != nil {
		d := *u.CostUSD
		out.CostUSD = &d
	}
	if u.ReasoningTokens != nil {
		r := *u.ReasoningTokens
		out.ReasoningTokens = &r
	}
	return out
}

// cloneRef copies an optional broker reference, bytes included.
func cloneRef(ref *contract.BrokerRef) *contract.BrokerRef {
	if ref == nil {
		return nil
	}
	return ptr(slices.Clone(*ref))
}

// sameRef compares two broker references byte for byte: faro reads no further.
func sameRef(a, b contract.BrokerRef) bool { return slices.Equal(a, b) }

func cloneObservation(o *contract.BrokerObservation) *contract.BrokerObservation {
	if o == nil {
		return nil
	}
	out := *o
	out.Ref = slices.Clone(o.Ref)
	out.Reason = copyPtr(o.Reason)
	out.Usage = copyPtr(o.Usage)
	out.WaitedMs = copyPtr(o.WaitedMs)
	return &out
}

func cloneGate(g contract.GateRecord) contract.GateRecord {
	out := g
	out.AllowedActors = slices.Clone(g.AllowedActors)
	out.ClosedAt = copyPtr(g.ClosedAt)
	out.Deadline = copyPtr(g.Deadline)
	out.Options = slices.Clone(g.Options)
	out.StageRunID = copyPtr(g.StageRunID)
	out.Context = cloneContext(g.Context)
	out.Notes = slices.Clone(g.Notes)
	if g.Answer != nil {
		a := *g.Answer
		a.Reason = copyPtr(a.Reason)
		a.ExtendBudgetS = copyPtr(a.ExtendBudgetS)
		out.Answer = &a
	}
	return out
}

func cloneContext(c contract.Context) contract.Context {
	return contract.Context{
		DeliveryRejection: copyPtr(c.DeliveryRejection),
		FailureClass:      copyPtr(c.FailureClass),
		FailureSignature:  copyPtr(c.FailureSignature),
		LogTail:           copyPtr(c.LogTail),
		ProtectedPaths:    slices.Clone(c.ProtectedPaths),
		SecretFindings:    slices.Clone(c.SecretFindings),
		Source:            c.Source,
		StageRunID:        copyPtr(c.StageRunID),
	}
}

func cloneMap(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = cloneAny(v)
	}
	return out
}

func cloneAny(v any) any {
	switch x := v.(type) {
	case map[string]any:
		return cloneMap(x)
	case contract.StageRunRecordResult:
		return contract.StageRunRecordResult(cloneMap(map[string]any(x)))
	case contract.EventPayloadStageRunEndedResultBody:
		return contract.EventPayloadStageRunEndedResultBody(cloneMap(map[string]any(x)))
	case []any:
		if x == nil {
			return []any(nil)
		}
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = cloneAny(e)
		}
		return out
	case []string:
		return slices.Clone(x)
	case []map[string]any:
		if x == nil {
			return []map[string]any(nil)
		}
		out := make([]map[string]any, len(x))
		for i, m := range x {
			out[i] = cloneMap(m)
		}
		return out
	case []bool:
		return slices.Clone(x)
	case []int:
		return slices.Clone(x)
	case []int64:
		return slices.Clone(x)
	case []float64:
		return slices.Clone(x)
	case []contract.Decimal:
		return slices.Clone(x)
	default:
		return v
	}
}
