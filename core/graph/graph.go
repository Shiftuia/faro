// Package graph validates and evaluates faro work-type stage graphs.
package graph

import (
	"errors"
	"slices"
	"unicode/utf8"

	"github.com/Shiftuia/faro/contract"
)

type edgeKey struct {
	from contract.Key
	on   contract.StageOutcome
}

// Result is an execute stage's result schema, as the declaration load or a stored registration
// resolved it: its identity, the routing keys an edge may name for it (its schema's status enum)
// and whether it carries the envelope's question. Schema and Wire are its registered bytes and
// derived agent-facing copy, passed through to a stage's start job unread by the graph itself.
type Result struct {
	ID          contract.OutputContract
	SHA256      contract.SHA256
	Schema      string
	Wire        string
	RoutingKeys []contract.StageOutcome
	Question    bool
}

// Graph is a validated, immutable stage graph for one work-type declaration.
type Graph struct {
	entry               contract.Key
	decisionAutoDefault bool
	workspace           contract.WorkTypeWorkspace
	stages              map[contract.Key]contract.WorkTypeStage
	edges               map[edgeKey]contract.EdgeTo
	results             map[contract.Key]Result
}

// Interruptible reports work-type.v1 x-faro-interruptible (execute true, deliver false).
func Interruptible(kind contract.StageKind) bool {
	switch kind {
	case contract.StageKindExecute:
		return true
	case contract.StageKindDeliver:
		return false
	default:
		return false
	}
}

// New validates decl against every single-declaration x-faro-loader-rule of work-type.v1,
// resolving each execute stage's outcomes and envelope question from results (an execute stage
// naming a schema absent from results fails), and returns an immutable Graph.
func New(decl contract.WorkType, results []Result) (*Graph, error) {
	if !validKey(decl.Name) {
		return nil, errors.New("graph: invalid work-type name " + string(decl.Name))
	}
	if !validKey(decl.Entry) {
		return nil, errors.New("graph: invalid entry stage key " + string(decl.Entry))
	}
	byID := make(map[contract.OutputContract]Result, len(results))
	for _, r := range results {
		byID[r.ID] = r
	}
	stages, stageResults, err := buildStages(decl.Stages, byID)
	if err != nil {
		return nil, err
	}
	if _, ok := stages[decl.Entry]; !ok {
		return nil, errors.New("graph: entry stage does not exist")
	}
	gateKinds, err := buildGateKinds(decl.GateKinds)
	if err != nil {
		return nil, err
	}
	edges, nexts, ends, err := buildEdges(decl.Edges, stages, stageResults, gateKinds)
	if err != nil {
		return nil, err
	}
	if err := checkCompleteness(decl.Stages, edges, stageResults); err != nil {
		return nil, err
	}
	if err := checkReachable(decl.Entry, stages, nexts); err != nil {
		return nil, err
	}
	if err := checkTerminalOutcomes(decl.TerminalOutcomes, ends); err != nil {
		return nil, err
	}
	if err := checkAliases(decl.Intake.Aliases, decl.Workspace); err != nil {
		return nil, err
	}
	return &Graph{
		entry:               decl.Entry,
		decisionAutoDefault: decl.DecisionAutoDefault,
		workspace:           cloneWorkspace(decl.Workspace),
		stages:              stages,
		edges:               edges,
		results:             stageResults,
	}, nil
}

// Result returns stage's result schema and whether it exists: always for an execute stage,
// never for a deliver one.
func (g *Graph) Result(stage contract.Key) (Result, bool) {
	r, ok := g.results[stage]
	return r, ok
}

// Entry returns the graph's entry stage id.
func (g *Graph) Entry() contract.Key { return g.entry }

// DecisionAutoDefault reports whether decision gates may apply a cancel default at deadline.
func (g *Graph) DecisionAutoDefault() bool { return g.decisionAutoDefault }

// WorkspaceKind returns the declared agent workspace kind for repoCount (0, 1, or >=2).
func (g *Graph) WorkspaceKind(repoCount int) (contract.WorkspaceKind, bool) {
	var ptr *contract.WorkspaceKind
	switch {
	case repoCount == 0:
		ptr = g.workspace.Zero
	case repoCount == 1:
		ptr = g.workspace.One
	case repoCount > 1:
		ptr = g.workspace.Many
	default:
		return "", false
	}
	if ptr == nil {
		return "", false
	}
	return *ptr, true
}

// Stage returns a defensive copy of the named stage and whether it exists.
func (g *Graph) Stage(id contract.Key) (contract.WorkTypeStage, bool) {
	s, ok := g.stages[id]
	if !ok {
		return contract.WorkTypeStage{}, false
	}
	return cloneStage(s), true
}

// Next returns the target for edge (from, on) and whether such an edge exists.
func (g *Graph) Next(from contract.Key, on contract.StageOutcome) (contract.EdgeTo, bool) {
	to, ok := g.edges[edgeKey{from: from, on: on}]
	if !ok {
		return contract.EdgeTo{}, false
	}
	return cloneEdgeTo(to), true
}

func buildStages(
	list []contract.WorkTypeStage,
	byID map[contract.OutputContract]Result,
) (map[contract.Key]contract.WorkTypeStage, map[contract.Key]Result, error) {
	if len(list) == 0 {
		return nil, nil, errors.New("graph: declaration has no stages")
	}
	stages := make(map[contract.Key]contract.WorkTypeStage, len(list))
	stageResults := make(map[contract.Key]Result, len(list))
	for _, s := range list {
		if !validKey(s.ID) {
			return nil, nil, errors.New("graph: invalid stage id " + string(s.ID))
		}
		if _, dup := stages[s.ID]; dup {
			return nil, nil, errors.New("graph: duplicate stage id " + string(s.ID))
		}
		if err := validateStage(s, byID, stageResults); err != nil {
			return nil, nil, err
		}
		stages[s.ID] = cloneStage(s)
	}
	return stages, stageResults, nil
}

func validateStage(s contract.WorkTypeStage, byID map[contract.OutputContract]Result, stageResults map[contract.Key]Result) error {
	for _, p := range s.Permissions {
		if !validPermission(p) {
			return errors.New("graph: unknown permission " + string(p))
		}
	}
	switch s.Kind {
	case contract.StageKindExecute:
		r, ok := byID[s.OutputContract]
		if !ok {
			return errors.New("graph: execute stage " + string(s.ID) + " names an unloaded result schema " + string(s.OutputContract))
		}
		stageResults[s.ID] = r
		if s.Params.DeliverTarget != nil {
			return errors.New("graph: execute stage " + string(s.ID) + " cannot set deliver_target")
		}
		if s.Role == nil || !validKey(*s.Role) || len(s.Permissions) == 0 {
			return errors.New("graph: execute stage " + string(s.ID) + " requires valid role and permissions")
		}
	case contract.StageKindDeliver:
		if s.OutputContract != contract.OutputContractFaroDeliveryV1 {
			return errors.New("graph: deliver stage " + string(s.ID) + " has disallowed output contract")
		}
		if s.Params.DeliverTarget == nil || !validKey(*s.Params.DeliverTarget) ||
			s.Params.DeliverRepo == nil || !validKey(*s.Params.DeliverRepo) {
			return errors.New("graph: deliver stage " + string(s.ID) + " requires deliver_target and deliver_repo")
		}
		if len(s.Permissions) > 0 || s.Role != nil || s.RoleOverride {
			return errors.New("graph: deliver stage " + string(s.ID) + " forbids permissions, role, and role_override")
		}
	default:
		return errors.New("graph: unknown stage kind " + string(s.Kind))
	}
	return nil
}

func buildGateKinds(list []contract.GateKind) (map[contract.GateKind]bool, error) {
	out := make(map[contract.GateKind]bool, len(list))
	for _, k := range list {
		if !validGateKind(k) {
			return nil, errors.New("graph: unknown gate kind " + string(k))
		}
		if out[k] {
			return nil, errors.New("graph: duplicate gate kind " + string(k))
		}
		out[k] = true
	}
	return out, nil
}

func buildEdges(
	list []contract.Edge,
	stages map[contract.Key]contract.WorkTypeStage,
	stageResults map[contract.Key]Result,
	gateKinds map[contract.GateKind]bool,
) (map[edgeKey]contract.EdgeTo, map[contract.Key][]contract.Key, map[contract.OutcomeCode]bool, error) {
	edges := make(map[edgeKey]contract.EdgeTo, len(list))
	nexts := make(map[contract.Key][]contract.Key)
	ends := make(map[contract.OutcomeCode]bool)
	for _, e := range list {
		if !validKey(e.From) {
			return nil, nil, nil, errors.New("graph: invalid edge source stage key " + string(e.From))
		}
		if e.To.Stage != nil && !validKey(*e.To.Stage) {
			return nil, nil, nil, errors.New("graph: invalid edge target stage key " + string(*e.To.Stage))
		}
		if countTargets(e.To) != 1 {
			return nil, nil, nil, errors.New("graph: edge must have exactly one target")
		}
		src, ok := stages[e.From]
		if !ok {
			return nil, nil, nil, errors.New("graph: edge from unknown stage " + string(e.From))
		}
		k := edgeKey{from: e.From, on: e.On}
		if _, dup := edges[k]; dup {
			return nil, nil, nil, errors.New("graph: duplicate edge " + string(e.From) + "/" + string(e.On))
		}
		producible, err := producibleOutcomes(src, stageResults)
		if err != nil {
			return nil, nil, nil, err
		}
		if !slices.Contains(producible, e.On) {
			return nil, nil, nil, errors.New("graph: outcome " + string(e.On) + " not producible by " + string(e.From))
		}
		if e.To.Stage != nil {
			if _, ok := stages[*e.To.Stage]; !ok {
				return nil, nil, nil, errors.New("graph: edge to unknown stage " + string(*e.To.Stage))
			}
			nexts[e.From] = append(nexts[e.From], *e.To.Stage)
		}
		if e.To.Gate != nil {
			if !gateKinds[*e.To.Gate] {
				return nil, nil, nil, errors.New("graph: edge to unlisted gate kind " + string(*e.To.Gate))
			}
			if !gateEdgeHasContext(*e.To.Gate, src, stageResults, e.On) {
				return nil, nil, nil, errors.New("graph: edge " + string(e.From) + "/" + string(e.On) + " does not provide context for gate kind " + string(*e.To.Gate))
			}
		}
		if e.To.End != nil {
			ends[*e.To.End] = true
		}
		edges[k] = cloneEdgeTo(e.To)
	}
	return edges, nexts, ends, nil
}

func checkCompleteness(stages []contract.WorkTypeStage, edges map[edgeKey]contract.EdgeTo, stageResults map[contract.Key]Result) error {
	for _, s := range stages {
		producible, err := producibleOutcomes(s, stageResults)
		if err != nil {
			return err
		}
		for _, o := range producible {
			if _, ok := edges[edgeKey{from: s.ID, on: o}]; !ok {
				return errors.New("graph: stage " + string(s.ID) + " missing edge for outcome " + string(o))
			}
		}
	}
	return nil
}

func checkReachable(entry contract.Key, stages map[contract.Key]contract.WorkTypeStage, nexts map[contract.Key][]contract.Key) error {
	seen := make(map[contract.Key]bool, len(stages))
	stack := []contract.Key{entry}
	for len(stack) > 0 {
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if seen[cur] {
			continue
		}
		seen[cur] = true
		stack = append(stack, nexts[cur]...)
	}
	if len(seen) != len(stages) {
		return errors.New("graph: declaration has unreachable stage")
	}
	return nil
}

func checkTerminalOutcomes(declared []contract.OutcomeCode, ends map[contract.OutcomeCode]bool) error {
	if len(declared) == 0 {
		return errors.New("graph: empty terminal_outcomes")
	}
	declSet := make(map[contract.OutcomeCode]bool, len(declared))
	for _, o := range declared {
		if !validKey(contract.Key(o)) {
			return errors.New("graph: invalid terminal outcome " + string(o))
		}
		if declSet[o] {
			return errors.New("graph: duplicate terminal outcome " + string(o))
		}
		declSet[o] = true
	}
	if len(declSet) != len(ends) {
		return errors.New("graph: terminal_outcomes differ from reachable end outcomes")
	}
	for o := range ends {
		if !declSet[o] {
			return errors.New("graph: terminal_outcomes missing end outcome " + string(o))
		}
	}
	return nil
}

func checkAliases(aliases []contract.WorkTypeIntakeAliasesElem, ws contract.WorkTypeWorkspace) error {
	seen := make(map[contract.Key]bool, len(aliases))
	for _, a := range aliases {
		if !validKey(a.Name) {
			return errors.New("graph: invalid alias name " + string(a.Name))
		}
		if seen[a.Name] {
			return errors.New("graph: duplicate alias " + string(a.Name))
		}
		seen[a.Name] = true
		var allowed bool
		switch a.Repos {
		case contract.WorkTypeIntakeAliasesElemReposZero:
			allowed = ws.Zero != nil
		case contract.WorkTypeIntakeAliasesElemReposOne:
			allowed = ws.One != nil
		case contract.WorkTypeIntakeAliasesElemReposMany:
			allowed = ws.Many != nil
		default:
			return errors.New("graph: unknown alias repos slot " + string(a.Repos))
		}
		if !allowed {
			return errors.New("graph: alias " + string(a.Name) + " targets null workspace slot")
		}
	}
	return nil
}

// producibleOutcomes is a stage's result schema's status enum (execute) or delivery.v1's fixed
// routing keys (deliver): the outcomes an edge from s may name.
func producibleOutcomes(s contract.WorkTypeStage, stageResults map[contract.Key]Result) ([]contract.StageOutcome, error) {
	switch s.Kind {
	case contract.StageKindExecute:
		r, ok := stageResults[s.ID]
		if !ok {
			return nil, errors.New("graph: stage " + string(s.ID) + " has no resolved result schema")
		}
		return r.RoutingKeys, nil
	case contract.StageKindDeliver:
		return []contract.StageOutcome{contract.StageOutcomeDelivered, contract.StageOutcomeRejected}, nil
	default:
		return nil, errors.New("graph: unknown stage kind " + string(s.Kind))
	}
}

func countTargets(to contract.EdgeTo) int {
	n := 0
	if to.Stage != nil {
		n++
	}
	if to.Gate != nil {
		n++
	}
	if to.End != nil {
		n++
	}
	return n
}

func validPermission(p contract.Permission) bool {
	switch p {
	case contract.PermissionRo, contract.PermissionWeb:
		return true
	default:
		return false
	}
}

func validGateKind(k contract.GateKind) bool {
	switch k {
	case contract.GateKindDecision, contract.GateKindFailure:
		return true
	default:
		return false
	}
}

// gateEdgeHasContext requires a decision gate edge to leave an execute stage whose result schema
// carries the envelope's question, and a failure gate edge to leave a deliver stage's rejected.
func gateEdgeHasContext(kind contract.GateKind, s contract.WorkTypeStage, stageResults map[contract.Key]Result, on contract.StageOutcome) bool {
	switch kind {
	case contract.GateKindDecision:
		if s.Kind != contract.StageKindExecute {
			return false
		}
		r, ok := stageResults[s.ID]
		return ok && r.Question
	case contract.GateKindFailure:
		return s.Kind == contract.StageKindDeliver && on == contract.StageOutcomeRejected
	default:
		return false
	}
}

// validKey enforces common.v1#/$defs/key: 1..64 valid UTF-8 runes with no ASCII
// whitespace or control bytes (0x00..0x20, 0x7F) checked byte by byte.
func validKey(k contract.Key) bool {
	s := string(k)
	if !utf8.ValidString(s) {
		return false
	}
	n := utf8.RuneCountInString(s)
	if n < 1 || n > 64 {
		return false
	}
	for i := range len(s) {
		b := s[i]
		if b <= 0x20 || b == 0x7f {
			return false
		}
	}
	return true
}

func cloneStage(s contract.WorkTypeStage) contract.WorkTypeStage {
	out := s
	if s.Permissions != nil {
		out.Permissions = slices.Clone(s.Permissions)
	}
	if s.TaskMayAdd != nil {
		out.TaskMayAdd = slices.Clone(s.TaskMayAdd)
	}
	if s.Role != nil {
		r := *s.Role
		out.Role = &r
	}
	if s.Params.DeliverTarget != nil {
		dt := *s.Params.DeliverTarget
		out.Params.DeliverTarget = &dt
	}
	if s.Params.DeliverRepo != nil {
		dr := *s.Params.DeliverRepo
		out.Params.DeliverRepo = &dr
	}
	return out
}

func cloneWorkspace(ws contract.WorkTypeWorkspace) contract.WorkTypeWorkspace {
	var out contract.WorkTypeWorkspace
	if ws.Zero != nil {
		v := *ws.Zero
		out.Zero = &v
	}
	if ws.One != nil {
		v := *ws.One
		out.One = &v
	}
	if ws.Many != nil {
		v := *ws.Many
		out.Many = &v
	}
	return out
}

func cloneEdgeTo(to contract.EdgeTo) contract.EdgeTo {
	var out contract.EdgeTo
	if to.Stage != nil {
		v := *to.Stage
		out.Stage = &v
	}
	if to.Gate != nil {
		v := *to.Gate
		out.Gate = &v
	}
	if to.End != nil {
		v := *to.End
		out.End = &v
	}
	return out
}
