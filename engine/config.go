package engine

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/mcp"
	"github.com/Shiftuia/faro/core/pricing"
	"github.com/Shiftuia/faro/core/queue"
	"github.com/Shiftuia/faro/resultschema"
	"github.com/Shiftuia/faro/store"
)

// WorkTypeBody is one loaded declaration: its pinned identity, the bytes the work_types row
// keeps, and the result schemas its stages name.
type WorkTypeBody struct {
	Ref     contract.WorkTypeRef
	JSON    []byte
	Schemas []*resultschema.Schema
}

// ApplyConfig records the configuration this process runs on as a config.applied
// event and stores the declarations it names, in one transaction. When the newest
// config.applied already records the same config, agent-skills commit and
// declarations, nothing is written, so a restart does not grow the log. The same
// name and version under a changed declaration fails closed.
func (e *Engine) ApplyConfig(ctx context.Context, revision contract.GitSHA, types []WorkTypeBody) error {
	_, err := e.applyConfig(ctx, *e.applied.Load(), revision, types, false)
	return err
}

// appliedConfig is the configuration in force with the files it is judged by, which change together: the model
// catalog resolves a task's model request and the CLIs' spellings of a model, the MCP registry the servers it names.
type appliedConfig struct {
	cfg      contract.Config
	models   pricing.Catalog
	registry mcp.Registry
}

// Reload records next as the configuration in force, with the declarations it names, and makes
// it the one every later input, read and handler uses; an input already applying keeps what it
// started with. The scheduler must be able to evaluate the work already in the database under next
// and every active task and run must still have, before admission, its account (store.CheckIntegrity) and every
// open task the MCP servers it names:
// otherwise nothing changes and the error says why, since the scheduler's own failure on it would end
// the daemon. When the record fails nothing changes
// and the old configuration stays. It returns the sha256 of the configuration now in force.
func (e *Engine) Reload(
	ctx context.Context, next contract.Config, models pricing.Catalog, registry mcp.Registry,
	revision contract.GitSHA, types []WorkTypeBody,
) (contract.SHA256, error) {
	return e.applyConfig(ctx, appliedConfig{cfg: next, models: models, registry: registry}, revision, types, true)
}

// ConfigSHA256 is the config_sha256 a config.applied records for cfg: the one owner of that digest, which
// the health read also serves as the configuration faro runs with.
func ConfigSHA256(cfg contract.Config) (contract.SHA256, error) {
	raw, err := json.Marshal(cfg)
	if err != nil {
		return "", fmt.Errorf("engine: encode config: %w", err)
	}
	digest := sha256.Sum256(raw)
	return contract.SHA256(hex.EncodeToString(digest[:])), nil
}

func (e *Engine) applyConfig(
	ctx context.Context, next appliedConfig, revision contract.GitSHA, types []WorkTypeBody, fitsWork bool,
) (contract.SHA256, error) {
	cfg := next.cfg
	sum, err := ConfigSHA256(cfg)
	if err != nil {
		return "", err
	}
	payload := contract.EventPayloadConfigApplied{
		Config:       cfg,
		ConfigSHA256: sum,
		FaroRevision: revision,
		WorkTypes:    make([]contract.WorkTypeRef, 0, len(types)),
	}
	for _, t := range types {
		payload.WorkTypes = append(payload.WorkTypes, t.Ref)
	}
	err = e.commitThen(ctx, func(w *writer) error {
		w.cfg, w.models, w.registry = cfg, next.models, next.registry
		payload.AgentSkillsCommit = w.skillsCommit
		if fitsWork {
			snapshot, err := w.snapshot(ctx, w.e.timestamp())
			if err != nil {
				return err
			}
			// A cache trim only defers the waiting runs the evaluation would refuse; the check must not.
			snapshot.CacheTrimActive = false
			if _, _, err := queue.Evaluate(snapshot); err != nil {
				return fmt.Errorf("engine: config does not fit the work in flight: %w", err)
			}
			if err := store.CheckIntegrity(ctx, w.db, cfg); err != nil {
				return fmt.Errorf("engine: config does not fit the work in flight: %w", err)
			}
			if err := store.CheckMCPServers(ctx, w.db, next.registry.Names()); err != nil {
				return fmt.Errorf("engine: MCP registry does not fit the work in flight: %w", err)
			}
		}
		same, err := w.sameConfigApplied(ctx, payload)
		if err != nil {
			return err
		}
		vocab, err := w.diffVocabulary(ctx, types)
		if err != nil {
			return err
		}
		if same && !vocab.changed() {
			return nil
		}
		payload.Vocabulary = vocab.payload()
		ev := contract.EventRecord{
			ID: w.e.newID(), Ts: w.e.timestamp(), Kind: contract.EventKindConfigApplied, Actor: systemActor,
		}
		seq, err := w.insertEvent(ctx, ev, payload)
		if err != nil {
			return err
		}
		if err := w.registerVocabulary(ctx, vocab, seq); err != nil {
			return err
		}
		for _, t := range types {
			err := w.q.InsertWorkType(ctx, store.InsertWorkTypeParams{
				Sha256: string(t.Ref.SHA256), Name: string(t.Ref.Name), Version: int64(t.Ref.Version),
				DeclarationJson: string(t.JSON), AppliedEventID: string(ev.ID),
			})
			if err != nil {
				return fmt.Errorf("engine: store work type %s v%d: %w", t.Ref.Name, t.Ref.Version, err)
			}
		}
		return w.clearRetiredRoutes(ctx)
	}, func() { e.applied.Store(&next) })
	return sum, err
}

// sameConfigApplied reports whether the newest config.applied records what next
// would record, apart from the build revision.
func (w *writer) sameConfigApplied(ctx context.Context, next contract.EventPayloadConfigApplied) (bool, error) {
	raw, err := w.q.LatestConfigApplied(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("engine: applied config: %w", err)
	}
	var last struct {
		ConfigSHA256      contract.SHA256        `json:"config_sha256"`
		AgentSkillsCommit contract.GitSHA        `json:"agent_skills_commit"`
		WorkTypes         []contract.WorkTypeRef `json:"work_types"`
	}
	if err := json.Unmarshal([]byte(raw), &last); err != nil {
		return false, fmt.Errorf("engine: applied config: %w", err)
	}
	return last.ConfigSHA256 == next.ConfigSHA256 && last.AgentSkillsCommit == next.AgentSkillsCommit &&
		slices.Equal(last.WorkTypes, next.WorkTypes), nil
}
