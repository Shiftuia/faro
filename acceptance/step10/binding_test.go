package step10_test

import (
	"context"
	"net"
	"net/http"

	"github.com/Shiftuia/faro/worker"
)

const productionBinding = false

func containerWorker(_ containerSettings, deps worker.Dependencies) *worker.Worker {
	return worker.New(deps)
}

func modelProxy(_ []string, _ func(context.Context, string, string) (net.Conn, error)) http.Handler {
	return http.NotFoundHandler()
}

var pinnedCheckout = worker.RepoCheckout(0)
