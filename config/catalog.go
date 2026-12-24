package config

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
	"github.com/Shiftuia/faro/core/pricing"
)

// LoadModelCatalog reads the model catalog file (faro/model-catalog.v1, TOML): strict decode, then the catalog's
// own row checks, each refusal naming its row. It is read at start, on every reload and by config validate.
func LoadModelCatalog(path string) (pricing.Catalog, error) {
	doc, err := loadDocument[contract.ModelCatalog](path, "model catalog", "faro/model-catalog.v1")
	if err != nil {
		return pricing.Catalog{}, err
	}
	catalog, err := pricing.New(*doc)
	if err != nil {
		return pricing.Catalog{}, fmt.Errorf("config: model catalog %s: %w", path, err)
	}
	return catalog, nil
}

// loadDocument reads the TOML file at path and strictly decodes it as schema; kind names the file in errors.
func loadDocument[T any](path, kind, schema string) (*T, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("config: read %s %s: %w", kind, path, err)
	}
	if len(data) > decode.DefaultMaxMessageBytes {
		return nil, fmt.Errorf("config: %s %s exceeds %d bytes", kind, path, decode.DefaultMaxMessageBytes)
	}
	var raw map[string]any
	if _, err := toml.Decode(string(data), &raw); err != nil {
		return nil, fmt.Errorf("config: parse TOML %s: %w", path, err)
	}
	norm, err := normalizeTOMLMap(raw)
	if err != nil {
		return nil, fmt.Errorf("config: %s %s: %w", kind, path, err)
	}
	body, err := json.Marshal(norm)
	if err != nil {
		return nil, fmt.Errorf("config: encode %s %s: %w", kind, path, err)
	}
	v, err := decode.Decode(schema, body)
	if err != nil {
		if unknown := decode.UnknownKeys(err); len(unknown) > 0 {
			return nil, fmt.Errorf("config: %s schema %s: %w (unknown keys: %s)", kind, path, err, strings.Join(unknown, ", "))
		}
		return nil, fmt.Errorf("config: %s schema %s: %w", kind, path, err)
	}
	doc, ok := v.(*T)
	if !ok {
		return nil, fmt.Errorf("config: %s %s: unexpected decoded type %T", kind, path, v)
	}
	return doc, nil
}
