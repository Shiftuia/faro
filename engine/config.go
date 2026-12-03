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
	raw, err := json.Marshal(e.cfg)
	if err != nil {
		return fmt.Errorf("engine: encode config: %w", err)
	}
	sum := sha256.Sum256(raw)
	payload := contract.EventPayloadConfigApplied{
		Config:            e.cfg,
		ConfigSHA256:      contract.SHA256(hex.EncodeToString(sum[:])),
		FaroRevision:      revision,
		AgentSkillsCommit: e.agentSkillsCommit,
		WorkTypes:         make([]contract.WorkTypeRef, 0, len(types)),
	}
	for _, t := range types {
		payload.WorkTypes = append(payload.WorkTypes, t.Ref)
	}
	return e.commit(ctx, func(w *writer) error {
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
		return nil
	})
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
