package task

import (
	"errors"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/node"
)

// StageCapacity is the whole need of a stage on capacity row key. A stage on the check row takes the task's
// primary repo's own check size where that repo row sets one (config bounds it by the row), and the row's value
// for any size the repo leaves unset. It reads the config the caller holds, so a reload changes the next
// admission and never a held run, whose need is its start job's.
func StageCapacity(cfg contract.Config, key contract.Key, taskRepos []contract.TaskRepo) (contract.CapacityRow, error) {
	row, ok := cfg.Capacity[string(key)]
	if !ok {
		return contract.CapacityRow{}, errors.New("task: unknown capacity key " + string(key))
	}
	if key != node.CheckCapacity {
		return row, nil
	}
	for _, tr := range taskRepos {
		if tr.Kind != contract.RepoKindPrimary {
			continue
		}
		for _, r := range cfg.Repos {
			if r.ID != tr.RepoID {
				continue
			}
			if r.CheckCPUTokens != nil {
				row.CPUTokens = *r.CheckCPUTokens
			}
			if r.CheckMemMiB != nil {
				row.MemMiB = *r.CheckMemMiB
			}
		}
		break
	}
	return row, nil
}
