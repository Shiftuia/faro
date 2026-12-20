package engine

import (
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/pricing"
	"github.com/Shiftuia/faro/core/task"
)

// ChoosableModels is GET /v1/models: the catalog models a task may request, from the configuration and the
// catalog in force. It reads no database: a switch is a wait, not an absence.
func ChoosableModels(cfg contract.Config, models pricing.Catalog) contract.ModelList {
	return contract.ModelList{Schema: "faro.api.v1.models", Models: task.ChoosableModels(cfg, models)}
}
