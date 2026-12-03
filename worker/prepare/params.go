package prepare

import (
	"errors"

	"github.com/Shiftuia/faro/contract"
)

// CheckParams refuses an agent stage's params its workspace kind does not take: every kind this
// build runs (ro-main, ro-main-set, dir) takes none. rw-main is declarable but refused at the
// work-type loader before this is ever reached; a writable workspace's own params arrive once its
// own exec half is built.
func CheckParams(kind contract.WorkspaceKind, params contract.StageAgentParams) error {
	switch kind {
	case contract.WorkspaceKindRoMain, contract.WorkspaceKindRoMainSet, contract.WorkspaceKindDir:
		if len(params) > 0 {
			return errors.New("worker/prepare: workspace kind " + string(kind) + " takes no params")
		}
		return nil
	case contract.WorkspaceKindRwMain:
		return errors.New("worker/prepare: workspace kind " + string(kind) + " is not yet built")
	default:
		return errors.New("worker/prepare: unknown workspace kind " + string(kind))
	}
}
