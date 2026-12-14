package step3_test

// Task 20274 AC-2: a reload may remove or disable the account a run past admission holds. When that run fails, the
// ladder must not leave a retry pinned to the account (a backoff retry or a resume): the scheduler cannot route
// it, and a restart refuses a database holding one. A session-loss end retries fresh, unpinned, for admission to
// route; a transient or limit end, whose retry is a pin by design, opens the failure gate instead. The account
// the run held is primary-account (w.admitted); env.Config is the configuration in force when the end applies. A
// limit that leaves another route already fails over fresh, so the limit case leaves none: its retry would wait
// for the reset pinned to the gone account.

import (
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/task"
)

// accountGone edits the world's configuration in force as a reload would: primary-account removed or disabled,
// another account of spareCLI left (subscription is the one the routing table names).
func accountGone(w *world, how string, spareCLI contract.CLI) {
	accounts := w.env.Config.Routing.Accounts
	spare := accounts[0]
	spare.ID, spare.CLI = "spare-account", spareCLI
	switch how {
	case "removed":
		w.env.Config.Routing.Accounts = []contract.Account{spare}
	case "disabled":
		off := accounts[0]
		off.Enabled = false
		w.env.Config.Routing.Accounts = []contract.Account{off, spare}
	}
}

func TestRunOnAGoneAccountNeverRetriesPinnedToIt(t *testing.T) {
	for _, how := range []string{"removed", "disabled"} {
		t.Run(how, func(t *testing.T) {
			sessionLoss := []contract.FailureClass{
				contract.FailureClassLost, contract.FailureClassStalled, contract.FailureClassSpawnError,
				contract.FailureClassGitFetchTimeout, contract.FailureClassCapacityLost,
			}
			for _, class := range sessionLoss {
				t.Run(string(class)+" retries fresh, unpinned", func(t *testing.T) {
					w := newWorld(t)
					r := w.toRunning()
					accountGone(w, how, contract.CLISubscription)
					res := w.accept(w.endedFail(r, class, w.sig(), nil))
					next := mustRetry(t, w, res, r, class, retryWant{attempt: 2, resumedFrom: false})
					if w.run(next).RetryAfter != nil {
						t.Errorf("%s: the retry waits until %s, want admission at once", class, *w.run(next).RetryAfter)
					}
					route, err := task.RetryRoute(w.state, next)
					if err != nil || route != nil {
						t.Errorf("%s: the retry is pinned to %+v (%v), want no pin", class, route, err)
					}
				})
			}
			t.Run("transient gates", func(t *testing.T) {
				w := newWorld(t)
				r := w.toRunning()
				accountGone(w, how, contract.CLISubscription)
				sig := w.sig()
				res := w.accept(w.endedFail(r, contract.FailureClassTransient, sig, nil))
				mustFailureGate(t, w, res, r, contract.FailureClassTransient, sig)
			})
			t.Run("limit with a reset and no other route gates", func(t *testing.T) {
				w := newWorld(t)
				r := w.toRunning()
				accountGone(w, how, contract.CLICodex)
				sig := w.sig()
				reset := w.now.Add(3 * time.Hour)
				res := w.accept(w.endedFail(r, contract.FailureClassLimit, sig, &reset))
				mustFailureGate(t, w, res, r, contract.FailureClassLimit, sig)
			})
		})
	}
}

// The account still configured and enabled keeps the ladder as it is: the pin is what a resume and a backoff need.
func TestRunOnAKeptAccountStillRetriesPinned(t *testing.T) {
	w := newWorld(t)
	r := w.toRunning()
	res := w.accept(w.endedFail(r, contract.FailureClassLost, w.sig(), nil))
	next := mustRetry(t, w, res, r, contract.FailureClassLost, retryWant{attempt: 2, resumedFrom: true})
	route, err := task.RetryRoute(w.state, next)
	if err != nil || route == nil || route.AccountID != "primary-account" {
		t.Errorf("the resume is pinned to %+v (%v), want primary-account", route, err)
	}
}
