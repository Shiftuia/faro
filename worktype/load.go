// Package worktype strictly decodes work-type declarations from bytes, validates cross-file rules,
// builds stage graphs, and computes canonical content hashes.
package worktype

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
	"github.com/Shiftuia/faro/core/graph"
)

// Declaration is one validated work-type declaration with its pinned reference and graph.
type Declaration struct {
	Ref   contract.WorkTypeRef
	Decl  contract.WorkType
	Graph *graph.Graph
}

// Load decodes every file strictly against faro/work-type.v1, validates each declaration with
// graph.New plus the filename and cross-file alias rules, and returns declarations sorted by name.
// Any failure fails the whole load.
func Load(files map[string][]byte) ([]Declaration, error) {
	names := slices.Sorted(maps.Keys(files))
	decls := make([]Declaration, 0, len(names))
	seenNames := make(map[contract.Key]string, len(names))
	seenAliases := make(map[contract.Key]string)

	for _, fileName := range names {
		data := files[fileName]
		decl, err := decodeOne(fileName, data)
		if err != nil {
			return nil, err
		}
		if fileName != string(decl.Name)+".json" {
			return nil, errors.New("worktype: file " + fileName + " does not match name " + string(decl.Name))
		}
		if prev, dup := seenNames[decl.Name]; dup {
			return nil, errors.New("worktype: duplicate work type " + string(decl.Name) + " in " + prev + " and " + fileName)
		}
		seenNames[decl.Name] = fileName

		g, err := graph.New(decl)
		if err != nil {
			return nil, errors.New("worktype: " + fileName + ": " + err.Error())
		}
		for _, a := range decl.Intake.Aliases {
			if prev, dup := seenAliases[a.Name]; dup {
				return nil, errors.New("worktype: alias " + string(a.Name) + " duplicated in " + prev + " and " + fileName)
			}
			seenAliases[a.Name] = fileName
		}

		canon, err := canonicalJSON(data)
		if err != nil {
			return nil, errors.New("worktype: " + fileName + ": " + err.Error())
		}
		sum := sha256.Sum256(canon)
		decls = append(decls, Declaration{
			Ref: contract.WorkTypeRef{
				Name:    decl.Name,
				Version: decl.Version,
				SHA256:  contract.SHA256(hex.EncodeToString(sum[:])),
			},
			Decl:  decl,
			Graph: g,
		})
	}

	slices.SortFunc(decls, func(a, b Declaration) int {
		return strings.Compare(string(a.Ref.Name), string(b.Ref.Name))
	})
	if err := checkEscalations(decls); err != nil {
		return nil, err
	}
	return decls, nil
}

// checkEscalations validates the edges that create a task of another work type.
// The target is loaded and takes whatever the source accepted at intake, so the
// linked task can always be created. Escalations form no cycle: each one creates
// a task without a person asking for it.
func checkEscalations(decls []Declaration) error {
	byName := make(map[contract.Key]contract.WorkType, len(decls))
	for _, d := range decls {
		byName[d.Decl.Name] = d.Decl
	}
	// done marks a work type whose escalations are known to end.
	done, open := map[contract.Key]bool{}, map[contract.Key]bool{}
	var visit func(source contract.WorkType) error
	visit = func(source contract.WorkType) error {
		if done[source.Name] {
			return nil
		}
		if open[source.Name] {
			return errors.New("worktype: escalations form a cycle through " + string(source.Name))
		}
		open[source.Name] = true
		for _, e := range source.Edges {
			if e.To.Escalate == nil {
				continue
			}
			name := e.To.Escalate.WorkType
			target, ok := byName[name]
			if !ok {
				return errors.New("worktype: " + string(source.Name) + " escalates to unknown work type " + string(name))
			}
			if !takesAll(target, source) {
				return errors.New("worktype: " + string(name) + " does not take every task " + string(source.Name) + " can escalate")
			}
			if err := visit(target); err != nil {
				return err
			}
		}
		done[source.Name] = true
		return nil
	}
	for _, d := range decls {
		if err := visit(d.Decl); err != nil {
			return err
		}
	}
	return nil
}

// takesAll reports whether target accepts every repo count, option and number of
// acceptance items that source accepts.
func takesAll(target, source contract.WorkType) bool {
	slot := func(from, to *contract.WorkspaceKind) bool { return from == nil || to != nil }
	if !slot(source.Workspace.Zero, target.Workspace.Zero) || !slot(source.Workspace.One, target.Workspace.One) ||
		!slot(source.Workspace.Many, target.Workspace.Many) {
		return false
	}
	for _, option := range source.Intake.OptionsAllowed {
		if !slices.Contains(target.Intake.OptionsAllowed, option) {
			return false
		}
	}
	return target.Intake.AcceptanceMin <= source.Intake.AcceptanceMin
}

func decodeOne(fileName string, data []byte) (contract.WorkType, error) {
	v, err := decode.Decode("faro/work-type.v1", data)
	if err != nil {
		return contract.WorkType{}, errors.New("worktype: " + fileName + ": " + err.Error())
	}
	switch x := v.(type) {
	case contract.WorkType:
		return x, nil
	case *contract.WorkType:
		if x == nil {
			return contract.WorkType{}, errors.New("worktype: " + fileName + ": nil decoded declaration")
		}
		return *x, nil
	default:
		return contract.WorkType{}, errors.New("worktype: " + fileName + ": unexpected decoded type")
	}
}
