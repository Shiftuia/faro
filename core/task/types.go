// Package task implements faro's pure task, stage-run, and gate state machine (ADR-0001 §2, §5, §6, §9; ADR-0002 §3, §4).
package task

import (
	"slices"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/graph"
)

// Task holds the task record and its queue ordering sequence.
type Task struct {
	Record     contract.TaskRecord
	EnqueueSeq contract.Seq
}

// Run holds one stage run record and the hostres history generation of its stored lease view.
type Run struct {
	Record   contract.StageRunRecord
	LeaseGen int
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
}

// IDSource provides deterministic derived UUIDv7 values outside the pure core (ADR-0001 §2).
type IDSource interface {
	Next() contract.UUID
}

// IDFunc adapts the next-ID function of a writer-owned cursor to IDSource.
type IDFunc func() contract.UUID

// Next returns the cursor's next ID.
func (f IDFunc) Next() contract.UUID { return f() }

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

// CloseRun directs the writer to close every open outbox command for a terminal stage run (G-1, FR-107).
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

func copyIntPtr[P ~*int](p P) P {
	if p == nil {
		return nil
	}
	v := *p
	return P(&v)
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
	rec.CurrentStage = copyPtr(rec.CurrentStage)
	rec.Outcome = cloneOutcome(rec.Outcome)
	rec.PendingIntent = copyPtr(rec.PendingIntent)
	rec.Spec = cloneTaskSpec(rec.Spec)
	return Task{Record: rec, EnqueueSeq: t.EnqueueSeq}
}

func cloneTaskSpec(spec contract.TaskSpec) contract.TaskSpec {
	out := spec
	if spec.Acceptance != nil {
		out.Acceptance = slices.Clone(spec.Acceptance)
	}
	if spec.Repos != nil {
		out.Repos = slices.Clone(spec.Repos)
	}
	out.Role = copyPtr(spec.Role)
	if spec.Options != nil {
		opts := contract.TaskSpecOptions{Web: copyPtr(spec.Options.Web)}
		out.Options = &opts
	}
	return out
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
	rec.HostresLease = cloneHostresLeaseRef(rec.HostresLease)
	rec.Invocations = cloneInvocations(rec.Invocations)
	rec.Lease = cloneHostresLease(rec.Lease)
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
	return Run{Record: rec, LeaseGen: r.LeaseGen}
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

func cloneHostresLeaseRef(ref *contract.HostresLeaseRef) *contract.HostresLeaseRef {
	if ref == nil {
		return nil
	}
	out := *ref
	out.Slice = copyPtr(ref.Slice)
	return &out
}

func cloneHostresLease(l *contract.HostresLease) *contract.HostresLease {
	if l == nil {
		return nil
	}
	out := *l
	out.EndReason = copyPtr(l.EndReason)
	out.WaitedMs = copyIntPtr(l.WaitedMs)
	out.WaitMsByReason = cloneWaitMsByReason(l.WaitMsByReason)
	out.Usage = cloneHostresUsage(l.Usage)
	return &out
}

func cloneHostresUsage(u contract.HostresUsage) contract.HostresUsage {
	if u == nil {
		return nil
	}
	out := *u
	out.CPUPressureSomeUsec = copyIntPtr(u.CPUPressureSomeUsec)
	out.CPUUsec = copyIntPtr(u.CPUUsec)
	out.MemHighEvents = copyIntPtr(u.MemHighEvents)
	out.MemMaxEvents = copyIntPtr(u.MemMaxEvents)
	out.MemOomKills = copyIntPtr(u.MemOomKills)
	out.MemPeakBytes = copyIntPtr(u.MemPeakBytes)
	out.MemPressureSomeUsec = copyIntPtr(u.MemPressureSomeUsec)
	return &out
}

func cloneWaitMsByReason(w contract.HostresWaitMsByReason) contract.HostresWaitMsByReason {
	return contract.HostresWaitMsByReason{
		ClassPaused:            copyPtr(w.ClassPaused),
		CPUCapacity:            copyPtr(w.CPUCapacity),
		DaemonRecovering:       copyPtr(w.DaemonRecovering),
		EnforcementUnavailable: copyPtr(w.EnforcementUnavailable),
		GPUHeld:                copyPtr(w.GPUHeld),
		GPULockDelay:           copyPtr(w.GPULockDelay),
		GrantPreparing:         copyPtr(w.GrantPreparing),
		InteractiveTenantLimit: copyPtr(w.InteractiveTenantLimit),
		MemCapacity:            copyPtr(w.MemCapacity),
		MemLiveFloor:           copyPtr(w.MemLiveFloor),
		ReservedForEarlier:     copyPtr(w.ReservedForEarlier),
		Unknown:                copyPtr(w.Unknown),
	}
}

func cloneGate(g contract.GateRecord) contract.GateRecord {
	out := g
	out.AllowedActors = slices.Clone(g.AllowedActors)
	out.ClosedAt = copyPtr(g.ClosedAt)
	out.Deadline = copyPtr(g.Deadline)
	out.Options = slices.Clone(g.Options)
	out.StageRunID = copyPtr(g.StageRunID)
	out.Context = cloneContext(g.Context)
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
