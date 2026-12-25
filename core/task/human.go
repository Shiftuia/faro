package task

import (
	"errors"

	"github.com/Shiftuia/faro/contract"
)

// enterEntry finishes queueing a task: a human stage it enters at has no run for the scheduler to claim, so the
// stage's gate opens here, in the transaction of the input that queued it. queued is that input's state change; a task
// entering any other stage is left queued.
func enterEntry(s State, in Input, env Env, ids IDSource, queued Derived) (Output, error) {
	stage := env.Graph.EntryFor(s.Task.Record.Spec.Tier)
	if s.Task.Record.CurrentStage != nil {
		stage = *s.Task.Record.CurrentStage
	}
	def, ok := env.Graph.Stage(stage)
	if !ok || def.Kind != contract.StageKindHuman {
		return Output{State: s, Derived: []Derived{queued}}, nil
	}
	spec, ok := gateKindTable(def.Human.Gate)
	if !ok {
		return Output{}, errors.New("task: unknown gate kind " + string(def.Human.Gate))
	}
	opts := make([]contract.Option, 0, len(spec.FixedOptions))
	for _, fo := range spec.FixedOptions {
		opts = append(opts, contract.Option{ID: fo.ID, Label: fo.Label, Effect: fo.Effect})
	}
	s.Task.Record.CurrentStage = ptr(stage)
	out, err := appendGate(s, in, nil, def.Human.Gate, clipRunes(s.Task.Record.Spec.BriefMD, questionMaxRunes), opts,
		spec.DefaultOption, nil, contract.Context{Source: contract.ContextSourceHumanStage}, env, ids, nil)
	if err != nil {
		return Output{}, err
	}
	out.Derived = append([]Derived{queued}, out.Derived...)
	return out, nil
}
