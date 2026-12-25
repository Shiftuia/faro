package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"strings"
	"sync"

	"github.com/Shiftuia/faro/contract"
)

// declProjection is the part of a pinned declaration a list, queue or summary read uses: its name,
// entry, stages and edges. Decoding only these keeps a member a later release made required (or
// removed) from failing a read that never looks at it; the members it does read still must hold
// their types and the stage kind enum.
type declProjection struct {
	Name  contract.Key `json:"name"`
	Entry contract.Key `json:"entry"`
	// EntryByTier is read so a queued task's stage is the one its tier enters at.
	EntryByTier contract.WorkTypeEntryByTier `json:"entry_by_tier"`
	Stages      []struct {
		ID   contract.Key       `json:"id"`
		Kind contract.StageKind `json:"kind"`
	} `json:"stages"`
	Edges []struct {
		From contract.Key `json:"from"`
		To   struct {
			Stage *contract.Key `json:"stage"`
		} `json:"to"`
	} `json:"edges"`
}

// maxReasonBytes bounds a marker's reason to the contract's 1000 characters.
const maxReasonBytes = 1000

// projectDeclaration reads raw, a stored declaration, through declProjection. The error names the
// member that is missing or invalid, as a JSON pointer, since it becomes a marker's reason.
func projectDeclaration(raw []byte) (contract.WorkType, error) {
	var p declProjection
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(&p); err != nil {
		var typed *json.UnmarshalTypeError
		if errors.As(err, &typed) {
			return contract.WorkType{}, fmt.Errorf("/%s: want %s, got %s", pointer(typed.Field), jsonKind(typed.Type), typed.Value)
		}
		return contract.WorkType{}, fmt.Errorf("declaration is not valid JSON: %w", err)
	}
	switch {
	case p.Name == "":
		return contract.WorkType{}, errors.New("/name: required")
	case p.Entry == "":
		return contract.WorkType{}, errors.New("/entry: required")
	case len(p.Stages) == 0:
		return contract.WorkType{}, errors.New("/stages: required, at least one stage")
	}
	out := contract.WorkType{Name: p.Name, Entry: p.Entry, EntryByTier: p.EntryByTier}
	for i, s := range p.Stages {
		switch s.Kind {
		case contract.StageKindExecute, contract.StageKindDeliver, contract.StageKindCheck, contract.StageKindIntegrate,
			contract.StageKindHuman:
		case "":
			return contract.WorkType{}, fmt.Errorf("/stages/%d/kind: required", i)
		default:
			return contract.WorkType{}, fmt.Errorf("/stages/%d/kind: unknown kind %q", i, s.Kind)
		}
		if s.ID == "" {
			return contract.WorkType{}, fmt.Errorf("/stages/%d/id: required", i)
		}
		out.Stages = append(out.Stages, contract.WorkTypeStage{ID: s.ID, Kind: s.Kind})
	}
	for i, e := range p.Edges {
		if e.From == "" {
			return contract.WorkType{}, fmt.Errorf("/edges/%d/from: required", i)
		}
		out.Edges = append(out.Edges, contract.Edge{From: e.From, To: contract.EdgeTo{Stage: e.To.Stage}})
	}
	return out, nil
}

// jsonKinds names the JSON type each Go kind a projection member has decodes from.
var jsonKinds = map[reflect.Kind]string{reflect.Slice: "an array", reflect.Struct: "an object", reflect.String: "a string"}

// jsonKind names the JSON type a Go type decodes from.
func jsonKind(t reflect.Type) string {
	if name, ok := jsonKinds[t.Kind()]; ok {
		return name
	}
	return t.Kind().String()
}

// pointer turns a Go decoder's dotted field path into a JSON pointer.
func pointer(field string) string { return strings.ReplaceAll(field, ".", "/") }

// unreadableLogged holds the shas whose unreadable declaration was already logged: a stored
// declaration never changes, so one record per sha per process says it all.
var unreadableLogged sync.Map

// unavailableMarker is the typed marker a read puts on a task whose declaration cannot be
// projected, and logs the first time it meets that sha.
func unavailableMarker(ctx context.Context, sha string, err error) *contract.PipelineUnavailable {
	if _, seen := unreadableLogged.LoadOrStore(sha, struct{}{}); !seen {
		slog.WarnContext(ctx, "declaration_unreadable", "sha256", sha, "error", err.Error())
	}
	reason := err.Error()
	if len(reason) > maxReasonBytes {
		reason = strings.ToValidUTF8(reason[:maxReasonBytes], "")
	}
	return &contract.PipelineUnavailable{Reason: reason}
}
