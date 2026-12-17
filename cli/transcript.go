package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/transcripts"
)

// pageMessages is how many messages one page of a normalized transcript prints.
const pageMessages = 50

// toolPartRunes is how many runes of a tool call or a tool result a page prints.
const toolPartRunes = 200

// transcriptShow is the parsed `transcript show` command line.
type transcriptShow struct {
	id           string
	page, inv    int
	json, native bool
}

// runTranscript is `faro transcript show <stage-run> [--page N] [--json] [--native [--inv N]]`: a stage
// run's normalized transcript, a page of its messages or the whole document, or with --native the
// CLI's own bytes (the run's transcript, or invocation N's stdout). It reads on this host, from the
// transcript store or from the raw file of a run that ended before it. Bytes that fail their
// recorded digest are never printed.
func runTranscript(ctx context.Context, args []string, env Env) int {
	cmd, err := parseTranscript(args)
	if err != nil {
		var u errUsage
		if errors.As(err, &u) {
			_, _ = fmt.Fprintf(env.Stderr, "faro: %s\n%s", u.msg, env.Usage)
			return statusUsage
		}
		_, _ = fmt.Fprintf(env.Stderr, "faro: %v\n", err)
		return statusFailure
	}
	raw, err := fetch(ctx, request{path: "/v1/stage-runs/" + url.PathEscape(cmd.id), schema: "faro/stage-run.v1"}, env)
	if err != nil {
		_, _ = fmt.Fprintf(env.Stderr, "faro: %v\n", err)
		return statusFailure
	}
	var run contract.StageRunRecord
	if err := json.Unmarshal(raw, &run); err != nil {
		_, _ = fmt.Fprintf(env.Stderr, "faro: decode stage run: %v\n", err)
		return statusFailure
	}
	out, err := cmd.read(run, env)
	if err != nil {
		_, _ = fmt.Fprintf(env.Stderr, "faro: %v\n", err)
		return statusFailure
	}
	if _, err := env.Stdout.Write(out); err != nil {
		_, _ = fmt.Fprintf(env.Stderr, "faro: write output: %v\n", err)
		return statusFailure
	}
	return statusOK
}

// parseTranscript reads `transcript show <id> [--page N] [--json] [--native [--inv N]]`.
func parseTranscript(args []string) (transcriptShow, error) {
	if len(args) == 0 || args[0] != "show" {
		return transcriptShow{}, usageErr("transcript takes the subcommand show")
	}
	if len(args) < 2 || args[1] == "" || strings.HasPrefix(args[1], "-") {
		return transcriptShow{}, usageErr("transcript show takes one id")
	}
	cmd := transcriptShow{id: args[1], page: 1}
	var paged bool
	for rest := args[2:]; len(rest) > 0; rest = rest[1:] {
		switch rest[0] {
		case "--json":
			cmd.json = true
		case "--native":
			cmd.native = true
		case "--page", "--inv":
			if len(rest) < 2 {
				return transcriptShow{}, usageErr("%s needs a value", rest[0])
			}
			n, err := strconv.Atoi(rest[1])
			if err != nil || n < 1 {
				return transcriptShow{}, usageErr("%s is a positive integer", rest[0])
			}
			if rest[0] == "--page" {
				cmd.page, paged = n, true
			} else {
				cmd.inv = n
			}
			rest = rest[1:]
		default:
			return transcriptShow{}, usageErr("unknown argument %q", rest[0])
		}
	}
	switch {
	case cmd.json && cmd.native:
		return transcriptShow{}, usageErr("--json and --native are exclusive")
	case cmd.inv > 0 && !cmd.native:
		return transcriptShow{}, usageErr("--inv needs --native")
	case paged && (cmd.json || cmd.native):
		return transcriptShow{}, usageErr("--page pages the normalized transcript alone")
	}
	return cmd, nil
}

func (c transcriptShow) read(run contract.StageRunRecord, env Env) ([]byte, error) {
	store := transcripts.New(env.TranscriptsDir)
	if c.native {
		return readNative(store, run, c.inv, env)
	}
	ref := run.NormalizedTranscript
	if ref == nil {
		return nil, fmt.Errorf("not_found: stage run %s has no normalized transcript; --native reads the CLI's own", run.ID)
	}
	doc, err := store.ReadKept(string(store.Path(ref.SHA256)), ref.SHA256, ref.Bytes)
	if err != nil {
		return nil, fmt.Errorf("read normalized transcript %s: %w", ref.SHA256, err)
	}
	if c.json {
		return append(doc, '\n'), nil
	}
	var parsed contract.TranscriptV1JSON
	if err := json.Unmarshal(doc, &parsed); err != nil {
		return nil, fmt.Errorf("decode normalized transcript %s: %w", ref.SHA256, err)
	}
	return renderPage(parsed, c.page)
}

// readNative returns the bytes run's native transcript (inv 0) or invocation inv's stdout
// recorded, where they are now. An invocation's stdout is in the store under the digest its record
// keeps, or still under its run dir.
func readNative(store *transcripts.Store, run contract.StageRunRecord, inv int, env Env) ([]byte, error) {
	if inv == 0 {
		if run.Transcript == nil {
			return nil, fmt.Errorf("not_found: stage run %s has no transcript", run.ID)
		}
		return readKept(store, string(run.Transcript.Path), run.Transcript.SHA256, run.Transcript.Bytes)
	}
	for _, i := range run.Invocations {
		if i.N != inv {
			continue
		}
		if !filepath.IsLocal(string(i.Stdout.Path)) {
			return nil, fmt.Errorf("stage run %s: invocation %d stdout is at %q", run.ID, inv, i.Stdout.Path)
		}
		return readKept(store, filepath.Join(env.RunRoot, string(i.Stdout.Path)), i.Stdout.SHA256, i.Stdout.Bytes)
	}
	return nil, fmt.Errorf("not_found: stage run %s has no invocation %d", run.ID, inv)
}

func readKept(store *transcripts.Store, path string, sha contract.SHA256, n int) ([]byte, error) {
	data, err := store.ReadKept(path, sha, n)
	if err != nil {
		return nil, fmt.Errorf("read transcript %s: %w", path, err)
	}
	return data, nil
}

// renderPage prints page (from 1) of the document's messages in order, one line each, "#i inv/turn
// role: parts", then the footer "page N/M". i counts the messages of the whole document; inv is the
// invocation's n and turn the turn's number within it.
func renderPage(doc contract.TranscriptV1JSON, page int) ([]byte, error) {
	type line struct {
		inv, turn int
		message   contract.TranscriptMessage
	}
	var lines []line
	for _, inv := range doc.Invocations {
		for t, turn := range inv.Stream.Turns {
			for _, m := range turn.Messages {
				lines = append(lines, line{inv.N, t + 1, m})
			}
		}
	}
	pages := max((len(lines)+pageMessages-1)/pageMessages, 1)
	if page > pages {
		return nil, fmt.Errorf("not_found: the transcript has %d pages", pages)
	}
	var out strings.Builder
	first := (page - 1) * pageMessages
	for i := first; i < min(first+pageMessages, len(lines)); i++ {
		l := lines[i]
		fmt.Fprintf(&out, "#%d %d/%d %s: %s\n", i+1, l.inv, l.turn, l.message.Role, renderParts(l.message.Parts))
	}
	fmt.Fprintf(&out, "page %d/%d\n", page, pages)
	return []byte(out.String()), nil
}

func renderParts(parts []contract.TranscriptPart) string {
	rendered := make([]string, 0, len(parts))
	for _, p := range parts {
		switch {
		case p.Text != nil:
			rendered = append(rendered, *p.Text)
		case p.ToolCall != nil:
			rendered = append(rendered, cutRunes("call "+p.ToolCall.Name+" "+p.ToolCall.InputJSON, toolPartRunes))
		case p.ToolResult != nil:
			label := "result "
			if p.ToolResult.IsError {
				label = "error "
			}
			rendered = append(rendered, cutRunes(label+p.ToolResult.Output, toolPartRunes))
		}
	}
	return strings.Join(rendered, " | ")
}

// cutRunes is s on one line, cut to n runes with an ellipsis when it is longer.
func cutRunes(s string, n int) string {
	s = strings.ReplaceAll(s, "\n", `\n`)
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}
