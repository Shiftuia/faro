package step7_test

import (
	"context"
	"errors"
	"net/http"
	"os"
	"testing"

	leases "github.com/Shiftuia/faro/adapters/hostres"
	"github.com/Shiftuia/faro/contract"
)

type resetCommitBoundary struct {
	leases.State
	committed chan<- struct{}
	resume    <-chan struct{}
}

func (s resetCommitBoundary) ResetHostresHistory(ctx context.Context, host string, gen int) error {
	if err := s.State.ResetHostresHistory(ctx, host, gen); err != nil {
		return err
	}
	s.committed <- struct{}{}
	select {
	case <-s.resume:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// INV-21
func TestResetCancelsPausedCommandAdmission(t *testing.T) {
	for _, operation := range []string{"submit", "lookup", "release"} {
		t.Run(operation, func(t *testing.T) {
			scenario(t, func(t *testing.T, b *lab) {
				cmd := b.prepare("paused-" + operation)
				path, key, wantState := submit, secret, "failed/capacity_lost"
				switch operation {
				case "lookup":
					b.establish()
					retired := session{ID: id(13), Secret: "cccccccccccccccccccccccccccccccc"}
					saved := sessions{Current: session{old, secret}, Retiring: []session{retired}}
					must(t, os.WriteFile(string(b.cfg.Hostres.SessionsFile), []byte(encode(t, saved)), 0600))
					b.intent(cmd, retired.ID)
					path, key = "/v1/sessions/"+retired.ID+"/lease", retired.Secret
				case "release":
					b.seedView(cmd, 50, "granted", 0, 7)
					path = leasePath(50) + "/release"
				}
				if operation != "submit" {
					_, err := b.engine.CancelTask(t.Context(), b.cfg.Clients[0].Actor, *cmd.TaskID,
						contract.CancelRequest{IdempotencyKey: "pause-release", Reason: "operator request"})
					must(t, err)
					cmd = b.claim(t, contract.CommandKindStopJob)
					wantState = "stopping/-"
				}

				prepared := make(chan *http.Request, 1)
				admit := make(chan struct{})
				sent := make(chan struct{}, 1)
				committed, resume := make(chan struct{}, 1), make(chan struct{})
				port := resetCommitBoundary{State: leases.StateFor(b.engine), committed: committed, resume: resume}
				b.startWithTransport(port, roundTrip(func(req *http.Request) (*http.Response, error) {
					if req.URL.Path != path || req.Header.Get("Authorization") != "Bearer "+key {
						return b.exchange(req)
					}
					// The command has built an authenticated request. The fake
					// transport holds it before admitting it to the broker.
					select {
					case prepared <- req:
					default:
					}
					select {
					case <-admit:
					case <-req.Context().Done():
						return nil, req.Context().Err()
					}
					if err := req.Context().Err(); err != nil {
						return nil, err
					}
					select {
					case sent <- struct{}{}:
					default:
					}
					return nil, errors.New("test broker received an abandoned request")
				}))
				stream := b.next(events)
				b.handle(cmd)
				var request *http.Request
				b.waitFor("authenticated request at transport admission", func() bool {
					select {
					case request = <-prepared:
						return true
					default:
						return false
					}
				})
				equal(t, request.Context().Err(), nil)
				equal(t, b.historyGen(), 0)

				cursorUnknown(t, stream)
				b.waitFor("reset commit before session replacement", func() bool {
					select {
					case <-committed:
						return true
					default:
						return false
					}
				})
				equal(t, b.historyGen(), 1)
				equal(t, b.state(cmd), wantState)
				equal(t, b.resetAlerts(), 1)
				if request.Context().Err() == nil {
					t.Error("request admission remained live after the reset committed")
				}
				close(admit)
				b.pump()
				select {
				case <-sent:
					t.Error("transport admitted a command with abandoned credentials")
				default:
				}
				close(resume)
				b.waitFor("fresh session", func() bool { return b.sessions(t).Current.ID == fresh })
			})
		})
	}
}
