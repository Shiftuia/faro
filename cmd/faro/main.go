// Command faro is the daemon, its client and the payload of a stage run's unit.
// The daemon serves the API on the configured Unix socket and, when set, a TCP
// address; the client commands read and create tasks through it.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"

	"github.com/Shiftuia/faro/cli"
)

// readCommands are the subcommands served by the read client; any other
// invocation starts the daemon.
var readCommands = []string{"task", "stage-run", "queue", "events", "insights", "health"}

// localBase is the placeholder host of requests that travel over the Unix socket.
const localBase = "http://faro"

func main() {
	args := os.Args[1:]
	if len(args) > 0 && slices.Contains(readCommands, args[0]) {
		os.Exit(runClient(args))
	}
	if len(args) == 3 && args[0] == "worker" && args[1] == "exec" {
		os.Exit(runPayload(args[2]))
	}
	if len(args) > 1 || (len(args) == 1 && args[0] != "serve") {
		_, _ = fmt.Fprintln(os.Stderr,
			"usage: faro serve | faro worker exec <run dir> | faro "+strings.Join(readCommands, "|")+" ...")
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := serve(ctx)
	stop()
	if err != nil && !errors.Is(err, context.Canceled) {
		attrs := []any{"error", err.Error()}
		var coded *codedError
		if errors.As(err, &coded) {
			attrs = append([]any{"code", coded.code}, attrs...)
		}
		slog.Error("serve_failed", attrs...)
		os.Exit(1)
	}
}

// runClient runs one client command against the server named by FARO_URL and
// FARO_TOKEN or, without them, against the Unix socket of the configured daemon,
// where the caller is its own user and sends no token. Creating a task is always
// local: a remote URL selects reads only.
func runClient(args []string) int {
	env := cli.Env{Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr}
	creating := len(args) > 1 && args[0] == "task" && args[1] == "create"
	if base := os.Getenv("FARO_URL"); base != "" && !creating {
		env.Base, env.Token = base, os.Getenv("FARO_TOKEN")
	} else {
		socket, err := localSocket()
		if err != nil {
			_, _ = fmt.Fprintf(os.Stderr, "faro: %v\n", err)
			return 1
		}
		env.Base = localBase
		env.Transport = &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				var dialer net.Dialer
				return dialer.DialContext(ctx, "unix", socket)
			},
			DisableKeepAlives: true,
		}
	}
	return cli.Run(context.Background(), args, env)
}

func localSocket() (string, error) {
	path, err := configPath()
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", path, err)
	}
	paths, err := readServerPaths(path, data)
	if err != nil {
		return "", err
	}
	return paths.socket, nil
}
