package engine

import (
	"context"
	"fmt"
	"slices"
	"unicode/utf8"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/store"
)

// vocabulary is what one ApplyConfig call found new to register, by domain;
// each list is nil when that domain registered nothing.
type vocabulary struct {
	eventKinds, alertKinds, stageKinds, failureClasses, clis, efforts, outcomeCodes []string
	schemas                                                                         []newResultSchema
}

// newResultSchema is one result schema this start found unregistered.
type newResultSchema struct {
	id, sha256, json, origin string
	routingKeys              []string
}

func (v vocabulary) changed() bool {
	return len(v.eventKinds) > 0 || len(v.alertKinds) > 0 || len(v.stageKinds) > 0 || len(v.failureClasses) > 0 ||
		len(v.clis) > 0 || len(v.efforts) > 0 || len(v.outcomeCodes) > 0 || len(v.schemas) > 0
}

// payload is the config.applied event's vocabulary member: the values this
// start registered, empty lists where it registered none.
func (v vocabulary) payload() contract.Vocabulary {
	schemas := make([]contract.RegisteredResultSchema, 0, len(v.schemas))
	for _, s := range v.schemas {
		schemas = append(schemas, contract.RegisteredResultSchema{
			ID: contract.OutputContract(s.id), SHA256: contract.SHA256(s.sha256), RoutingKeys: asKeyed[contract.StageOutcome](s.routingKeys),
		})
	}
	return contract.Vocabulary{
		EventKinds: asKeyed[contract.Key](v.eventKinds), AlertKinds: asKeyed[contract.Key](v.alertKinds),
		StageKinds: asKeyed[contract.Key](v.stageKinds), FailureClasses: asKeyed[contract.Key](v.failureClasses),
		Clis: asKeyed[contract.Key](v.clis), Efforts: asKeyed[contract.Key](v.efforts),
		OutcomeCodes: asKeyed[contract.Key](v.outcomeCodes), ResultSchemas: schemas,
	}
}

func asKeyed[T ~string](values []string) []T {
	out := make([]T, 0, len(values))
	for _, v := range values {
		out = append(out, T(v))
	}
	return out
}

// validVocabularyKey enforces common.v1 $defs/key on a dynamically sourced
// value (a configured account's CLI, a declaration's own terminal outcome):
// 1..64 valid UTF-8 runes with no ASCII whitespace or control bytes
// (0x00..0x20, 0x7F), checked byte by byte (no regex, INV-2). A build's own
// vocabulary and "cancelled" are already this shape.
func validVocabularyKey(s string) bool {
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

// diffVocabulary reads what is already registered and reports every value of
// this start's vocabulary that is not: the build's own (event, alert, stage
// and failure kinds, efforts, result schemas), the configured accounts'
// CLIs, and cancelled plus each loaded declaration's terminal_outcomes.
func (w *writer) diffVocabulary(ctx context.Context, types []WorkTypeBody) (vocabulary, error) {
	var v vocabulary
	var err error
	if v.eventKinds, err = newValues(ctx, w.q.RefEventKinds, keyed(contract.KnownEventKindValues)); err != nil {
		return v, err
	}
	if v.alertKinds, err = newValues(ctx, w.q.RefAlertKinds, keyed(contract.KnownAlertKindValues)); err != nil {
		return v, err
	}
	if v.stageKinds, err = newValues(ctx, w.q.RefStageKinds, keyed(contract.KnownStageKindValues)); err != nil {
		return v, err
	}
	if v.failureClasses, err = newValues(ctx, w.q.RefFailureClasses, keyed(contract.KnownFailureClassValues)); err != nil {
		return v, err
	}
	if v.efforts, err = newValues(ctx, w.q.RefEfforts, keyed(contract.KnownEffortValues)); err != nil {
		return v, err
	}

	clis := make([]string, 0, len(w.e.cfg.Routing.Accounts))
	for _, a := range w.e.cfg.Routing.Accounts {
		if !validVocabularyKey(string(a.CLI)) {
			return v, fmt.Errorf("engine: account %s names an invalid CLI key %q", a.ID, a.CLI)
		}
		clis = append(clis, string(a.CLI))
	}
	if v.clis, err = newValues(ctx, w.q.RefCLIs, clis); err != nil {
		return v, err
	}

	outcomes := []string{"cancelled"}
	for _, t := range types {
		decl, err := decodeStored[contract.WorkType]("faro/work-type.v1", t.JSON)
		if err != nil {
			return v, fmt.Errorf("engine: work type %s v%d: %w", t.Ref.Name, t.Ref.Version, err)
		}
		for _, o := range decl.TerminalOutcomes {
			if !validVocabularyKey(string(o)) {
				return v, fmt.Errorf("engine: work type %s v%d names an invalid terminal outcome %q", t.Ref.Name, t.Ref.Version, o)
			}
			outcomes = append(outcomes, string(o))
		}
	}
	if v.outcomeCodes, err = newValues(ctx, w.q.RefOutcomeCodes, outcomes); err != nil {
		return v, err
	}

	v.schemas, err = w.diffResultSchemas(ctx, types)
	return v, err
}

// keyed converts a typed-constant slice to plain strings for diffing and for
// binding as SQL arguments.
func keyed[T ~string](values []T) []string {
	out := make([]string, 0, len(values))
	for _, v := range values {
		out = append(out, string(v))
	}
	return out
}

// newValues reports the candidates not among already's rows, sorted,
// deduplicated.
func newValues(ctx context.Context, already func(context.Context) ([]string, error), candidates []string) ([]string, error) {
	existing, err := already(ctx)
	if err != nil {
		return nil, fmt.Errorf("engine: read reference rows: %w", err)
	}
	have := make(map[string]bool, len(existing))
	for _, v := range existing {
		have[v] = true
	}
	var out []string
	for _, c := range candidates {
		if have[c] {
			continue
		}
		have[c] = true
		out = append(out, c)
	}
	slices.Sort(out)
	return out, nil
}

// diffResultSchemas reads every registered result schema's digest and reports, for each this
// build knows (contract.KnownResultSchemas) and each a loaded declaration names (origin
// declaration), either that it is new or that its registered bytes still match; a registered id
// whose bytes differ, from either source, is a refusal naming it.
func (w *writer) diffResultSchemas(ctx context.Context, types []WorkTypeBody) ([]newResultSchema, error) {
	rows, err := w.q.ResultSchemaDigests(ctx)
	if err != nil {
		return nil, fmt.Errorf("engine: read result schemas: %w", err)
	}
	registered := make(map[string]string, len(rows))
	for _, r := range rows {
		registered[r.ID] = r.Sha256
	}
	seen := make(map[string]string, len(rows))
	var out []newResultSchema
	add := func(id, sha256, json, origin string, routingKeys []string) error {
		if prev, dup := seen[id]; dup {
			if prev != sha256 {
				return fmt.Errorf("engine: result schema %s named with other bytes by another declaration", id)
			}
			return nil
		}
		seen[id] = sha256
		if existing, ok := registered[id]; ok {
			if existing != sha256 {
				return fmt.Errorf("engine: registered result schema %s has other bytes", id)
			}
			return nil
		}
		out = append(out, newResultSchema{id: id, sha256: sha256, json: json, origin: origin, routingKeys: routingKeys})
		return nil
	}
	for _, s := range contract.KnownResultSchemas {
		if err := add(string(s.ID), string(s.SHA256), s.JSON, "build", keyed(s.RoutingKeys)); err != nil {
			return nil, err
		}
	}
	for _, t := range types {
		for _, s := range t.Schemas {
			if err := add(string(s.ID()), string(s.SHA256()), string(s.JSON()), "declaration", keyed(s.RoutingKeys())); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

// registerVocabulary inserts every row v names, stamped with seq.
func (w *writer) registerVocabulary(ctx context.Context, v vocabulary, seq contract.Seq) error {
	added := int64(seq)
	for _, val := range v.eventKinds {
		if err := w.q.InsertRefEventKind(ctx, store.InsertRefEventKindParams{Value: val, Origin: "build", AddedSeq: added}); err != nil {
			return fmt.Errorf("engine: register event kind %s: %w", val, err)
		}
	}
	for _, val := range v.alertKinds {
		if err := w.q.InsertRefAlertKind(ctx, store.InsertRefAlertKindParams{Value: val, Origin: "build", AddedSeq: added}); err != nil {
			return fmt.Errorf("engine: register alert kind %s: %w", val, err)
		}
	}
	for _, val := range v.stageKinds {
		if err := w.q.InsertRefStageKind(ctx, store.InsertRefStageKindParams{Value: val, Origin: "build", AddedSeq: added}); err != nil {
			return fmt.Errorf("engine: register stage kind %s: %w", val, err)
		}
	}
	for _, val := range v.failureClasses {
		if err := w.q.InsertRefFailureClass(ctx, store.InsertRefFailureClassParams{Value: val, Origin: "build", AddedSeq: added}); err != nil {
			return fmt.Errorf("engine: register failure class %s: %w", val, err)
		}
	}
	for _, val := range v.efforts {
		if err := w.q.InsertRefEffort(ctx, store.InsertRefEffortParams{Value: val, Origin: "build", AddedSeq: added}); err != nil {
			return fmt.Errorf("engine: register effort %s: %w", val, err)
		}
	}
	for _, val := range v.clis {
		if err := w.q.InsertRefCLI(ctx, store.InsertRefCLIParams{Value: val, Origin: "config", AddedSeq: added}); err != nil {
			return fmt.Errorf("engine: register CLI %s: %w", val, err)
		}
	}
	for _, val := range v.outcomeCodes {
		origin := "declaration"
		if val == "cancelled" {
			origin = "build"
		}
		if err := w.q.InsertRefOutcomeCode(ctx, store.InsertRefOutcomeCodeParams{Value: val, Origin: origin, AddedSeq: added}); err != nil {
			return fmt.Errorf("engine: register outcome code %s: %w", val, err)
		}
	}
	for _, s := range v.schemas {
		if err := w.q.InsertResultSchema(ctx, store.InsertResultSchemaParams{
			ID: s.id, Sha256: s.sha256, SchemaJson: s.json, Origin: s.origin, AddedSeq: added,
		}); err != nil {
			return fmt.Errorf("engine: register result schema %s: %w", s.id, err)
		}
		for _, k := range s.routingKeys {
			if err := w.q.InsertResultRoutingKey(ctx, store.InsertResultRoutingKeyParams{SchemaID: s.id, Key: k}); err != nil {
				return fmt.Errorf("engine: register routing key %s of %s: %w", k, s.id, err)
			}
		}
	}
	return nil
}
