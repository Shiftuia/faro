package engine

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/task"
	"github.com/Shiftuia/faro/store"
)

// probeInterval is how often Run looks for an account to probe; the span itself is quota.probe_after_h hours, so a
// late tick only delays a probe by minutes.
const probeInterval = 5 * time.Minute

// probeBrief is a probe's whole prompt: the run exists for the usage its CLI reports, and whatever it answers ends
// the probe, so it asks for the shortest result the task's output contract allows.
const probeBrief = "Quota probe. Use no tools and read no files. Answer at once with the shortest result " +
	"that satisfies the output contract."

// SetProbedCLIs names the CLIs whose runner reports usage in its stream; only their accounts are probed, and none
// is until it is called. The composition root sets it before Run from its runner registry, so the engine never names
// a CLI.
func (e *Engine) SetProbedCLIs(clis []contract.CLI) { e.probedCLIs = slices.Clone(clis) }

// ProbeAccounts is one maintenance tick: it submits one probe task for every account that is due. An account is due
// when it is enabled, not switched off (itself or its CLI) nor signed out, on a probed CLI, has no probe in flight and quota.probe_after_h
// hours have passed since the newest of its newest observed window, its last probe's submission and the first
// config.applied. A refused or failed submission is logged and left to the next window, the one probe it costs.
func (e *Engine) ProbeAccounts(ctx context.Context) error {
	if e.Config().Quota.ProbeAfterH < 1 || len(e.probedCLIs) == 0 {
		return nil
	}
	due, err := e.dueProbes(ctx)
	if err != nil {
		return err
	}
	for _, account := range due {
		err := e.submitProbe(ctx, account)
		var refused *Refusal
		switch {
		case errors.As(err, &refused):
			slog.WarnContext(ctx, "quota_probe_refused", "account_id", account, "error", err.Error())
		case err != nil:
			return err
		}
	}
	return nil
}

// dueProbes are the accounts to probe now, in config order.
func (e *Engine) dueProbes(ctx context.Context) ([]contract.Key, error) {
	var due []contract.Key
	err := store.ReadTx(ctx, e.db, func(tx *sql.Tx) error {
		w := e.writer(tx)
		eligible, err := w.probeable(ctx)
		if err != nil {
			return err
		}
		applied, err := w.q.FirstConfigAppliedAt(ctx)
		if err != nil {
			return fmt.Errorf("engine: first config.applied: %w", err)
		}
		cutoff := e.now().UTC().Add(-time.Duration(w.cfg.Quota.ProbeAfterH) * time.Hour)
		for _, a := range eligible {
			if !slices.Contains(e.probedCLIs, a.CLI) {
				continue
			}
			label, fits := task.ProbeLabel(a.ID)
			if !fits {
				continue
			}
			observed, err := w.q.AccountObservedAt(ctx, string(a.ID))
			if err != nil {
				return fmt.Errorf("engine: account %s observed at: %w", a.ID, err)
			}
			probes, err := w.q.AccountProbes(ctx, string(label))
			if err != nil {
				return fmt.Errorf("engine: account %s probes: %w", a.ID, err)
			}
			if probes.Open == 1 {
				continue
			}
			newest := slices.Max([]string{applied, observed, probes.LastAt})
			at, err := time.Parse(canonicalUTCLayout, newest)
			if err != nil {
				return fmt.Errorf("engine: account %s newest observation %q: %w", a.ID, newest, err)
			}
			if !at.After(cutoff) {
				due = append(due, a.ID)
			}
		}
		return nil
	})
	return due, err
}

// probeable are the accounts a probe of either kind may ask now, in config order: enabled, not switched off (itself
// or its CLI) and not signed out. The queue blocks a run of any other, so a probe on it would only wait.
func (w *writer) probeable(ctx context.Context) ([]contract.Account, error) {
	off, offCLIs, err := w.offProbeSubjects(ctx)
	if err != nil {
		return nil, err
	}
	signedOut, err := w.signedOutAccounts(ctx)
	if err != nil {
		return nil, err
	}
	var out []contract.Account
	for _, a := range w.cfg.Routing.Accounts {
		if _, gone := signedOut[a.ID]; a.Enabled && !off[a.ID] && !offCLIs[a.CLI] && !gone {
			out = append(out, a)
		}
	}
	return out, nil
}

// offProbeSubjects are the accounts an account_off switch and the CLIs a cli_off switch hold off now: the queue
// blocks a run of either, so a probe on them would only wait.
func (w *writer) offProbeSubjects(ctx context.Context) (map[contract.Key]bool, map[contract.CLI]bool, error) {
	rows, err := w.switches(ctx, activeSwitchesOnly)
	if err != nil {
		return nil, nil, err
	}
	accounts, clis := map[contract.Key]bool{}, map[contract.CLI]bool{}
	for _, s := range rows {
		if s.SupersededAt != nil || s.Value == nil {
			continue
		}
		switch s.Kind {
		case contract.SwitchKindAccountOff:
			accounts[contract.Key(s.Subject)] = *s.Value == 1
		case contract.SwitchKindCLIOff:
			clis[contract.CLI(s.Subject)] = *s.Value == 1
		case contract.SwitchKindAgentSlots, contract.SwitchKindPause:
		}
	}
	return accounts, clis, nil
}

// submitProbe creates the probe task of one account through intake, so it takes the normal path in everything but
// what core/task's probe rules name. It does nothing for an account no route can be pinned for.
func (e *Engine) submitProbe(ctx context.Context, account contract.Key) error {
	workType, stage, err := e.probeWorkType(ctx)
	if err != nil {
		return err
	}
	if workType == "" {
		slog.WarnContext(ctx, "quota_probe_no_work_type", "account_id", account)
		return nil
	}
	label, _ := task.ProbeLabel(account)
	notify := false
	spec := contract.TaskSpec{
		Schema:         "faro.task-spec.v1",
		IdempotencyKey: contract.IdempotencyKey("probe-" + string(account) + "-" + string(e.timestamp())),
		Title:          "Quota probe " + string(account),
		BriefMD:        probeBrief,
		WorkType:       workType,
		Acceptance:     []contract.AcceptanceItem{{N: 1, Text: "The run answers."}},
		Repos:          []contract.TaskRepo{},
		PriorityClass:  contract.PriorityClassP3,
		Tier:           contract.TierS,
		Labels:         []contract.TaskLabel{label},
		NotifyOnEnd:    &notify,
	}
	if _, ok := task.ProbeRoute(e.Config(), spec, workType, stage); !ok {
		slog.DebugContext(ctx, "quota_probe_unroutable", "account_id", account)
		return nil
	}
	raw, err := json.Marshal(spec)
	if err != nil {
		return fmt.Errorf("engine: encode probe spec: %w", err)
	}
	// No caller sent this spec, so its hash is over the encoding faro itself recorded.
	sum := sha256.Sum256(raw)
	_, err = e.CreateTask(ctx, systemActor, spec, contract.SHA256(hex.EncodeToString(sum[:])))
	return err
}

// probeWorkType is the active declaration a probe runs, with its entry stage: the first by name whose entry stage is
// an agent stage granted only ro with no repo lease, which takes a spec with no repo, no client result and one
// acceptance item. The declarations are data, so the engine finds the probe's by what it allows, not by name.
func (e *Engine) probeWorkType(ctx context.Context) (contract.Key, contract.Key, error) {
	var name, stage contract.Key
	err := store.ReadTx(ctx, e.db, func(tx *sql.Tx) error {
		w := e.writer(tx)
		refs, err := w.appliedRefs(ctx)
		if err != nil {
			return err
		}
		for _, ref := range refs {
			d, err := w.declaration(ctx, string(ref.SHA256))
			if err != nil {
				return err
			}
			if (name != "" && d.decl.Name > name) || !probeFits(d.decl) {
				continue
			}
			name, stage = d.decl.Name, d.decl.Entry
		}
		return nil
	})
	return name, stage, err
}

// probeFits reports whether a probe may run on decl.
func probeFits(decl contract.WorkType) bool {
	if decl.Status != contract.WorkTypeStatusActive || decl.Intake.ClientResult || decl.Intake.AcceptanceMin > 1 ||
		!slices.Contains(decl.Intake.Repos, contract.RepoCountZero) {
		return false
	}
	for _, s := range decl.Stages {
		if s.ID == decl.Entry {
			return s.Agent != nil && s.RepoLease == nil && slices.Equal(s.Agent.Permissions, []contract.Permission{contract.PermissionRo})
		}
	}
	return false
}
