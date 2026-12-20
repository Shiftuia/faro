// Package quota is the one owner of how an account's usage is asked of its CLI without a model turn. It speaks
// core's own words (usage, probe, due) and knows nothing of any CLI.
package quota

import (
	"context"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// GenericBlockWindow is the window name a limit failure stores when its CLI named no window: a generic block,
// not a window the account reported.
const GenericBlockWindow = "limit"

// IsGenericBlock reports whether w is a generic block: the rejection a limit failure stored under
// GenericBlockWindow rather than a window an account reported.
func IsGenericBlock(w contract.QuotaWindow) bool {
	return string(w.Window) == GenericBlockWindow && w.Status != nil && *w.Status == contract.LimitWindowStatusRejected
}

// Prober is the port a usage probe goes through; an adapter implements it for one CLI that can report usage
// without a model turn. An error is a *Failure.
type Prober interface {
	Usage(ctx context.Context, account contract.Account) ([]contract.LimitWindow, error)
}

// Reason says why a probe gave no windows.
type Reason string

const (
	// Unreachable: the CLI did not run or did not finish (spawn failure, timeout, non-zero exit).
	Unreachable Reason = "unreachable"
	// Refused: the CLI ran and answered that it could not report usage.
	Refused Reason = "refused"
	// Unreadable: the answer holds no usable window.
	Unreadable Reason = "unreadable"
)

// Failure is a probe that gave no windows. It never carries what the CLI printed.
type Failure struct {
	Reason Reason
	Err    error
}

func (f *Failure) Error() string {
	return "quota: usage probe " + string(f.Reason) + ": " + f.Err.Error()
}
func (f *Failure) Unwrap() error { return f.Err }

// Schedule is when each account was last probed. It is a value: each change returns a new one.
type Schedule struct {
	tried map[contract.Key]time.Time
}

// Due are the accounts of eligible, in their order, whose CLI has a prober and that were not tried within every
// of now. An attempt counts whether it answered or failed, so a failing CLI is asked once per span.
func (s Schedule) Due(eligible []contract.Account, probed func(contract.CLI) bool, now time.Time, every time.Duration) []contract.Key {
	var due []contract.Key
	for _, a := range eligible {
		if !probed(a.CLI) {
			continue
		}
		if at, ok := s.tried[a.ID]; ok && now.Sub(at) < every {
			continue
		}
		due = append(due, a.ID)
	}
	return due
}

// Tried records an attempt on id at at.
func (s Schedule) Tried(id contract.Key, at time.Time) Schedule {
	next := make(map[contract.Key]time.Time, len(s.tried)+1)
	for k, v := range s.tried {
		next[k] = v
	}
	next[id] = at
	return Schedule{tried: next}
}
