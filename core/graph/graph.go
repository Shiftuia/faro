// Package graph validates and evaluates faro work-type stage graphs.
package graph

import (
	"errors"
	"maps"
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
	// Members are the schema's top-level properties, which an outcome rule may name.
	Members  []string
	Question bool
}

// Graph is a validated, immutable stage graph for one work-type declaration.
type Graph struct {
	entry               contract.Key
	entryByTier         contract.WorkTypeEntryByTier
	decisionAutoDefault bool
	repos               map[contract.RepoCount]bool
	stages              map[contract.Key]contract.WorkTypeStage
	edges               map[edgeKey]contract.EdgeTo
	bounds              map[edgeKey]boundEdge
	results             map[contract.Key]Result
	testReturn          *TestReturn
	endsOnFailure       []contract.FailureClass
}

// TestReturn is the declaration's one test_return edge: Implementer ends On and the task goes to Author, whose
// tests Implementer may not change; Author answers back to Implementer on done or on an outcome whose only_after
// names this return (Answers).
type TestReturn struct {
	Implementer contract.Key
	Author      contract.Key
	On          contract.StageOutcome
	Answers     []contract.StageOutcome
}

// boundEdge is a bounded edge's own max_traversals and exhausted target, apart from its regular
// EdgeTo (work-types-and-roles: "Bounded edges").
type boundEdge struct {
	maxTraversals int
	exhausted     contract.EdgeExhausted
}

// Interruptible reports work-type.v2 x-faro-interruptible (execute true, deliver false, check true,
// integrate false).
func Interruptible(kind contract.StageKind) bool {
	switch kind {
	case contract.StageKindExecute:
		return true
	case contract.StageKindCheck:
		return true
	case contract.StageKindDeliver, contract.StageKindIntegrate, contract.StageKindHuman:
		return false
	default:
		return false
	}
}

// New validates decl against every single-declaration x-faro-loader-rule of work-type.v2,
// resolving each execute stage's outcomes and envelope question from results (an execute stage
// naming a schema absent from results fails), and returns an immutable Graph.
func New(decl contract.WorkType, results []Result) (*Graph, error) {
	if !validKey(decl.Name) {
		return nil, errors.New("graph: invalid work-type name " + string(decl.Name))
	}
	if !validKey(decl.Entry) {
		return nil, errors.New("graph: invalid entry stage key " + string(decl.Entry))
	}
	repos, err := buildRepoCounts(decl.Intake.Repos)
	if err != nil {
		return nil, err
	}
	byID := make(map[contract.OutputContract]Result, len(results))
	for _, r := range results {
		byID[r.ID] = r
	}
	stages, stageResults, err := buildStages(decl.Stages, byID, repos)
	if err != nil {
		return nil, err
	}
	if _, ok := stages[decl.Entry]; !ok {
		return nil, errors.New("graph: entry stage does not exist")
	}
	if err := checkEntryByTier(decl.EntryByTier, stages); err != nil {
		return nil, err
	}
	if err := checkInputFrom(decl.Stages, stages); err != nil {
		return nil, err
	}
	if err := checkContextFrom(decl.Stages, stages); err != nil {
		return nil, err
	}
	if err := checkRepoLeases(decl.Stages, repos); err != nil {
		return nil, err
	}
	if err := checkProtectOutputsOf(stages); err != nil {
		return nil, err
	}
	if err := checkWritesProtectedPaths(stages, decl.Edges); err != nil {
		return nil, err
	}
	if err := checkProtectedReturn(decl.Edges, stages); err != nil {
		return nil, err
	}
	gateKinds, err := buildGateKinds(decl.GateKinds)
	if err != nil {
		return nil, err
	}
	producible, err := producibleByStage(decl.Stages, stageResults, decl.Edges)
	if err != nil {
		return nil, err
	}
	if err := checkHumanGates(decl.Stages, gateKinds, producible); err != nil {
		return nil, err
	}
	edges, nexts, ends, bounds, err := buildEdges(decl.Edges, stages, producible, stageResults, gateKinds)
	if err != nil {
		return nil, err
	}
	if err := checkAcyclicWithoutBoundedEdges(decl.Edges, stages); err != nil {
		return nil, err
	}
	testReturn, err := checkTestReturn(decl.Edges, stages)
	if err != nil {
		return nil, err
	}
	if err := checkCompleteness(decl.Stages, edges, producible); err != nil {
		return nil, err
	}
	if err := checkReachable(entryRoots(decl), stages, nexts); err != nil {
		return nil, err
	}
	if err := checkTerminalOutcomes(decl.TerminalOutcomes, decl.EndsOnFailure, ends); err != nil {
		return nil, err
	}
	if err := checkAliases(decl.Intake.Aliases, repos); err != nil {
		return nil, err
	}
	if err := checkStatusAndCapabilities(decl); err != nil {
		return nil, err
	}
	if err := checkOutcomeRules(stages, stageResults, producible); err != nil {
		return nil, err
	}
	return &Graph{
		entry:               decl.Entry,
		entryByTier:         maps.Clone(decl.EntryByTier),
		decisionAutoDefault: decl.DecisionAutoDefault,
		repos:               repos,
		stages:              stages,
		edges:               edges,
		bounds:              bounds,
		results:             stageResults,
		testReturn:          testReturn,
		endsOnFailure:       slices.Clone(decl.EndsOnFailure),
	}, nil
}

// Order returns decl's stages in pipeline order: breadth-first from its entry stages (entryRoots), following each stage's
// edges in declaration order and visiting each stage once, then a stage some deeper stage reaches by a
// forward edge follows that stage, so a shortcut edge (implement.rerun to integrate) never puts a stage
// before the ones its normal path runs first; a stage no edge reaches follows in declaration order. It
// needs only the declaration, never a built Graph, so a list read can order a task's pipeline without
// resolving result schemas.
func Order(decl contract.WorkType) []contract.Key {
	nexts := make(map[contract.Key][]contract.Key, len(decl.Edges))
	for _, e := range decl.Edges {
		if e.To.Stage != nil {
			nexts[e.From] = append(nexts[e.From], *e.To.Stage)
		}
	}
	seen := make(map[contract.Key]bool, len(decl.Stages))
	level := make(map[contract.Key]int, len(decl.Stages))
	order := make([]contract.Key, 0, len(decl.Stages))
	type visit struct {
		stage contract.Key
		depth int
	}
	roots := entryRoots(decl)
	queue := make([]visit, len(roots))
	for i, r := range roots {
		queue[i] = visit{r, 0}
	}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if seen[cur.stage] {
			continue
		}
		seen[cur.stage] = true
		level[cur.stage] = cur.depth
		order = append(order, cur.stage)
		for _, n := range nexts[cur.stage] {
			queue = append(queue, visit{n, cur.depth + 1})
		}
	}
	forward := forwardEdges(roots, nexts)
	// Edges leading back are left out, so the rounds end; a stage count bounds them anyway.
	for round := 0; round < len(decl.Stages); round++ {
		moved := false
		for _, e := range forward {
			if level[e.from] > level[e.to] {
				level[e.to] = level[e.from] + 1
				moved = true
			}
		}
		if !moved {
			break
		}
	}
	slices.SortStableFunc(order, func(a, b contract.Key) int { return level[a] - level[b] })
	for _, s := range decl.Stages {
		if !seen[s.ID] {
			seen[s.ID] = true
			order = append(order, s.ID)
		}
	}
	return order
}

type stageEdge struct{ from, to contract.Key }

// forwardEdges are the edges of nexts a depth-first walk from roots, in order, meets without returning to a stage
// still on its path: the loops back to an earlier stage are the edges it leaves out.
func forwardEdges(roots []contract.Key, nexts map[contract.Key][]contract.Key) []stageEdge {
	var out []stageEdge
	done := map[contract.Key]bool{}
	onPath := map[contract.Key]bool{}
	var walk func(contract.Key)
	walk = func(from contract.Key) {
		done[from], onPath[from] = true, true
		for _, to := range nexts[from] {
			if onPath[to] {
				continue
			}
			out = append(out, stageEdge{from, to})
			if !done[to] {
				walk(to)
			}
		}
		onPath[from] = false
	}
	for _, r := range roots {
		if !done[r] {
			walk(r)
		}
	}
	return out
}

// Result returns stage's result schema and whether it exists: always for an execute stage,
// never for a deliver one.
func (g *Graph) Result(stage contract.Key) (Result, bool) {
	r, ok := g.results[stage]
	return r, ok
}

// TestReturn is the declaration's test_return edge, nil for a declaration without one: only then do the
// outcomes it names mean more than an ordinary edge.
func (g *Graph) TestReturn() *TestReturn {
	if g.testReturn == nil {
		return nil
	}
	c := *g.testReturn
	return &c
}

// Entry returns the graph's entry stage id, the one a task enters at when its tier has no entry_by_tier row.
func (g *Graph) Entry() contract.Key { return g.entry }

// EntryFor returns the stage a task of tier enters at: its entry_by_tier row, else the entry.
func (g *Graph) EntryFor(tier contract.Tier) contract.Key {
	return EntryOf(contract.WorkType{Entry: g.entry, EntryByTier: g.entryByTier}, tier)
}

// EntryOf is EntryFor on a declaration alone, for a read that never builds a Graph (a queue snapshot).
func EntryOf(decl contract.WorkType, tier contract.Tier) contract.Key {
	if stage, ok := decl.EntryByTier[string(tier)]; ok {
		return stage
	}
	return decl.Entry
}

// entryRoots are the stages a task can enter at, tier entries first (in tier order) and the entry last, so a walk
// from them reads a design-first pipeline in the order a task of that tier runs it.
func entryRoots(decl contract.WorkType) []contract.Key {
	var roots []contract.Key
	for _, tier := range slices.Sorted(maps.Keys(decl.EntryByTier)) {
		if stage := decl.EntryByTier[tier]; !slices.Contains(roots, stage) {
			roots = append(roots, stage)
		}
	}
	if !slices.Contains(roots, decl.Entry) {
		roots = append(roots, decl.Entry)
	}
	return roots
}

// checkEntryByTier checks entry_by_tier: each key is a task tier and each stage exists.
func checkEntryByTier(declared contract.WorkTypeEntryByTier, stages map[contract.Key]contract.WorkTypeStage) error {
	for tier, stage := range declared {
		switch contract.Tier(tier) {
		case contract.TierS, contract.TierM, contract.TierL:
		default:
			return errors.New("graph: entry_by_tier names unknown tier " + tier)
		}
		if _, ok := stages[stage]; !ok {
			return errors.New("graph: entry_by_tier " + tier + " names unknown stage " + string(stage))
		}
	}
	return nil
}

// checkContextFrom checks context_from: it sits on an execute stage only and lists execute stages of the
// declaration, each once, the stage itself included.
func checkContextFrom(list []contract.WorkTypeStage, stages map[contract.Key]contract.WorkTypeStage) error {
	for _, s := range list {
		if len(s.ContextFrom) > 0 && s.Kind != contract.StageKindExecute {
			return errors.New("graph: stage " + string(s.ID) + " context_from sits on a non-execute stage")
		}
		seen := make(map[contract.Key]bool, len(s.ContextFrom))
		for _, from := range s.ContextFrom {
			if seen[from] {
				return errors.New("graph: stage " + string(s.ID) + " context_from lists " + string(from) + " twice")
			}
			seen[from] = true
			target, ok := stages[from]
			if !ok {
				return errors.New("graph: stage " + string(s.ID) + " context_from names unknown stage " + string(from))
			}
			if target.Kind != contract.StageKindExecute {
				return errors.New("graph: stage " + string(s.ID) + " context_from names non-execute stage " + string(from))
			}
		}
	}
	return nil
}

// DecisionAutoDefault reports whether decision gates may apply a cancel default at deadline.
func (g *Graph) DecisionAutoDefault() bool { return g.decisionAutoDefault }

// AcceptsRepoCount reports whether intake.repos lists count.
func (g *Graph) AcceptsRepoCount(count contract.RepoCount) bool { return g.repos[count] }

// WorkspaceKind returns stage's declared agent workspace kind for repoCount (0, 1, or >=2); false
// when stage has no agent sub-object or that slot is null.
func (g *Graph) WorkspaceKind(stage contract.Key, repoCount int) (contract.WorkspaceKind, bool) {
	s, ok := g.stages[stage]
	if !ok || s.Agent == nil {
		return "", false
	}
	var ptr *contract.WorkspaceKind
	switch {
	case repoCount == 0:
		ptr = s.Agent.Workspace.Zero
	case repoCount == 1:
		ptr = s.Agent.Workspace.One
	case repoCount > 1:
		ptr = s.Agent.Workspace.Many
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

// Bound returns edge (from, on)'s max_traversals and exhausted target, and whether it is bounded;
// an unbounded or unknown edge reports false (work-types-and-roles: "Bounded edges").
func (g *Graph) Bound(from contract.Key, on contract.StageOutcome) (maxTraversals int, exhausted contract.EdgeExhausted, ok bool) {
	b, ok := g.bounds[edgeKey{from: from, on: on}]
	if !ok {
		return 0, contract.EdgeExhausted{}, false
	}
	return b.maxTraversals, cloneEdgeExhausted(b.exhausted), true
}

func buildRepoCounts(list []contract.RepoCount) (map[contract.RepoCount]bool, error) {
	out := make(map[contract.RepoCount]bool, len(list))
	for _, c := range list {
		if !validRepoCount(c) {
			return nil, errors.New("graph: unknown repo count " + string(c))
		}
		if out[c] {
			return nil, errors.New("graph: duplicate intake repo count " + string(c))
		}
		out[c] = true
	}
	return out, nil
}

func buildStages(
	list []contract.WorkTypeStage,
	byID map[contract.OutputContract]Result,
	repos map[contract.RepoCount]bool,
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
		if err := validateStage(s, byID, stageResults, repos); err != nil {
			return nil, nil, err
		}
		stages[s.ID] = cloneStage(s)
	}
	return stages, stageResults, nil
}

func validateStage(
	s contract.WorkTypeStage,
	byID map[contract.OutputContract]Result,
	stageResults map[contract.Key]Result,
	repos map[contract.RepoCount]bool,
) error {
	// A human stage runs nothing, so it alone reserves no capacity and carries the human sub-object.
	human := s.Kind == contract.StageKindHuman
	if !human && !validKey(s.Capacity) {
		return errors.New("graph: stage " + string(s.ID) + " has invalid capacity key")
	}
	if !human && s.Human != nil {
		return errors.New("graph: stage " + string(s.ID) + " sets human on a stage of another kind")
	}
	switch s.Kind {
	case contract.StageKindExecute:
		if s.Agent == nil || s.Deliver != nil || s.Check != nil || s.Integrate != nil {
			return errors.New("graph: execute stage " + string(s.ID) + " must set agent alone")
		}
		if err := validateAgent(s, byID, stageResults, repos); err != nil {
			return err
		}
	case contract.StageKindDeliver:
		if s.Deliver == nil || s.Agent != nil || s.Check != nil || s.Integrate != nil {
			return errors.New("graph: deliver stage " + string(s.ID) + " must set deliver alone")
		}
		if !validKey(s.Deliver.Target) {
			return errors.New("graph: deliver stage " + string(s.ID) + " has invalid target key")
		}
		if s.RepoLease == nil {
			return errors.New("graph: deliver stage " + string(s.ID) + " has no repo_lease")
		}
		if len(s.InputFrom) == 0 {
			return errors.New("graph: deliver stage " + string(s.ID) + " lists no input_from")
		}
	case contract.StageKindCheck:
		if s.Check == nil || s.Agent != nil || s.Deliver != nil || s.Integrate != nil {
			return errors.New("graph: check stage " + string(s.ID) + " must set check alone")
		}
		if !validKey(s.Check.Image) {
			return errors.New("graph: check stage " + string(s.ID) + " has invalid image key")
		}
		if len(s.InputFrom) == 0 {
			return errors.New("graph: check stage " + string(s.ID) + " lists no input_from")
		}
	case contract.StageKindIntegrate:
		if s.Integrate == nil || s.Agent != nil || s.Deliver != nil || s.Check != nil {
			return errors.New("graph: integrate stage " + string(s.ID) + " must set integrate alone")
		}
		if len(s.InputFrom) == 0 {
			return errors.New("graph: integrate stage " + string(s.ID) + " lists no input_from")
		}
		// The repo lease's admission rule is what serialises integrate runs per repo.
		if s.RepoLease == nil || s.RepoLease.From != contract.StageRepoLeaseFromTaskPrimary {
			return errors.New("graph: integrate stage " + string(s.ID) + " needs a task_primary repo_lease")
		}
		if len(repos) != 1 || !repos[contract.RepoCountOne] {
			return errors.New("graph: integrate stage " + string(s.ID) + " needs intake.repos to be exactly one")
		}
	case contract.StageKindHuman:
		if s.Human == nil || s.Agent != nil || s.Deliver != nil || s.Check != nil || s.Integrate != nil {
			return errors.New("graph: human stage " + string(s.ID) + " must set human alone")
		}
		if s.Capacity != "" || s.RepoLease != nil || len(s.InputFrom) > 0 || len(s.ContextFrom) > 0 {
			return errors.New("graph: human stage " + string(s.ID) + " takes no capacity, repo_lease, input_from or context_from")
		}
	default:
		return errors.New("graph: unknown stage kind " + string(s.Kind))
	}
	return nil
}

func validateAgent(
	s contract.WorkTypeStage,
	byID map[contract.OutputContract]Result,
	stageResults map[contract.Key]Result,
	repos map[contract.RepoCount]bool,
) error {
	a := s.Agent
	if !validKey(a.Role) {
		return errors.New("graph: execute stage " + string(s.ID) + " has invalid role key")
	}
	if !validKey(a.Image) {
		return errors.New("graph: execute stage " + string(s.ID) + " has invalid image key")
	}
	for _, p := range a.Permissions {
		switch p {
		case contract.PermissionRo, contract.PermissionRw, contract.PermissionWeb:
		default:
			return errors.New("graph: stage " + string(s.ID) + " names unknown permission " + string(p))
		}
	}
	for count, kind := range map[contract.RepoCount]*contract.WorkspaceKind{
		contract.RepoCountZero: a.Workspace.Zero,
		contract.RepoCountOne:  a.Workspace.One,
		contract.RepoCountMany: a.Workspace.Many,
	} {
		if (kind != nil) != repos[count] {
			return errors.New("graph: stage " + string(s.ID) + " workspace slot " + string(count) + " disagrees with intake.repos")
		}
		if kind != nil && !validWorkspaceKind(*kind) {
			return errors.New("graph: stage " + string(s.ID) + " names unknown workspace kind " + string(*kind))
		}
	}
	if err := checkRwPairing(s, a); err != nil {
		return err
	}
	r, ok := byID[a.ResultSchema]
	if !ok {
		return errors.New("graph: execute stage " + string(s.ID) + " names an unloaded result schema " + string(a.ResultSchema))
	}
	stageResults[s.ID] = r
	return nil
}

// checkRwPairing enforces the x-faro-loader-rule on rw: permission rw goes with a writable workspace (slot
// one rw-main or slot zero workdir), rw-main goes with image repo-toolchain, and a writable slot leaves the
// other two null; workdir sits in slot zero alone.
func checkRwPairing(s contract.WorkTypeStage, a *contract.StageAgent) error {
	is := func(kind *contract.WorkspaceKind, want contract.WorkspaceKind) bool {
		return kind != nil && *kind == want
	}
	rwMain := is(a.Workspace.One, contract.WorkspaceKindRwMain)
	workdir := is(a.Workspace.Zero, contract.WorkspaceKindWorkdir)
	stray := is(a.Workspace.One, contract.WorkspaceKindWorkdir) || is(a.Workspace.Many, contract.WorkspaceKindWorkdir)
	var err string
	switch {
	case stray:
		err = "workspace workdir only in slot zero"
	case slices.Contains(a.Permissions, contract.PermissionRw) != (rwMain || workdir):
		err = "permission rw exactly with workspace rw-main in slot one or workdir in slot zero"
	case rwMain != (a.Image == unbuiltImageKey):
		err = "workspace rw-main exactly with image repo-toolchain"
	case rwMain && (a.Workspace.Zero != nil || a.Workspace.Many != nil):
		err = "workspace rw-main with slots zero and many null"
	case workdir && (a.Workspace.One != nil || a.Workspace.Many != nil):
		err = "workspace workdir with slots one and many null"
	}
	if err != "" {
		return errors.New("graph: stage " + string(s.ID) + " pairs " + err)
	}
	return nil
}

func checkInputFrom(list []contract.WorkTypeStage, stages map[contract.Key]contract.WorkTypeStage) error {
	for _, s := range list {
		seen := make(map[contract.Key]bool, len(s.InputFrom))
		for _, from := range s.InputFrom {
			if seen[from] {
				return errors.New("graph: stage " + string(s.ID) + " input_from lists " + string(from) + " twice")
			}
			seen[from] = true
			target, ok := stages[from]
			if !ok {
				return errors.New("graph: stage " + string(s.ID) + " input_from names unknown stage " + string(from))
			}
			switch {
			case s.Kind == contract.StageKindCheck:
				// A check stage takes input only from an rw-main execute stage or an integrate stage, the stages
				// that record an output commit (work-types-and-roles: "Check inputs").
				if target.Kind != contract.StageKindIntegrate && !isRwMainExecute(target) {
					return errors.New("graph: check stage " + string(s.ID) + " input_from names non-rw-main stage " + string(from))
				}
			case s.Kind == contract.StageKindIntegrate:
				// An integrate stage lands what a check passed.
				if target.Kind != contract.StageKindCheck {
					return errors.New("graph: integrate stage " + string(s.ID) + " input_from names non-check stage " + string(from))
				}
			case target.Kind == contract.StageKindIntegrate:
				// Only a writable stage can act on a failed landing.
				if !isRwMainExecute(s) {
					return errors.New("graph: stage " + string(s.ID) + " input_from names integrate stage " + string(from) + " but is not an rw-main execute stage")
				}
			case target.Kind != contract.StageKindExecute && target.Kind != contract.StageKindCheck:
				return errors.New("graph: stage " + string(s.ID) + " input_from names non-execute stage " + string(from))
			}
		}
	}
	return nil
}

func checkRepoLeases(list []contract.WorkTypeStage, repos map[contract.RepoCount]bool) error {
	for _, s := range list {
		if s.RepoLease == nil {
			continue
		}
		rl := s.RepoLease
		switch rl.From {
		case contract.StageRepoLeaseFromTaskPrimary:
			if rl.RepoID != nil {
				return errors.New("graph: stage " + string(s.ID) + " repo_lease from task_primary names a repo")
			}
			if repos[contract.RepoCountZero] {
				return errors.New("graph: stage " + string(s.ID) + " repo_lease from task_primary needs intake.repos without zero")
			}
		case contract.StageRepoLeaseFromConfig:
			if rl.RepoID == nil || !validKey(*rl.RepoID) {
				return errors.New("graph: stage " + string(s.ID) + " repo_lease from config names no repo")
			}
		default:
			return errors.New("graph: stage " + string(s.ID) + " names unknown repo_lease.from " + string(rl.From))
		}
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

// checkHumanGates requires each human stage's gate to be listed in gate_kinds and to have an option that leaves the
// stage, else entering it could never end.
func checkHumanGates(list []contract.WorkTypeStage, gateKinds map[contract.GateKind]bool, producible map[contract.Key][]contract.StageOutcome) error {
	for _, s := range list {
		if s.Kind != contract.StageKindHuman {
			continue
		}
		if !gateKinds[s.Human.Gate] {
			return errors.New("graph: human stage " + string(s.ID) + " opens unlisted gate kind " + string(s.Human.Gate))
		}
		if len(producible[s.ID]) == 0 {
			return errors.New("graph: human stage " + string(s.ID) + " opens gate kind " + string(s.Human.Gate) + ", which has no advance option")
		}
	}
	return nil
}

func buildEdges(
	list []contract.Edge,
	stages map[contract.Key]contract.WorkTypeStage,
	producible map[contract.Key][]contract.StageOutcome,
	stageResults map[contract.Key]Result,
	gateKinds map[contract.GateKind]bool,
) (map[edgeKey]contract.EdgeTo, map[contract.Key][]contract.Key, map[contract.OutcomeCode]bool, map[edgeKey]boundEdge, error) {
	edges := make(map[edgeKey]contract.EdgeTo, len(list))
	nexts := make(map[contract.Key][]contract.Key)
	ends := make(map[contract.OutcomeCode]bool)
	bounds := make(map[edgeKey]boundEdge)
	for _, e := range list {
		if !validKey(e.From) {
			return nil, nil, nil, nil, errors.New("graph: invalid edge source stage key " + string(e.From))
		}
		if e.To.Stage != nil && !validKey(*e.To.Stage) {
			return nil, nil, nil, nil, errors.New("graph: invalid edge target stage key " + string(*e.To.Stage))
		}
		if countTargets(e.To) != 1 {
			return nil, nil, nil, nil, errors.New("graph: edge must have exactly one target")
		}
		src, ok := stages[e.From]
		if !ok {
			return nil, nil, nil, nil, errors.New("graph: edge from unknown stage " + string(e.From))
		}
		k := edgeKey{from: e.From, on: e.On}
		if _, dup := edges[k]; dup {
			return nil, nil, nil, nil, errors.New("graph: duplicate edge " + string(e.From) + "/" + string(e.On))
		}
		if !slices.Contains(producible[e.From], e.On) {
			return nil, nil, nil, nil, errors.New("graph: outcome " + string(e.On) + " not producible by " + string(e.From))
		}
		// A human stage is entered at submit or release alone and answered to an end.
		if src.Kind == contract.StageKindHuman && e.To.End == nil {
			return nil, nil, nil, nil, errors.New("graph: edge " + string(e.From) + "/" + string(e.On) + " of a human stage must lead to an end")
		}
		if e.To.Stage != nil {
			target, ok := stages[*e.To.Stage]
			if !ok {
				return nil, nil, nil, nil, errors.New("graph: edge to unknown stage " + string(*e.To.Stage))
			}
			if target.Kind == contract.StageKindHuman {
				return nil, nil, nil, nil, errors.New("graph: edge " + string(e.From) + "/" + string(e.On) + " leads to human stage " + string(*e.To.Stage) + ", which only an entry may name")
			}
			nexts[e.From] = append(nexts[e.From], *e.To.Stage)
		}
		if e.To.Gate != nil {
			if !gateKinds[*e.To.Gate] {
				return nil, nil, nil, nil, errors.New("graph: edge to unlisted gate kind " + string(*e.To.Gate))
			}
			if !gateEdgeHasContext(*e.To.Gate, src, stageResults, e.On) {
				return nil, nil, nil, nil, errors.New("graph: edge " + string(e.From) + "/" + string(e.On) + " does not provide context for gate kind " + string(*e.To.Gate))
			}
		}
		if e.To.End != nil {
			ends[*e.To.End] = true
		}
		if err := validateBoundedEdge(e, gateKinds); err != nil {
			return nil, nil, nil, nil, err
		}
		if e.MaxTraversals != nil {
			bounds[k] = boundEdge{maxTraversals: *e.MaxTraversals, exhausted: *e.Exhausted}
		}
		if e.Exhausted != nil && e.Exhausted.End != nil {
			ends[*e.Exhausted.End] = true
		}
		edges[k] = cloneEdgeTo(e.To)
	}
	return edges, nexts, ends, bounds, nil
}

// validateBoundedEdge enforces work-type.v2's bounded-edge loader rule: max_traversals and
// exhausted come together, only on an edge to a stage, and exhausted names exactly one of a
// listed failure gate (never decision, which needs the agent's question) or an end
// (work-types-and-roles: "Bounded edges"; "Exhausted gate").
func validateBoundedEdge(e contract.Edge, gateKinds map[contract.GateKind]bool) error {
	id := string(e.From) + "/" + string(e.On)
	switch {
	case e.MaxTraversals == nil && e.Exhausted == nil:
		return nil
	case e.MaxTraversals == nil || e.Exhausted == nil:
		return errors.New("graph: edge " + id + " declares max_traversals exactly when it declares exhausted")
	case e.To.Stage == nil:
		return errors.New("graph: edge " + id + " bounds an edge that does not target a stage")
	}
	switch ex := e.Exhausted; {
	case ex.Gate != nil && ex.End == nil:
		if *ex.Gate != contract.GateKindFailure {
			return errors.New("graph: edge " + id + " exhausted gate must be failure")
		}
		if !gateKinds[*ex.Gate] {
			return errors.New("graph: edge " + id + " exhausted gate kind not listed in gate_kinds")
		}
	case ex.End != nil && ex.Gate == nil:
	default:
		return errors.New("graph: edge " + id + " exhausted must name exactly one of gate or end")
	}
	return nil
}

// checkAcyclicWithoutBoundedEdges applies Kahn's algorithm to decl's to.stage edges, a bounded
// edge and an integrate stage's unchecked edge removed, and fails naming a stage still on a cycle
// (work-types-and-roles: "Bounded edges"). unchecked is taken when main moved from outside under a
// landing batch, which is never the task's doing, so no count may end the task on it.
func checkAcyclicWithoutBoundedEdges(list []contract.Edge, stages map[contract.Key]contract.WorkTypeStage) error {
	ids := stageIDsSorted(stages)
	indegree := make(map[contract.Key]int, len(ids))
	adj := make(map[contract.Key][]contract.Key)
	for _, id := range ids {
		indegree[id] = 0
	}
	for _, e := range list {
		if e.To.Stage == nil || e.MaxTraversals != nil ||
			(stages[e.From].Kind == contract.StageKindIntegrate && e.On == contract.StageOutcomeUnchecked) {
			continue
		}
		adj[e.From] = append(adj[e.From], *e.To.Stage)
		indegree[*e.To.Stage]++
	}
	queue := make([]contract.Key, 0, len(ids))
	for _, id := range ids {
		if indegree[id] == 0 {
			queue = append(queue, id)
		}
	}
	visited := 0
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		visited++
		for _, next := range adj[cur] {
			indegree[next]--
			if indegree[next] == 0 {
				queue = append(queue, next)
			}
		}
	}
	if visited == len(ids) {
		return nil
	}
	if cyc := cycleStage(ids, adj); cyc != "" {
		return errors.New("graph: stage " + string(cyc) + " sits on a cycle no bounded edge breaks")
	}
	return errors.New("graph: declaration has a cycle no bounded edge breaks")
}

// cycleStage is a stage on a cycle of adj, found by DFS back-edge detection, never a stage that
// only leaves the cycle (work-types-and-roles: "Acyclic without bounded edges"): Kahn's own
// leftover set mixes the two, since an edge into a leaf from a cycle member leaves the leaf with
// positive indegree too.
func cycleStage(ids []contract.Key, adj map[contract.Key][]contract.Key) contract.Key {
	const (
		white = 0
		gray  = 1
		black = 2
	)
	color := make(map[contract.Key]int, len(ids))
	var found contract.Key
	var visit func(id contract.Key) bool
	visit = func(id contract.Key) bool {
		color[id] = gray
		for _, next := range adj[id] {
			switch color[next] {
			case gray:
				found = next
				return true
			case white:
				if visit(next) {
					return true
				}
			}
		}
		color[id] = black
		return false
	}
	for _, id := range ids {
		if color[id] == white && visit(id) {
			return found
		}
	}
	return ""
}

// checkProtectOutputsOf applies work-type.v2's loader rule: protect_outputs_of sits only on an
// agent stage whose workspace slot one is rw-main and lists other such execute stages, each once
// (work-types-and-roles: "Protected outputs").
func checkProtectOutputsOf(stages map[contract.Key]contract.WorkTypeStage) error {
	for _, id := range stageIDsSorted(stages) {
		s := stages[id]
		if s.Agent == nil || len(s.Agent.ProtectOutputsOf) == 0 {
			continue
		}
		if !isRwMainExecute(s) {
			return errors.New("graph: stage " + string(id) + " declares protect_outputs_of without workspace rw-main")
		}
		for _, name := range s.Agent.ProtectOutputsOf {
			if name == id {
				return errors.New("graph: stage " + string(id) + " protect_outputs_of names itself")
			}
			target, ok := stages[name]
			if !ok || !isRwMainExecute(target) {
				return errors.New("graph: stage " + string(id) + " protect_outputs_of names non-rw-main stage " + string(name))
			}
		}
	}
	return nil
}

// checkTestReturn applies work-type.v2's test_return loader rule: at most one such edge; it leaves an agent stage
// to another stage, is bounded, and its target writes the protected paths and answers on done and on each outcome its
// rules make an answer back to the source. The source need not protect the target's output: a return may be
// optional.
func checkTestReturn(list []contract.Edge, stages map[contract.Key]contract.WorkTypeStage) (*TestReturn, error) {
	var found *TestReturn
	for _, e := range list {
		if !e.TestReturn {
			continue
		}
		id := string(e.From) + "/" + string(e.On)
		switch {
		case found != nil:
			return nil, errors.New("graph: more than one edge declares test_return")
		case e.To.Stage == nil || e.MaxTraversals == nil:
			return nil, errors.New("graph: test_return edge " + id + " must target a stage and declare max_traversals")
		}
		src, to := stages[e.From], stages[*e.To.Stage]
		if src.Agent == nil || *e.To.Stage == e.From {
			return nil, errors.New("graph: test_return edge " + id + " must leave an agent stage for another stage")
		}
		if to.Agent == nil || !to.Agent.WritesProtectedPaths {
			return nil, errors.New("graph: test_return edge " + id + " must target a stage that declares writes_protected_paths")
		}
		// Both answers send the task straight back, unbounded: a bound spent by the author's first run would
		// open a gate on a valid correction while core already records the dispute as answered.
		answers := append([]contract.StageOutcome{contract.StageOutcomeDone}, answersOf(to, e.From, e.On)...)
		for _, answer := range answers {
			if !slices.ContainsFunc(list, func(b contract.Edge) bool {
				return b.From == to.ID && b.On == answer && b.To.Stage != nil && *b.To.Stage == e.From &&
					b.MaxTraversals == nil && b.Exhausted == nil
			}) {
				return nil, errors.New("graph: test_return edge " + id + " needs an unbounded " + string(answer) + " edge from its target back to its source")
			}
		}
		// Each side reads the other's result and checkout through input_from; without them the author answers
		// code it never sees, or the rerun starts from a tree that drops the author's fix or its own earlier code.
		if !slices.Contains(to.InputFrom, e.From) || !slices.Contains(to.InputFrom, to.ID) ||
			!slices.Contains(src.InputFrom, to.ID) || !slices.Contains(src.InputFrom, src.ID) {
			return nil, errors.New("graph: test_return edge " + id + " needs the target's input_from to name the source and itself, and the source's to name the target and itself")
		}
		found = &TestReturn{Implementer: e.From, Author: *e.To.Stage, On: e.On, Answers: answers}
	}
	return found, nil
}

// IsProtectedHandoff reports whether on is one of the two outcomes, faro's own, a protected_return edge leaves on.
func IsProtectedHandoff(on contract.StageOutcome) bool {
	return on == contract.StageOutcomeProtectedEdit || on == contract.StageOutcomeConflictProtected
}

// checkProtectedReturn applies work-type.v2's protected_return loader rule: an edge declares it exactly when it leaves
// on protected_edit or conflict_protected; it leaves an rw-main agent stage on protected_edit or an integrate stage
// on conflict_protected, and leads to a stage that declares writes_protected_paths or to a decision gate, where the
// owner makes the change.
func checkProtectedReturn(list []contract.Edge, stages map[contract.Key]contract.WorkTypeStage) error {
	for _, e := range list {
		id := string(e.From) + "/" + string(e.On)
		if e.ProtectedReturn != IsProtectedHandoff(e.On) {
			return errors.New("graph: edge " + id + " declares protected_return exactly when it leaves on protected_edit or conflict_protected")
		}
		if !e.ProtectedReturn {
			continue
		}
		src := stages[e.From]
		switch {
		case e.On == contract.StageOutcomeProtectedEdit && !isRwMainExecute(src):
			return errors.New("graph: protected_return edge " + id + " must leave an rw-main agent stage")
		case e.On == contract.StageOutcomeConflictProtected && src.Kind != contract.StageKindIntegrate:
			return errors.New("graph: protected_return edge " + id + " must leave an integrate stage")
		case e.To.Gate != nil && *e.To.Gate != contract.GateKindDecision:
			return errors.New("graph: protected_return edge " + id + " must lead to a stage or a decision gate")
		case e.To.Stage != nil && (stages[*e.To.Stage].Agent == nil || !stages[*e.To.Stage].Agent.WritesProtectedPaths):
			return errors.New("graph: protected_return edge " + id + " must target a stage that declares writes_protected_paths")
		case e.To.End != nil:
			return errors.New("graph: protected_return edge " + id + " must lead to a stage or a decision gate")
		}
	}
	return nil
}

// answersOf is the outcomes of stage whose rule makes them an answer to the return that stage from ended on: those
// allowed only right after it.
func answersOf(s contract.WorkTypeStage, from contract.Key, on contract.StageOutcome) []contract.StageOutcome {
	var out []contract.StageOutcome
	for outcome, rule := range s.Agent.Outcomes {
		if p := rule.OnlyAfter; p != nil && p.Stage == from && p.Outcome == on {
			out = append(out, contract.StageOutcome(outcome))
		}
	}
	slices.Sort(out)
	return out
}

// checkWritesProtectedPaths applies work-type.v2's loader rule: writes_protected_paths sits only
// on an rw-main execute stage whose output some other stage's protect_outputs_of names, since what
// it wrote is then protected by that stage's output instead of by the repo contract, or
// that the test_return edge or a protected_return edge targets, the author of the oracle machinery
// (work-types-and-roles: "Who writes protected paths").
func checkWritesProtectedPaths(stages map[contract.Key]contract.WorkTypeStage, edges []contract.Edge) error {
	protected := make(map[contract.Key]bool, len(stages))
	for _, e := range edges {
		if (e.TestReturn || e.ProtectedReturn) && e.To.Stage != nil {
			protected[*e.To.Stage] = true
		}
	}
	for _, s := range stages {
		if s.Agent == nil {
			continue
		}
		for _, name := range s.Agent.ProtectOutputsOf {
			protected[name] = true
		}
	}
	for _, id := range stageIDsSorted(stages) {
		s := stages[id]
		if s.Agent == nil || !s.Agent.WritesProtectedPaths {
			continue
		}
		if !isRwMainExecute(s) || !protected[id] {
			return errors.New("graph: stage " + string(id) + " declares writes_protected_paths without a stage that protects its output or a test or protected return to it")
		}
	}
	return nil
}

func isRwMainExecute(s contract.WorkTypeStage) bool {
	return s.Kind == contract.StageKindExecute && s.Agent != nil &&
		s.Agent.Workspace.One != nil && *s.Agent.Workspace.One == contract.WorkspaceKindRwMain
}

func stageIDsSorted(stages map[contract.Key]contract.WorkTypeStage) []contract.Key {
	ids := make([]contract.Key, 0, len(stages))
	for id := range stages {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

func checkCompleteness(stages []contract.WorkTypeStage, edges map[edgeKey]contract.EdgeTo, producible map[contract.Key][]contract.StageOutcome) error {
	for _, s := range stages {
		for _, o := range producible[s.ID] {
			if _, ok := edges[edgeKey{from: s.ID, on: o}]; !ok {
				return errors.New("graph: stage " + string(s.ID) + " missing edge for outcome " + string(o))
			}
		}
	}
	return nil
}

func checkReachable(roots []contract.Key, stages map[contract.Key]contract.WorkTypeStage, nexts map[contract.Key][]contract.Key) error {
	seen := make(map[contract.Key]bool, len(stages))
	stack := slices.Clone(roots)
	for len(stack) > 0 {
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if seen[cur] {
			continue
		}
		seen[cur] = true
		stack = append(stack, nexts[cur]...)
	}
	for _, id := range slices.Sorted(maps.Keys(stages)) {
		if !seen[id] {
			return errors.New("graph: stage " + string(id) + " is reachable from no entry")
		}
	}
	return nil
}

// EndsOnFailure reports whether the declaration ends the task done(failed) on a failure of class, instead of
// following the retry ladder.
func (g *Graph) EndsOnFailure(class contract.FailureClass) bool {
	return slices.Contains(g.endsOnFailure, class)
}

// FailedOutcome is the outcome a task ends with when a failure class its declaration lists in ends_on_failure
// ends it.
const FailedOutcome contract.OutcomeCode = "failed"

func checkTerminalOutcomes(declared []contract.OutcomeCode, endsOnFailure []contract.FailureClass, reached map[contract.OutcomeCode]bool) error {
	if slices.Contains(endsOnFailure, contract.FailureClassLimit) {
		return errors.New("graph: ends_on_failure lists limit, a wait")
	}
	ends := maps.Clone(reached)
	if len(endsOnFailure) > 0 {
		ends[FailedOutcome] = true
	}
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
		return errors.New("graph: terminal_outcomes differ from reachable end outcomes (ends_on_failure adds failed)")
	}
	for o := range ends {
		if !declSet[o] {
			return errors.New("graph: terminal_outcomes missing end outcome " + string(o) + " (ends_on_failure adds failed)")
		}
	}
	return nil
}

func checkAliases(aliases []contract.WorkTypeIntakeAliasesElem, repos map[contract.RepoCount]bool) error {
	seen := make(map[contract.Key]bool, len(aliases))
	for _, a := range aliases {
		if !validKey(a.Name) {
			return errors.New("graph: invalid alias name " + string(a.Name))
		}
		if seen[a.Name] {
			return errors.New("graph: duplicate alias " + string(a.Name))
		}
		seen[a.Name] = true
		if !validRepoCount(a.Repos) {
			return errors.New("graph: alias " + string(a.Name) + " names unknown repos slot " + string(a.Repos))
		}
		if !repos[a.Repos] {
			return errors.New("graph: alias " + string(a.Name) + " targets a repo count intake.repos does not take")
		}
	}
	return nil
}

// ReservedToolchainImageKey is reserved for the repo contract's toolchain image (work-type.v2),
// resolved by the repo contract rather than a config row.
const ReservedToolchainImageKey = contract.Key("repo-toolchain")

const unbuiltImageKey = ReservedToolchainImageKey

// checkStatusAndCapabilities applies work-type.v2's status/gaps rule: an active declaration names
// no gap; a preview names at least one.
func checkStatusAndCapabilities(decl contract.WorkType) error {
	switch decl.Status {
	case contract.WorkTypeStatusPreview:
		if len(decl.Gaps) == 0 {
			return errors.New("graph: preview work type " + string(decl.Name) + " names no gap")
		}
		return nil
	case contract.WorkTypeStatusActive, "":
		if len(decl.Gaps) > 0 {
			return errors.New("graph: work type " + string(decl.Name) + " is active but names gap " + string(decl.Gaps[0]))
		}
		return nil
	default:
		return errors.New("graph: work type " + string(decl.Name) + " has unknown status " + string(decl.Status))
	}
}

// producibleByStage is, per stage, the outcomes an edge from it may and must name: an execute stage's result schema's
// status enum, a deliver stage's delivery.v2 keys, a check's and an integrate's fixed ones, and the two outcomes
// faro itself produces only when the declaration opts in (task 20166): protected_edit on an execute stage one of
// whose rules returns protected edits, conflict_protected on an integrate stage an edge declaring protected_return
// leaves on it.
func producibleByStage(
	list []contract.WorkTypeStage, stageResults map[contract.Key]Result, edges []contract.Edge,
) (map[contract.Key][]contract.StageOutcome, error) {
	out := make(map[contract.Key][]contract.StageOutcome, len(list))
	for _, s := range list {
		var keys []contract.StageOutcome
		switch s.Kind {
		case contract.StageKindExecute:
			r, ok := stageResults[s.ID]
			if !ok {
				return nil, errors.New("graph: stage " + string(s.ID) + " has no resolved result schema")
			}
			keys = slices.Clone(r.RoutingKeys)
			if slices.ContainsFunc(slices.Collect(maps.Values(s.Agent.Outcomes)), func(r contract.OutcomeRule) bool {
				return r.ProtectedEdit == contract.OutcomeRuleProtectedEditReturn
			}) {
				keys = append(keys, contract.StageOutcomeProtectedEdit)
			}
		case contract.StageKindDeliver:
			keys = []contract.StageOutcome{contract.StageOutcomeDelivered, contract.StageOutcomeRejected}
		case contract.StageKindCheck:
			keys = []contract.StageOutcome{contract.StageOutcomePassed, contract.StageOutcomeFailed}
		case contract.StageKindIntegrate:
			keys = []contract.StageOutcome{contract.StageOutcomeLanded, contract.StageOutcomeSkipped, contract.StageOutcomeConflict,
				contract.StageOutcomeUnchecked}
			if slices.ContainsFunc(edges, func(e contract.Edge) bool {
				return e.From == s.ID && e.On == contract.StageOutcomeConflictProtected && e.ProtectedReturn
			}) {
				keys = append(keys, contract.StageOutcomeConflictProtected)
			}
		case contract.StageKindHuman:
			spec, ok := contract.GateKindTable(s.Human.Gate)
			if !ok {
				return nil, errors.New("graph: human stage " + string(s.ID) + " names unknown gate kind " + string(s.Human.Gate))
			}
			for _, o := range spec.FixedOptions {
				if o.Effect == contract.GateEffectAdvance {
					keys = append(keys, contract.StageOutcome(o.ID))
				}
			}
		default:
			return nil, errors.New("graph: unknown stage kind " + string(s.Kind))
		}
		out[s.ID] = keys
	}
	return out, nil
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

func validRepoCount(c contract.RepoCount) bool {
	switch c {
	case contract.RepoCountZero, contract.RepoCountOne, contract.RepoCountMany:
		return true
	default:
		return false
	}
}

func validWorkspaceKind(k contract.WorkspaceKind) bool {
	switch k {
	case contract.WorkspaceKindDir, contract.WorkspaceKindRoMain, contract.WorkspaceKindRoMainSet, contract.WorkspaceKindRwMain, contract.WorkspaceKindWorkdir:
		return true
	default:
		return false
	}
}

func validGateKind(k contract.GateKind) bool {
	switch k {
	case contract.GateKindDecision, contract.GateKindFailure, contract.GateKindAction:
		return true
	default:
		return false
	}
}

// gateEdgeHasContext requires a decision gate edge to leave an execute stage whose result schema
// carries the envelope's question, and a failure gate edge to leave a deliver stage's rejected or
// a check stage's failed. An integrate stage's failure opens a gate only through an exhausted bound.
func gateEdgeHasContext(kind contract.GateKind, s contract.WorkTypeStage, stageResults map[contract.Key]Result, on contract.StageOutcome) bool {
	switch kind {
	case contract.GateKindDecision:
		// A protected handoff asks the owner with a question faro builds, so its source needs none of its own.
		if IsProtectedHandoff(on) {
			return true
		}
		if s.Kind != contract.StageKindExecute {
			return false
		}
		r, ok := stageResults[s.ID]
		return ok && r.Question
	case contract.GateKindFailure:
		switch s.Kind {
		case contract.StageKindDeliver:
			return on == contract.StageOutcomeRejected
		case contract.StageKindCheck:
			return on == contract.StageOutcomeFailed
		case contract.StageKindExecute, contract.StageKindIntegrate, contract.StageKindHuman:
			return false
		default:
			return false
		}
	case contract.GateKindAction:
		// Only entering a human stage opens one: it asks the task's brief, which no edge carries.
		return false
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
	if s.InputFrom != nil {
		out.InputFrom = slices.Clone(s.InputFrom)
	}
	if s.ContextFrom != nil {
		out.ContextFrom = slices.Clone(s.ContextFrom)
	}
	if s.RepoLease != nil {
		rl := *s.RepoLease
		rl.RepoID = copyPtr(s.RepoLease.RepoID)
		out.RepoLease = &rl
	}
	if s.Agent != nil {
		a := *s.Agent
		a.Permissions = slices.Clone(s.Agent.Permissions)
		a.ProtectOutputsOf = slices.Clone(s.Agent.ProtectOutputsOf)
		a.Workspace = contract.StageAgentWorkspace{
			Zero: copyPtr(s.Agent.Workspace.Zero),
			One:  copyPtr(s.Agent.Workspace.One),
			Many: copyPtr(s.Agent.Workspace.Many),
		}
		a.Params = cloneParams(s.Agent.Params)
		a.Outcomes = cloneOutcomes(s.Agent.Outcomes)
		out.Agent = &a
	}
	out.Human = copyPtr(s.Human)
	if s.Deliver != nil {
		d := *s.Deliver
		d.Params = cloneDeliverParams(s.Deliver.Params)
		out.Deliver = &d
	}
	if s.Integrate != nil {
		i := *s.Integrate
		i.Params = maps.Clone(s.Integrate.Params)
		out.Integrate = &i
	}
	return out
}

func cloneOutcomes(rules contract.StageAgentOutcomes) contract.StageAgentOutcomes {
	if rules == nil {
		return nil
	}
	out := make(contract.StageAgentOutcomes, len(rules))
	for name, r := range rules {
		r.NotAfter, r.OnlyAfter, r.TreePolicy = copyPtr(r.NotAfter), copyPtr(r.OnlyAfter), copyPtr(r.TreePolicy)
		r.RequiredMembers = slices.Clone(r.RequiredMembers)
		r.TreePolicyAfter = slices.Clone(r.TreePolicyAfter)
		out[name] = r
	}
	return out
}

func copyPtr[T any](p *T) *T {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func cloneParams(p contract.StageAgentParams) contract.StageAgentParams {
	if p == nil {
		return nil
	}
	out := make(contract.StageAgentParams, len(p))
	for k, v := range p {
		out[k] = v
	}
	return out
}

func cloneDeliverParams(p contract.StageDeliverParams) contract.StageDeliverParams {
	if p == nil {
		return nil
	}
	out := make(contract.StageDeliverParams, len(p))
	for k, v := range p {
		out[k] = v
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

func cloneEdgeExhausted(ex contract.EdgeExhausted) contract.EdgeExhausted {
	var out contract.EdgeExhausted
	if ex.Gate != nil {
		v := *ex.Gate
		out.Gate = &v
	}
	if ex.End != nil {
		v := *ex.End
		out.End = &v
	}
	return out
}
