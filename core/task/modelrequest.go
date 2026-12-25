package task

import (
	"errors"
	"slices"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/pricing"
)

// ErrModelEffort marks a model request whose effort this build does not know; intake reports it at /model/effort.
var ErrModelEffort = errors.New("task: unknown model effort")

// RequestFor is the model request that applies to a stage: the task's, when the stage's declaration lets a task
// replace its model (model_override), else none. A work type no stage of which sets it takes no request at
// intake, so one request can never put tests, implement and review on one model family.
func RequestFor(spec contract.TaskSpec, agent *contract.StageAgent) *contract.ModelRequest {
	if spec.Model == nil || agent == nil || !agent.ModelOverride {
		return nil
	}
	return spec.Model
}

// validateModelRequest is the part of a request's shape the schema leaves open: the effort is one this build
// knows (the key rule holds for any effort, and which ones exist is the build's vocabulary).
func validateModelRequest(req contract.ModelRequest) error {
	if req.Effort != nil && (!validEffort(*req.Effort) || !slices.Contains(contract.KnownEffortValues, *req.Effort)) {
		return errors.Join(ErrModelEffort, errors.New("task: unknown model effort "+string(*req.Effort)))
	}
	return nil
}

// served reports whether some account of c's cli is enabled: an account a switch turned off still serves, as
// that is a wait and not an absence.
func served(cfg contract.Config, c contract.Candidate) bool {
	return slices.ContainsFunc(cfg.Routing.Accounts, func(a contract.Account) bool { return a.Enabled && a.CLI == c.CLI })
}

// resolvesTo reports whether the candidate's model, as its CLI spells it, is the catalog model id.
func resolvesTo(models pricing.Catalog, c contract.Candidate, id contract.Key) bool {
	got, ok := models.Resolve(c.Model)
	return ok && got == id
}

// ModelCandidates are the candidates serving the requested model, in the order routing tries them: those of
// the routing row matching the stage first, in row order, then those of the other rows in table order. A candidate
// counts when its model resolves to the request through the catalog and its cli has an enabled account; the first
// of a (cli, model) pair wins, and a requested effort replaces the candidate's: a pair the catalog says does not
// take that effort is no candidate. The role's default model is not
// one: the request replaces it. Nothing outside the model is ever offered, so a request is never swapped.
func ModelCandidates(
	cfg contract.Config,
	models pricing.Catalog,
	req contract.ModelRequest,
	workType, stage contract.Key,
	tier contract.Tier,
) ([]contract.Candidate, error) {
	id, ok := models.Resolve(req.ID)
	if !ok {
		return nil, nil
	}
	table := cfg.Routing.Table
	matched, err := matchRoutingRow(table, workType, stage, tier)
	if err != nil {
		return nil, err
	}
	var out []contract.Candidate
	take := func(row contract.ConfigRoutingTableElem) {
		for _, c := range row.Candidates {
			if !resolvesTo(models, c, id) || !served(cfg, c) ||
				slices.ContainsFunc(out, func(o contract.Candidate) bool { return o.CLI == c.CLI && o.Model == c.Model }) {
				continue
			}
			if req.Effort != nil {
				if !models.Accepts(c.CLI, c.Model, *req.Effort) {
					continue
				}
				c.Effort = *req.Effort
			}
			out = append(out, c)
		}
	}
	take(table[matched])
	for i, row := range table {
		if i != matched {
			take(row)
		}
	}
	return out, nil
}

// ChoosableModels are the catalog models, in catalog order, that some routing candidate resolves to and whose
// cli has an enabled account: the ones a client may request. It reads configuration only, so a model whose
// accounts are switched off stays listed.
func ChoosableModels(cfg contract.Config, models pricing.Catalog) []contract.ModelEntry {
	out := []contract.ModelEntry{}
	for _, m := range models.Models() {
		if slices.ContainsFunc(cfg.Routing.Table, func(row contract.ConfigRoutingTableElem) bool {
			return slices.ContainsFunc(row.Candidates, func(c contract.Candidate) bool { return resolvesTo(models, c, m.ID) && served(cfg, c) })
		}) {
			out = append(out, m)
		}
	}
	return out
}
