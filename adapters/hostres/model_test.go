package hostres

import (
	"testing"

	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/contract"
)

// The job's grant wait is the lease request's wait_timeout_s: hostres counts the queued time and ends the lease
// timed_out. A job without one waits without bound.
func TestLeaseRequestCarriesTheJobsGrantWait(t *testing.T) {
	limit := 86400
	for _, wait := range []*int{nil, &limit} {
		job := contract.Job{Timeouts: contract.JobTimeouts{WallS: 60, GrantWaitS: wait}}
		got, err := leaseRequest(broker.Run{ID: "run", Job: &job}, "request")
		if err != nil {
			t.Fatal(err)
		}
		if (got.WaitTimeoutS == nil) != (wait == nil) || wait != nil && *got.WaitTimeoutS != *wait {
			t.Errorf("wait_timeout_s %v, want the job's %v", got.WaitTimeoutS, wait)
		}
	}
}
