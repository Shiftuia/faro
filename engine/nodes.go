package engine

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/node"
	"github.com/Shiftuia/faro/core/pricing"
	"github.com/Shiftuia/faro/core/queue"
	"github.com/Shiftuia/faro/core/task"
	"github.com/Shiftuia/faro/store"
)

const (
	// nodeProbeEvery is the maintenance tick that probes every node.
	nodeProbeEvery = time.Minute
)

// Live is what a read takes from the running daemon beyond the database; every part is optional.
type Live struct {
	// Sample offers the adapter's live wait of a run.
	Sample WaitSampler
	// Nodes answers the executors' book: the nodes' health and the host's room.
	Nodes func() node.Book
	// Roles answers the agent-skills port: without it a read judges every role as one agent-skills lacks.
	Roles Roles
	// Catalog answers the model catalog in force, which derives the estimates a read shows; empty without one.
	Catalog pricing.Catalog
}

// skills is the port's reading for a read, empty without a port.
func (l Live) skills(ctx context.Context) (skillsView, error) {
	if l.Roles == nil {
		return skillsView{}, nil
	}
	commit, roles, err := l.Roles.Current(ctx)
	if err != nil {
		return skillsView{}, fmt.Errorf("engine: agent-skills: %w", err)
	}
	return skillsView{commit, roles}, nil
}

// SetNodeProber wires the port a probe goes through; the composition root names the adapter.
func (e *Engine) SetNodeProber(p node.Prober) {
	e.nodeMu.Lock()
	defer e.nodeMu.Unlock()
	e.nodeProber = p
}

// NodeBook is the one current health of the configured nodes.
func (e *Engine) NodeBook() node.Book {
	e.nodeMu.Lock()
	defer e.nodeMu.Unlock()
	return e.nodes
}

// ProbeNodes is one maintenance tick: every configured node is probed through the port, in config order, the book
// takes the answers, the node_unhealthy alerts follow it, and the scheduler is woken when the nodes that take a
// check changed.
func (e *Engine) ProbeNodes(ctx context.Context) error {
	e.nodeMu.Lock()
	prober := e.nodeProber
	e.nodeMu.Unlock()
	if prober == nil {
		return nil
	}
	type answer struct {
		facts node.Facts
		err   error
	}
	nodes := e.Config().Nodes
	answers := make([]answer, len(nodes))
	for i, n := range nodes {
		answers[i].facts, answers[i].err = prober.Probe(ctx, n)
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	at := e.now()
	e.nodeMu.Lock()
	before := e.nodes.Placeable(at)
	for i, n := range nodes {
		e.nodes = e.nodes.Probed(n.ID, at, answers[i].facts, answers[i].err)
	}
	book := e.nodes
	e.nodeMu.Unlock()
	if !slices.Equal(before, book.Placeable(at)) {
		signal(e.wake)
	}
	return e.syncNodeAlerts(ctx, book, at)
}

// syncNodeAlerts raises node_unhealthy for each node unhealthy long enough and clears it for each that takes a
// check again.
func (e *Engine) syncNodeAlerts(ctx context.Context, book node.Book, at time.Time) error {
	overdue, placeable := book.Overdue(at), book.Placeable(at)
	var errs []error
	for _, n := range e.Config().Nodes {
		switch {
		case slices.Contains(overdue, n.ID):
			errs = append(errs, e.RaiseAlert(ctx, contract.AlertKindNodeUnhealthy, string(n.ID)))
		case slices.Contains(placeable, n.ID):
			errs = append(errs, e.ClearAlert(ctx, contract.AlertKindNodeUnhealthy, string(n.ID)))
		}
	}
	return errors.Join(errs...)
}

// RunNodeProbes probes the nodes at start and then every nodeProbeEvery until ctx ends. A failed tick is logged,
// never ends the daemon: the next one tries again.
func (e *Engine) RunNodeProbes(ctx context.Context) error {
	tick := time.NewTicker(nodeProbeEvery)
	defer tick.Stop()
	for {
		if err := e.ProbeNodes(ctx); err != nil && ctx.Err() == nil {
			slog.WarnContext(ctx, "node_probe_failed", "error", err.Error())
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
	}
}

// noteStartFailure records the end of a check placed on a node that failed to start there, which keeps the node out
// of placement for a while. Any other end says nothing about the node.
func (e *Engine) noteStartFailure(run capacityRun, ended contract.EventPayloadStageRunEnded) {
	if run.Job == nil || run.Job.Kind != contract.StageKindCheck || run.Job.Placement == nil ||
		ended.State != contract.TerminalStageRunStateFailed || ended.Failure == nil ||
		ended.Failure.Class != contract.FailureClassSpawnError {
		return
	}
	e.nodeMu.Lock()
	defer e.nodeMu.Unlock()
	e.nodes = e.nodes.StartFailed(*run.Job.Placement, e.now())
}

// sampleHostRoom reads through the broker port what a check may take of the host and wakes the scheduler when that
// changed. It never runs inside the scheduler loop, so a slow broker delays no scheduling.
func (e *Engine) sampleHostRoom(ctx context.Context) {
	port := e.broker
	if port == nil {
		port = broker.NewNone() // no broker wired arbitrates nothing
	}
	var room *contract.CapacityRow
	free, err := port.Room(ctx)
	switch {
	case err == nil:
		room = &free
	case !errors.Is(err, broker.ErrUnavailable) && ctx.Err() == nil:
		slog.WarnContext(ctx, "host_room_failed", "error", err.Error())
	}
	at := e.now()
	e.nodeMu.Lock()
	defer e.nodeMu.Unlock()
	e.nodes = e.nodes.HostSampled(room)
	// The effective room also changes when a decline runs out, with the same sample.
	now := e.nodes.HostRoom(at)
	if before := e.roomTold; (before == nil) != (now == nil) || before != nil && *before != *now {
		e.roomTold = now
		signal(e.wake)
	}
}

// forgetHostRoom drops the sample before a request is sent, so that a grant is never counted against room read
// before it.
func (e *Engine) forgetHostRoom() {
	e.nodeMu.Lock()
	defer e.nodeMu.Unlock()
	e.nodes, e.roomTold = e.nodes.HostSampled(nil), nil
}

// noteDecline keeps the host out of placement for a while after it declined a check.
func (e *Engine) noteDecline() {
	at := e.now()
	e.nodeMu.Lock()
	defer e.nodeMu.Unlock()
	e.nodes = e.nodes.HostDeclined(at)
}

// book is what a read or the scheduler knows of the executors.
func (w *writer) book() node.Book {
	if w.live.Nodes != nil {
		return w.live.Nodes()
	}
	return w.e.NodeBook()
}

// placeCheck gives a check run the facts its placement reads: what it needs and, once it is admitted, where it
// runs.
func (w *writer) placeCheck(ctx context.Context, agg aggregate, run *queue.Run, id contract.UUID) error {
	if run.Kind != contract.StageKindCheck {
		return nil
	}
	if run.State == contract.ActiveStageRunStateWaiting {
		stage, ok := agg.graph.Stage(run.Task.Stage)
		if !ok {
			return errors.New("stage not in graph")
		}
		row, err := task.StageCapacity(w.cfg, stage.Capacity, agg.state.Task.Record.Spec.Repos)
		if err != nil {
			return err
		}
		run.Need = queue.Need{CPUTokens: row.CPUTokens, MemMiB: row.MemMiB}
		return nil
	}
	held, err := w.heldCheck(ctx, id)
	if err != nil {
		return err
	}
	run.Need, run.Placement = queue.Need{CPUTokens: held.CPUTokens, MemMiB: held.MemMiB}, held.Node
	return nil
}

// heldCheck is the check run id as faro holds it: where it runs and what it needs, from its start job.
func (w *writer) heldCheck(ctx context.Context, id contract.UUID) (node.Check, error) {
	run, err := loadCapacityRun(ctx, w.q, id)
	if err != nil {
		return node.Check{}, err
	}
	if run.Job == nil {
		return node.Check{}, errors.New("engine: check run " + string(id) + " has no start_job")
	}
	check := node.Check{TaskSeq: run.TaskSeq, RunID: id, CPUTokens: run.Job.Capacity.CPUTokens, MemMiB: run.Job.Capacity.MemMiB}
	if run.Job.Placement != nil {
		check.Node = *run.Job.Placement
	}
	return check, nil
}

// Nodes reads GET /v1/nodes: each configured node's health from book with the check runs faro holds on it.
func Nodes(ctx context.Context, db *sql.DB, cfg contract.Config, book node.Book, at time.Time) (contract.Nodes, error) {
	out := contract.Nodes{Schema: "faro.api.v1.nodes", ComputedAt: contract.Timestamp(at.UTC().Format(canonicalUTCLayout))}
	err := store.ReadTx(ctx, db, func(tx *sql.Tx) error {
		w := readEngine(cfg).writer(tx)
		if len(cfg.Nodes) == 0 {
			out.Nodes = []contract.NodeStatus{}
			return nil
		}
		rows, err := w.q.ActiveStageRuns(ctx)
		if err != nil {
			return err
		}
		slices.SortFunc(rows, func(a, b store.ActiveStageRunsRow) int { return int(a.CreatedSeq - b.CreatedSeq) })
		var held []node.Check
		for _, r := range rows {
			if r.Kind != string(contract.StageKindCheck) || r.State == string(contract.StageRunStateWaiting) {
				continue
			}
			check, err := w.heldCheck(ctx, contract.UUID(r.ID))
			if err != nil {
				return err
			}
			held = append(held, check)
		}
		out.Nodes = book.Statuses(at, held)
		return nil
	})
	if err != nil {
		return contract.Nodes{}, fmt.Errorf("engine: nodes: %w", err)
	}
	return out, nil
}

// declinesCheck reports that an input made core stop a check its host declined.
func declinesCheck(commands []task.Command) bool {
	return slices.ContainsFunc(commands, func(c task.Command) bool {
		stop, ok := c.Payload.(contract.CommandPayloadStopJob)
		return ok && stop.Cause == contract.StopCauseNotPlaced
	})
}
