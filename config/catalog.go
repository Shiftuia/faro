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
	data, err := os.ReadFile(path)
	if err != nil {
		return pricing.Catalog{}, fmt.Errorf("config: read model catalog %s: %w", path, err)
	}
	if len(data) > decode.DefaultMaxMessageBytes {
		return pricing.Catalog{}, fmt.Errorf("config: model catalog %s exceeds %d bytes", path, decode.DefaultMaxMessageBytes)
	}
	var raw map[string]any
	if _, err := toml.Decode(string(data), &raw); err != nil {
		return pricing.Catalog{}, fmt.Errorf("config: parse TOML %s: %w", path, err)
	}
	norm, err := normalizeTOMLMap(raw)
	if err != nil {
		return pricing.Catalog{}, fmt.Errorf("config: model catalog %s: %w", path, err)
	}
	body, err := json.Marshal(norm)
	if err != nil {
		return pricing.Catalog{}, fmt.Errorf("config: encode model catalog %s: %w", path, err)
	}
	v, err := decode.Decode("faro/model-catalog.v1", body)
	if err != nil {
		if unknown := decode.UnknownKeys(err); len(unknown) > 0 {
			return pricing.Catalog{}, fmt.Errorf("config: model catalog schema %s: %w (unknown keys: %s)", path, err, strings.Join(unknown, ", "))
		}
		return pricing.Catalog{}, fmt.Errorf("config: model catalog schema %s: %w", path, err)
	}
	doc, ok := v.(*contract.ModelCatalog)
	if !ok {
		return pricing.Catalog{}, fmt.Errorf("config: model catalog %s: unexpected decoded type %T", path, v)
	}
	catalog, err := pricing.New(*doc)
	if err != nil {
		return pricing.Catalog{}, fmt.Errorf("config: model catalog %s: %w", path, err)
	}
	return catalog, nil
}
