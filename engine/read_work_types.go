package engine

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/graph"
	"github.com/Shiftuia/faro/core/pricing"
	"github.com/Shiftuia/faro/core/queue"
	"github.com/Shiftuia/faro/store"
)

// anyTier is the routing table's wildcard tier: a read of declarations has no task, so it asks
// routing which model a stage gets when nothing narrower than the table's tier-* rows applies.
const anyTier contract.Tier = "*"

// WorkTypes reads the declarations of the latest config.applied, sorted by name, with their
// routes and pinned task counts, in three statements however many there are.
func WorkTypes(
	ctx context.Context, db *sql.DB, cfg contract.Config, roles Roles, models pricing.Catalog,
) (contract.WorkTypeList, error) {
	out := contract.WorkTypeList{Schema: "faro.api.v1.work_type_list", Items: []contract.WorkTypeEntry{}}
	skills, err := Live{Roles: roles}.skills(ctx)
	if err != nil {
		return contract.WorkTypeList{}, fmt.Errorf("engine: work types: %w", err)
	}
	err = store.ReadTx(ctx, db, func(tx *sql.Tx) error {
		w := &writer{q: store.New(tx)}
		applied, err := w.appliedTypes(ctx)
		if err != nil {
			return err
		}
		counts, err := w.q.WorkTypePinCounts(ctx)
		if err != nil {
			return err
		}
		pinned := make(map[string]contract.WorkTypeEntryTasks, len(counts))
		openByName := map[contract.Key]int{}
		for _, c := range counts {
			pinned[c.Sha256] = contract.WorkTypeEntryTasks{Open: int(c.Open), Total: int(c.Total)}
			openByName[contract.Key(c.Name)] += int(c.Open)
		}
		for _, a := range applied {
			tasks := pinned[string(a.ref.SHA256)]
			tasks.OpenAllRevisions = openByName[a.decl.Name]
			out.Items = append(out.Items, workTypeEntry(cfg, skills.roles, models, a.ref, a.decl, tasks))
		}
		return nil
	})
	if err != nil {
		return contract.WorkTypeList{}, fmt.Errorf("engine: work types: %w", err)
	}
	slices.SortFunc(out.Items, func(a, b contract.WorkTypeEntry) int { return strings.Compare(string(a.Name), string(b.Name)) })
	return out, nil
}

// appliedType is one work type of the latest config.applied: its pin and stored declaration.
type appliedType struct {
	ref  contract.WorkTypeRef
	decl contract.WorkType
}

// appliedTypes reads every applied work type in two statements, without building a graph. An applied pin whose
// declaration is not stored is an error.
func (w *writer) appliedTypes(ctx context.Context) ([]appliedType, error) {
	refs, err := w.appliedRefs(ctx)
	if err != nil {
		return nil, err
	}
	shas := make([]string, len(refs))
	for i, ref := range refs {
		shas[i] = string(ref.SHA256)
	}
	decls, err := w.appliedDeclarations(ctx, shas)
	if err != nil {
		return nil, err
	}
	out := make([]appliedType, len(refs))
	for i, ref := range refs {
		decl, ok := decls[string(ref.SHA256)]
		if !ok {
			return nil, fmt.Errorf("work type %s is applied but not stored", ref.SHA256)
		}
		out[i] = appliedType{ref: ref, decl: decl}
	}
	return out, nil
}

func workTypeEntry(
	cfg contract.Config, roles map[string]contract.RoleBridge, models pricing.Catalog,
	ref contract.WorkTypeRef, decl contract.WorkType, tasks contract.WorkTypeEntryTasks,
) contract.WorkTypeEntry {
	status := contract.WorkTypeEntryStatusActive
	if decl.Status == contract.WorkTypeStatusPreview {
		status = contract.WorkTypeEntryStatusPreview
	}
	gaps := decl.Gaps
	if gaps == nil {
		gaps = []contract.Key{}
	}
	byID := make(map[contract.Key]contract.WorkTypeStage, len(decl.Stages))
	for _, s := range decl.Stages {
		byID[s.ID] = s
	}
	order := graph.Order(decl)
	stages := make([]contract.WorkTypeEntryStage, len(order))
	for i, id := range order {
		stages[i] = workTypeEntryStage(cfg, roles, models, decl, byID[id])
	}
	return contract.WorkTypeEntry{
		Name: decl.Name, Version: ref.Version, SHA256: ref.SHA256, Status: status, Gaps: gaps,
		Summary: decl.Summary, NotifyOnEnd: decl.NotifyOnEnd, Entry: decl.Entry, Stages: stages,
		Edges: decl.Edges, TerminalOutcomes: decl.TerminalOutcomes, Tasks: tasks,
	}
}

func workTypeEntryStage(
	cfg contract.Config, roles map[string]contract.RoleBridge, models pricing.Catalog, decl contract.WorkType, s contract.WorkTypeStage,
) contract.WorkTypeEntryStage {
	out := contract.WorkTypeEntryStage{
		ID: s.ID, Kind: s.Kind, Permissions: []contract.Permission{}, GateKinds: []contract.GateKind{}, Routes: []contract.Route{},
	}
	// A human stage declares no capacity and opens its own gate; no edge names it.
	if s.Human != nil {
		out.GateKinds = append(out.GateKinds, s.Human.Gate)
	} else {
		row := cfg.Capacity[string(s.Capacity)]
		out.Capacity = &contract.WorkTypeEntryStageCapacity{Key: s.Capacity, CPUTokens: row.CPUTokens, MemMiB: row.MemMiB}
	}
	if s.Deliver != nil {
		out.DeliverTarget = &s.Deliver.Target
	}
	if s.Agent != nil {
		role := s.Agent.Role
		out.Role = &role
		out.Permissions = slices.Clone(s.Agent.Permissions)
		task := queue.Task{WorkType: decl.Name, Stage: s.ID, Role: role, Tier: anyTier}
		out.Routes = queue.ConfiguredRoutes(cfg, roles, models, task) // the catalog settles each effort
	}
	for _, e := range decl.Edges {
		if e.From != s.ID {
			continue
		}
		for _, g := range []*contract.GateKind{e.To.Gate, gateOfExhausted(e)} {
			if g != nil && !slices.Contains(out.GateKinds, *g) {
				out.GateKinds = append(out.GateKinds, *g)
			}
		}
	}
	slices.Sort(out.GateKinds)
	return out
}

func gateOfExhausted(e contract.Edge) *contract.GateKind {
	if e.Exhausted == nil {
		return nil
	}
	return e.Exhausted.Gate
}
