package modelrequest_test

import (
	"net/http"
	"path/filepath"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/config"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/pricing"
)

const schemaModels = "faro/api-read.v1#/$defs/model_list"

// AC-3: GET /v1/models lists, in catalog order with family and label, the catalog models some routing candidate
// serves on an enabled account: not GPT-5 (its account is disabled) nor Haiku (no candidate).
func TestTheModelsReadListsTheChoosableModels(t *testing.T) {
	f := newFixture(t)
	got := f.get("/v1/models", studioToken, schemaModels, http.StatusOK)
	want(t, "schema", got["schema"], any("faro.api.v1.models"))
	requireIDs(t, "models", modelIDs(got), choosable)
	want(t, "gemini entry", string(encoded(t, got["models"].([]any)[3])),
		`{"family":"gemini","id":"`+geminiID+`","label":"Gemini 3.1 Pro"}`)
}

// AC-3: the list follows the configuration and the catalog in force: a reload that disables Google's account drops
// Gemini and gpt-oss, one that enables codex's adds GPT-5, and a catalog without Sonnet drops it; a switched-off
// account is a wait, not an absence, so it keeps its models listed.
func TestTheModelsReadFollowsReloads(t *testing.T) {
	f := newFixture(t)
	f.post("/v1/switches", ownerToken, object{"schema": "faro.switch-set.v1", "kind": "account_off", "subject": "google-main",
		"value": 1, "reason": "the owner uses it interactively", "expires_at": nil, "idempotency_key": "off-google"}, http.StatusOK)
	requireIDs(t, "models while switched off", modelIDs(f.get("/v1/models", studioToken, schemaModels, http.StatusOK)), choosable)

	f.reload(func(cfg *contract.Config) { accountEnabled(cfg, "google-main", false) })
	requireIDs(t, "models without Google", modelIDs(f.get("/v1/models", studioToken, schemaModels, http.StatusOK)),
		[]string{opusID, sonnetID})

	f.reload(func(cfg *contract.Config) {
		accountEnabled(cfg, "google-main", true)
		accountEnabled(cfg, "openai-main", true)
	})
	requireIDs(t, "models with codex", modelIDs(f.get("/v1/models", studioToken, schemaModels, http.StatusOK)),
		[]string{opusID, sonnetID, gptID, ossID, geminiID})

	doc := catalogDoc()
	doc.Models = append(doc.Models[:1], doc.Models[2:]...)
	smaller, err := pricing.New(doc)
	must(t, err)
	f.reloadWith(f.cfg, smaller)
	requireIDs(t, "models without Sonnet in the catalog", modelIDs(f.get("/v1/models", studioToken, schemaModels, http.StatusOK)),
		[]string{opusID, gptID, ossID, geminiID})
	refused(t, f.submit(studioToken, spec("sonnet-gone", model(sonnetID, "")), http.StatusUnprocessableEntity), "unknown_model", "/model/id")
}

// AC-3: the read needs read permission and takes no query parameter.
func TestTheModelsReadNeedsReadAndNoParameters(t *testing.T) {
	f := newFixture(t)
	refused(t, f.get("/v1/models", writerToken, schemaModels, http.StatusForbidden), "forbidden", "")
	refused(t, f.get("/v1/models?family=gemini", studioToken, schemaModels, http.StatusUnprocessableEntity), "schema_invalid", "")
}

// AC-1 (task 80876): with the shipped config/models.toml and unchanged opus/sonnet alias routes, GET /v1/models
// exposes the 5.6 models and labels for model pickers and no longer maps those alias routes to 5.5.
func TestTheModelsReadWithShippedCatalogShowsClaude56Labels(t *testing.T) {
	f := newFixture(t)
	shippedCatalog, err := config.LoadModelCatalog(filepath.Join(shipped.Root(t), "config", "models.toml"))
	must(t, err)
	f.reloadWith(f.cfg, shippedCatalog)

	got := f.get("/v1/models", studioToken, schemaModels, http.StatusOK)
	byID := map[string]object{}
	for _, raw := range got["models"].([]any) {
		entry := raw.(object)
		byID[entry["id"].(string)] = entry
	}
	for id, wantLabel := range map[string]string{
		"claude-opus-5-6":   "Claude Opus 5.6",
		"claude-sonnet-5-6": "Claude Sonnet 5.6",
	} {
		entry, ok := byID[id]
		if !ok {
			t.Fatalf("GET /v1/models did not offer %s; got %v", id, modelIDs(got))
		}
		want(t, id+" family", entry["family"], any("claude"))
		want(t, id+" label", entry["label"], any(wantLabel))
	}
	for _, stale := range []string{"claude-opus-5-5", "claude-sonnet-5-5"} {
		if _, ok := byID[stale]; ok {
			t.Errorf("GET /v1/models still mapped opus/sonnet alias route to %s", stale)
		}
	}
}
