// Command faro is the daemon. It composes the parts that are built and refuses to
// serve while the ones a real host needs are not.
package main

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
)

// host is what the daemon runs on.
type host struct {
	db           *sql.DB
	cfg          contract.Config
	skillsCommit contract.GitSHA
	transport    http.RoundTripper
	worker       worker.Dependencies
}

// openHost assembles the host's side of the daemon. Nothing does yet, so the
// binary fails closed.
var openHost = func(context.Context) (host, error) {
	return host{}, errors.New("faro: cannot serve: the service manager, CLI process, checkout and " +
		"instruction ports, the process lock, applying the config and the listeners are not built")
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := serve(ctx)
	stop()
	if err != nil && !errors.Is(err, context.Canceled) {
		slog.Error("serve_failed", "error", err.Error())
		os.Exit(1)
	}
}

func serve(ctx context.Context) error {
	on, err := openHost(ctx)
	if err != nil {
		return err
	}
	return runDaemon(ctx, on.db, on.cfg, on.skillsCommit, on.transport, on.worker)
}
