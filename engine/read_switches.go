package engine

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/store"
)

// switchOrder is the order switch_kind lists the kinds in, which GET /v1/switches keeps.
var switchOrder = []contract.SwitchKind{
	contract.SwitchKindPause, contract.SwitchKindAgentSlots, contract.SwitchKindAccountOff, contract.SwitchKindCLIOff,
}

// Switches reads every switch in effect: the active row of each kind and subject that is not at its
// default, in switch_kind order, then by subject.
func Switches(ctx context.Context, db *sql.DB, cfg contract.Config, now contract.Timestamp) (contract.SwitchList, error) {
	out := contract.SwitchList{Schema: "faro.api.v1.switch_list", ComputedAt: now}
	err := store.ReadTx(ctx, db, func(tx *sql.Tx) error {
		var err error
		out.Switches, err = (&Engine{cfg: cfg}).writer(tx).switchEntries(ctx)
		return err
	})
	if err != nil {
		return contract.SwitchList{}, fmt.Errorf("engine: switches: %w", err)
	}
	return out, nil
}

func (w *writer) switchEntries(ctx context.Context) ([]contract.SwitchEntry, error) {
	rows, err := w.q.ActiveSwitches(ctx)
	if err != nil {
		return nil, err
	}
	out := []contract.SwitchEntry{}
	for _, r := range rows {
		value := optionalInt[int](r.ValueInt)
		kind := contract.SwitchKind(r.Kind)
		if atDefault(kind, value) {
			continue
		}
		e := contract.SwitchEntry{
			SwitchID: contract.UUID(r.ID), Kind: kind, Value: value,
			Actor:  contract.Actor{Kind: contract.ActorKind(r.ActorKind), ID: r.ActorID},
			Reason: contract.ReasonText(r.Reason), CreatedAt: contract.Timestamp(r.CreatedAt),
			ExpiresAt: optional[contract.Timestamp](r.ExpiresAt),
		}
		if r.Subject != "" {
			subject := contract.Key(r.Subject)
			e.Subject = &subject
		}
		out = append(out, e)
	}
	slices.SortStableFunc(out, func(a, b contract.SwitchEntry) int {
		if c := slices.Index(switchOrder, a.Kind) - slices.Index(switchOrder, b.Kind); c != 0 {
			return c
		}
		return strings.Compare(subjectOf(a), subjectOf(b))
	})
	return out, nil
}

func subjectOf(e contract.SwitchEntry) string {
	if e.Subject == nil {
		return ""
	}
	return string(*e.Subject)
}

// atDefault reports whether a switch value is the one that changes nothing.
func atDefault(kind contract.SwitchKind, value *int) bool {
	switch kind {
	case contract.SwitchKindAgentSlots:
		return value == nil
	case contract.SwitchKindPause, contract.SwitchKindAccountOff, contract.SwitchKindCLIOff:
		return value != nil && *value == 0
	default:
		return false
	}
}

// queueSwitches fills the queue's view of the owner switches: the halt entry, the off clis and each
// account's switched_off, from the entries in effect.
func queueSwitches(out *contract.Queue, entries []contract.SwitchEntry) {
	out.ClisOff = []contract.CLI{}
	offAccounts := map[contract.Key]bool{}
	for _, e := range entries {
		switch {
		case e.Kind == contract.SwitchKindPause && e.Value != nil && *e.Value == 2:
			halt := e
			out.Halt = &halt
		case e.Kind == contract.SwitchKindAccountOff:
			offAccounts[*e.Subject] = true
		case e.Kind == contract.SwitchKindCLIOff:
			out.ClisOff = append(out.ClisOff, contract.CLI(*e.Subject))
		case e.Kind == contract.SwitchKindPause, e.Kind == contract.SwitchKindAgentSlots:
		}
	}
	for i, a := range out.Accounts {
		out.Accounts[i].SwitchedOff = offAccounts[a.AccountID] || slices.Contains(out.ClisOff, a.CLI)
	}
}
