// Package worktype strictly decodes work-type declarations from bytes, validates cross-file rules,
// builds stage graphs, and computes canonical content hashes.
package worktype

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
	"github.com/Shiftuia/faro/core/graph"
	"github.com/Shiftuia/faro/jcs"
	"github.com/Shiftuia/faro/resultschema"
)

// schemasPrefix is the key prefix under which Load takes a result schema file, as a declaration's
// work_types_dir/schemas/<file> reaches it.
const schemasPrefix = "schemas/"

// ReservedToolchainImageKey names no config row: an rw-main agent stage's config.images
// resolves through the repo contract instead.
const ReservedToolchainImageKey = graph.ReservedToolchainImageKey

// Declaration is one validated work-type declaration with its pinned reference, graph and the
// result schemas its stages name.
type Declaration struct {
	Ref     contract.WorkTypeRef
	Decl    contract.WorkType
	Graph   *graph.Graph
	Schemas []*resultschema.Schema
}

// Load decodes every declaration file strictly against faro/work-type.v2 and every
// "schemas/<file>" entry as a result schema, validates each declaration with graph.New plus the
// filename and cross-file alias rules, and returns declarations sorted by name. A schema no
// declaration names, a declaration naming one absent, and any single-declaration or alias rule
// fail the whole load.
func Load(files map[string][]byte) ([]Declaration, error) {
	schemas, err := loadResultSchemas(files)
	if err != nil {
		return nil, err
	}
	used := make(map[contract.OutputContract]bool, len(schemas))

	names := slices.Sorted(maps.Keys(files))
	decls := make([]Declaration, 0, len(names))
	seenNames := make(map[contract.Key]string, len(names))
	seenAliases := make(map[contract.Key]string)

	for _, fileName := range names {
		if strings.HasPrefix(fileName, schemasPrefix) {
			continue
		}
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

		declSchemas, results, err := resultsFor(decl, schemas)
		if err != nil {
			return nil, errors.New("worktype: " + fileName + ": " + err.Error())
		}
		for _, s := range declSchemas {
			used[s.ID()] = true
		}

		g, err := graph.New(decl, results)
		if err != nil {
			return nil, errors.New("worktype: " + fileName + ": " + err.Error())
		}
		for _, a := range decl.Intake.Aliases {
			if prev, dup := seenAliases[a.Name]; dup {
				return nil, errors.New("worktype: alias " + string(a.Name) + " duplicated in " + prev + " and " + fileName)
			}
			seenAliases[a.Name] = fileName
		}

		sha, err := bundleSHA256(data, declSchemas)
		if err != nil {
			return nil, errors.New("worktype: " + fileName + ": " + err.Error())
		}
		decls = append(decls, Declaration{
			Ref: contract.WorkTypeRef{
				Name:    decl.Name,
				Version: decl.Version,
				SHA256:  sha,
			},
			Decl:    decl,
			Graph:   g,
			Schemas: declSchemas,
		})
	}

	for file, s := range schemas {
		if !used[s.ID()] {
			return nil, errors.New("worktype: " + schemasPrefix + file + " is not named by any declaration")
		}
	}

	slices.SortFunc(decls, func(a, b Declaration) int {
		return strings.Compare(string(a.Ref.Name), string(b.Ref.Name))
	})
	return decls, nil
}

// loadResultSchemas parses every "schemas/<file>" entry of files as a result schema, keyed by
// file name (without the schemas/ prefix).
func loadResultSchemas(files map[string][]byte) (map[string]*resultschema.Schema, error) {
	out := make(map[string]*resultschema.Schema)
	for _, key := range slices.Sorted(maps.Keys(files)) {
		file, ok := strings.CutPrefix(key, schemasPrefix)
		if !ok {
			continue
		}
		s, err := resultschema.Parse(file, files[key])
		if err != nil {
			return nil, errors.New("worktype: " + err.Error())
		}
		out[file] = s
	}
	return out, nil
}

// resultsFor is the subset of schemas decl's execute stages name, as a sorted Declaration.Schemas
// list and as the graph.Result values graph.New checks the declaration against. A stage naming an
// id absent from schemas fails naming that id.
func resultsFor(decl contract.WorkType, schemas map[string]*resultschema.Schema) ([]*resultschema.Schema, []graph.Result, error) {
	byID := make(map[contract.OutputContract]*resultschema.Schema, len(schemas))
	for _, s := range schemas {
		byID[s.ID()] = s
	}
	seen := make(map[contract.OutputContract]bool)
	var list []*resultschema.Schema
	for _, stage := range decl.Stages {
		if stage.Kind != contract.StageKindExecute || stage.Agent == nil {
			continue
		}
		s, ok := byID[stage.Agent.ResultSchema]
		if !ok {
			return nil, nil, errors.New(string(stage.Agent.ResultSchema) + " is not a loaded result schema")
		}
		if !seen[s.ID()] {
			seen[s.ID()] = true
			list = append(list, s)
		}
	}
	slices.SortFunc(list, func(a, b *resultschema.Schema) int {
		return strings.Compare(string(a.ID()), string(b.ID()))
	})
	results := make([]graph.Result, 0, len(list))
	for _, s := range list {
		results = append(results, graph.Result{
			ID: s.ID(), SHA256: s.SHA256(), Schema: string(s.JSON()), Wire: string(s.Wire()),
			RoutingKeys: s.RoutingKeys(), Members: s.Members(), Question: s.HasQuestion(),
		})
	}
	return list, results, nil
}

// bundleSHA256 is the declaration's pin: sha256(JCS({"declaration": D, "result_schemas": {id:
// sha256}})), covering every result schema its stages name, so an edited schema needs a new id.
func bundleSHA256(declaration []byte, schemas []*resultschema.Schema) (contract.SHA256, error) {
	byID := make(map[string]string, len(schemas))
	for _, s := range schemas {
		byID[string(s.ID())] = string(s.SHA256())
	}
	raw, err := json.Marshal(struct {
		Declaration   json.RawMessage   `json:"declaration"`
		ResultSchemas map[string]string `json:"result_schemas"`
	}{Declaration: declaration, ResultSchemas: byID})
	if err != nil {
		return "", err
	}
	canon, err := jcs.CanonicalJSON(raw)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(canon)
	return contract.SHA256(hex.EncodeToString(sum[:])), nil
}

func decodeOne(fileName string, data []byte) (contract.WorkType, error) {
	v, err := decode.Decode("faro/work-type.v2", data)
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
