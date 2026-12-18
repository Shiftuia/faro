package prepare

import (
	"errors"

	"github.com/Shiftuia/faro/contract"
)

// CheckParams refuses an agent stage's params its workspace kind does not take: every kind this
// build runs (ro-main, ro-main-set, dir, rw-main, workdir) takes none.
func CheckParams(kind contract.WorkspaceKind, params contract.StageAgentParams) error {
	switch kind {
	case contract.WorkspaceKindRoMain, contract.WorkspaceKindRoMainSet, contract.WorkspaceKindDir, contract.WorkspaceKindRwMain,
		contract.WorkspaceKindWorkdir:
		if len(params) > 0 {
			return errors.New("worker/prepare: workspace kind " + string(kind) + " takes no params")
		}
		return nil
	default:
		return errors.New("worker/prepare: unknown workspace kind " + string(kind))
	}
}
