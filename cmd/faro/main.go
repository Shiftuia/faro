// Command faro is the daemon, its client and the payload of a stage run's unit.
// The daemon serves the API on the configured Unix socket and, when set, a TCP
// address; the client commands read and create tasks through it.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/Shiftuia/faro/cli"
)

// localBase is the placeholder host of requests that travel over the Unix socket.
const localBase = "http://faro"

// command is one entry of commandTable: a complete command path, its help
// line arguments and whether it always writes over the local Unix socket
// regardless of FARO_URL.
type command struct {
	name  string
	args  string
	local bool
}

// commandTable is the single source for CLI dispatch and help: every
// production command path the shipped binary accepts.
func commandTable() []command {
	return []command{
		{name: "serve"},
		{name: "config validate", args: "[path]"},
		{name: "worker exec", args: "<run dir>"},
		{name: "task create", args: "(the task spec as JSON on standard input)", local: true},
		{name: "task submit", args: "<spec.json|->", local: true},
		{name: "task show", args: "<id|#seq>"},
		{name: "task list", args: "[--state S] [--repo R] [--label L]... [--any-label L]... [--work-type W] [--text T] [--archived] [--fields a,b] [--json] [--limit N] [--before-seq N]"},
		{name: "task release", args: "<id|#seq>...", local: true},
		{name: "task resume", args: "<id|#seq> [--from-stage stage] [--note text]", local: true},
		{name: "task cancel", args: "<id|#seq>... --reason text", local: true},
		{name: "task label", args: "<id|#seq> +label|-label...", local: true},
		{name: "task priority", args: "<id|#seq> p1|p2|p3", local: true},
		{name: "task archive", args: "<id|#seq>...", local: true},
		{name: "ready", args: "[--repo R] [--label L]... [--any-label L]... [--work-type W] [--text T] [--fields a,b]"},
		{name: "attention", args: "[--hours N]"},
		{name: "gate answer", args: "<gate-id> <option> [--extend-budget-s seconds] [--reason text]", local: true},
		{name: "stage-run show", args: "<id>"},
		{name: "transcript show", args: "<stage-run> [--page N] [--json] [--native [--inv N]]", local: true},
		{name: "queue"},
		{name: "quota"},
		{name: "halt on", args: "--reason text", local: true},
		{name: "halt off", args: "[--reason text]", local: true},
		{name: "drain on", args: "--reason text", local: true},
		{name: "drain off", args: "[--reason text]", local: true},
		{name: "account off", args: "<id> --reason text", local: true},
		{name: "account on", args: "<id> [--reason text]", local: true},
		{name: "account signed-in", args: "<id>", local: true},
		{name: "cli off", args: "<cli> --reason text", local: true},
		{name: "cli on", args: "<cli> [--reason text]", local: true},
		{name: "switch list"},
		{name: "events", args: "[--since N] [--task ID] [--limit N]"},
		{name: "insights", args: "usage|time|failure_rate|models --from T --to T [--group-by a,b]"},
		{name: "health"},
		{name: "work-type list"},
		{name: "mcp list"},
		{name: "maintenance gc", args: "[--wait-s N]", local: true},
		{name: "maintenance backup", args: "[--wait-s N]", local: true},
		{name: "maintenance migrate-transcripts", args: "[--wait-s N]", local: true},
		{name: "maintenance normalize-transcripts", args: "[--wait-s N]", local: true},
	}
}

// helpText renders commandTable once, for both top-level help and the usage
// a client command prints on a syntax error, so neither drifts from the
// other.
func helpText() string {
	var b strings.Builder
	b.WriteString("usage: faro <command>\n")
	for _, c := range commandTable() {
		line := "  faro " + c.name
		if c.args != "" {
			line += " " + c.args
		}
		b.WriteString(line + "\n")
	}
	return b.String()
}

func printHelp(w io.Writer) {
	_, _ = fmt.Fprint(w, helpText())
}

// matchCommand finds the command table entry whose name is the longest
// space-separated prefix of args, and returns the remaining arguments.
func matchCommand(args []string) (command, []string, bool) {
	best, bestLen := command{}, -1
	for _, c := range commandTable() {
		tokens := strings.Fields(c.name)
		if len(tokens) <= bestLen || len(tokens) > len(args) {
			continue
		}
		match := true
		for i, tok := range tokens {
			if args[i] != tok {
				match = false
				break
			}
		}
		if match {
			best, bestLen = c, len(tokens)
		}
	}
	if bestLen < 0 {
		return command{}, nil, false
	}
	return best, args[bestLen:], true
}

func main() {
	args := os.Args[1:]
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" {
		printHelp(os.Stdout)
		return
	}
	cmd, rest, ok := matchCommand(args)
	if !ok {
		printHelp(os.Stderr)
		os.Exit(2)
	}
	switch cmd.name {
	case "serve":
		if len(rest) != 0 {
			printHelp(os.Stderr)
			os.Exit(2)
		}
		runServe()
		return
	case "worker exec":
		if len(rest) != 1 {
			printHelp(os.Stderr)
			os.Exit(2)
		}
		os.Exit(runPayload(rest[0]))
	case "config validate":
		os.Exit(runConfigValidate(rest))
	default:
		os.Exit(runClient(args, cmd.local))
	}
}

func runServe() {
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
// where the caller is its own user and sends no token. A local command (one
// that writes) is always local: a remote URL selects reads only.
func runClient(args []string, local bool) int {
	env := cli.Env{Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr, Usage: helpText()}
	if base := os.Getenv("FARO_URL"); base != "" && !local {
		env.Base, env.Token = base, os.Getenv("FARO_TOKEN")
	} else {
		paths, err := localPaths()
		if err != nil {
			_, _ = fmt.Fprintf(os.Stderr, "faro: %v\n", err)
			return 1
		}
		socket := paths.socket
		env.RunRoot, env.TranscriptsDir = paths.runRoot, paths.transcripts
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

func localPaths() (serverPaths, error) {
	path, err := configPath()
	if err != nil {
		return serverPaths{}, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return serverPaths{}, fmt.Errorf("read %s: %w", path, err)
	}
	return readServerPaths(path, data)
}
