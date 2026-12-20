package engine

import (
	"strings"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/task"
)

// refuseModel is the refusal of a spec's model request, at intake and at release alike, judged by the catalog and
// the configuration in force: option_not_allowed where no agent stage of the work type takes a request,
// unknown_model unless the id is a canonical catalog id (an alias is none), and model_unroutable when, for a stage that
// takes it, no enabled account can serve the model inside the repos' data-use ceiling. Never a swap to another model.
func (w *writer) refuseModel(spec contract.TaskSpec, decl contract.WorkType, ceiling *contract.DataUse) *Refusal {
	if spec.Model == nil {
		return nil
	}
	var stages []contract.WorkTypeStage
	for _, s := range decl.Stages {
		if task.RequestFor(spec, s.Agent) != nil {
			stages = append(stages, s)
		}
	}
	if len(stages) == 0 {
		return refuseAt(contract.ErrorCodeOptionNotAllowed, "/model", "no agent stage of this work type takes a model")
	}
	if canonical, ok := w.models.Resolve(spec.Model.ID); !ok || canonical != spec.Model.ID {
		ids := make([]string, 0)
		for _, m := range task.ChoosableModels(w.cfg, w.models) {
			ids = append(ids, string(m.ID))
		}
		detail := "unknown model " + string(spec.Model.ID) + "; the models to choose from: " + strings.Join(ids, ", ")
		return refuseAt(contract.ErrorCodeUnknownModel, "/model/id", detail)
	}
	for _, s := range stages {
		candidates, err := task.ModelCandidates(w.cfg, w.models, *spec.Model, decl.Name, s.ID, spec.Tier)
		inside, _ := task.CandidatesWithin(candidates, ceiling)
		if err != nil || len(inside) == 0 {
			return refuse(contract.ErrorCodeModelUnroutable, "no enabled account can serve model "+string(spec.Model.ID)+
				" for stage "+string(s.ID)+" within the data use the task may use")
		}
	}
	return nil
}

// refuseAt is refuse with one detail at the JSON pointer path.
func refuseAt(code contract.ErrorCode, path, detail string) *Refusal {
	r := refuse(code, detail)
	r.Details = []contract.ErrorDetailsElem{{Path: path, Keyword: "model", Message: detail}}
	return r
}
