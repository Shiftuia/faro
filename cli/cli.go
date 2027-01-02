// Package cli is the client of the /v1 API: one request per command, with the
// server's document printed unchanged (work-type list prints one line per type). Every command reads except task create,
// which posts the task spec from standard input. It speaks HTTP only, apart from reading a
// transcript off this host, and imports no server package, so a client build never carries the
// engine or the store.
package cli

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
)

// Exit statuses of Run.
const (
	statusOK      = 0
	statusFailure = 1
	statusUsage   = 2
)

// Env is what a run needs from its surroundings.
type Env struct {
	Stdin          io.Reader
	Stdout, Stderr io.Writer
	// Base is the server's URL without a path; Token is the bearer token.
	Base, Token string
	// RunRoot and TranscriptsDir are the daemon's server.run_root and server.transcripts_dir, where
	// `transcript show` reads on this host.
	RunRoot, TranscriptsDir string
	// Transport carries the request; nil means the default transport.
	Transport http.RoundTripper
	// Usage is printed, after a diagnostic, on a usage error: the caller's own
	// command table rendered the same way as its top-level help, so a client
	// syntax error never drifts from what the binary otherwise advertises.
	Usage string
}

// request is one call and the schema its answer must decode as. A request with
// post set takes a 200 or 201 answer and sends, in order of precedence: body
// if set, else the named file if set, else standard input.
type request struct {
	path   string
	query  url.Values
	schema string
	post   bool
	file   string
	body   []byte
	// render, when set, prints the answer through it instead of as the document.
	render func([]byte) ([]byte, error)
	// perItem checks the answer's items one by one: an item the contract refuses is reported on standard error and
	// left out of the printed page, so one event does not stop a reader of a stream.
	perItem bool
	// taskSeq, when set, is a task seq resolved to the task's id, sent as the task query parameter.
	taskSeq string
}

// errUsage marks a command line that is refused before anything is sent.
type errUsage struct{ msg string }

func (e errUsage) Error() string { return e.msg }

func usageErr(format string, args ...any) error { return errUsage{fmt.Sprintf(format, args...)} }

// Run executes one command line and returns the process exit status: 0 when the
// server's document was printed, 1 for a server or transport failure, 2 for a
// usage error, which sends nothing.
func Run(ctx context.Context, args []string, env Env) int {
	if len(args) > 0 && args[0] == "maintenance" {
		return runMaintenance(ctx, args[1:], env)
	}
	if len(args) > 0 && args[0] == "transcript" {
		return runTranscript(ctx, args[1:], env)
	}
	if status, handled := runBacklog(ctx, args, env); handled {
		return status
	}
	req, err := parse(args)
	if err != nil {
		var u errUsage
		if errors.As(err, &u) {
			_, _ = fmt.Fprintf(env.Stderr, "faro: %s\n%s", u.msg, env.Usage)
			return statusUsage
		}
		_, _ = fmt.Fprintf(env.Stderr, "faro: %v\n", err)
		return statusFailure
	}
	if req.taskSeq != "" {
		id, err := resolveTaskSeq(ctx, req.taskSeq, env)
		if err != nil {
			_, _ = fmt.Fprintf(env.Stderr, "faro: task %s: %v\n", req.taskSeq, err)
			return statusFailure
		}
		req.query.Set("task", id)
	}
	body, err := fetch(ctx, req, env)
	if err != nil {
		_, _ = fmt.Fprintf(env.Stderr, "faro: %v\n", err)
		return statusFailure
	}
	if req.render != nil {
		if body, err = req.render(body); err != nil {
			_, _ = fmt.Fprintf(env.Stderr, "faro: %v\n", err)
			return statusFailure
		}
	}
	if _, err := env.Stdout.Write(body); err != nil {
		_, _ = fmt.Fprintf(env.Stderr, "faro: write output: %v\n", err)
		return statusFailure
	}
	return statusOK
}

// workTypeLines renders a decoded work_type_list answer as one line per type:
// name, version, status, the stages in graph order joined by arrows, then each
// bounded edge as a loop mark with its bound.
func workTypeLines(body []byte) ([]byte, error) {
	var list contract.WorkTypeList
	if err := json.Unmarshal(body, &list); err != nil {
		return nil, fmt.Errorf("the answer is not a faro document: %w", err)
	}
	var out strings.Builder
	for _, it := range list.Items {
		names := make([]string, len(it.Stages))
		for i, s := range it.Stages {
			names[i] = string(s.ID)
		}
		fmt.Fprintf(&out, "%s v%d %s: %s", it.Name, it.Version, it.Status, strings.Join(names, " → "))
		for _, e := range it.Edges {
			if e.MaxTraversals != nil && e.To.Stage != nil {
				fmt.Fprintf(&out, " ↺ %s→%s ×%d", e.From, *e.To.Stage, *e.MaxTraversals)
			}
		}
		out.WriteByte('\n')
	}
	return []byte(out.String()), nil
}

const (
	schemaError       = "faro/api-write.v1#/$defs/error"
	schemaIntake      = "faro/api-write.v1#/$defs/intake_response"
	schemaAccepted    = "faro/api-write.v1#/$defs/accepted"
	schemaGate        = "faro.gate-answer.v1"
	readSchema        = "faro/api-read.v1#/$defs/"
	schemaMaintenance = readSchema + "maintenance_command"
)

// defaultMaintenanceWaitS is --wait-s's default: the longest a timer unit
// should ever wait for one backup or GC.
const defaultMaintenanceWaitS = 3600

// maintenancePollInterval bounds how late the CLI sees a command that
// finished while it waited.
const maintenancePollInterval = time.Second

func parse(args []string) (request, error) {
	if len(args) == 0 {
		return request{}, usageErr("a command is required")
	}
	rest := args[1:]
	switch args[0] {
	case "task":
		return parseTask(rest)
	case "gate":
		return parseGate(rest)
	case "stage-run":
		if len(rest) == 0 || rest[0] != "show" {
			return request{}, usageErr("stage-run takes the subcommand show")
		}
		id, err := oneArgument(rest[1:], "stage-run show")
		return request{path: "/v1/stage-runs/" + url.PathEscape(id), schema: "faro/stage-run.v1"}, err
	case "work-type":
		if len(rest) != 1 || rest[0] != "list" {
			return request{}, usageErr("work-type takes the subcommand list")
		}
		return request{path: "/v1/work-types", schema: readSchema + "work_type_list", render: workTypeLines}, nil
	case "mcp":
		if len(rest) != 1 || rest[0] != "list" {
			return request{}, usageErr("mcp takes the subcommand list")
		}
		return request{path: "/v1/mcp", schema: readSchema + "mcp_list"}, nil
	case "queue":
		if len(rest) != 0 {
			return request{}, usageErr("queue takes no argument")
		}
		return request{path: "/v1/queue", schema: readSchema + "queue"}, nil
	case "nodes":
		if len(rest) != 0 {
			return request{}, usageErr("nodes takes no argument")
		}
		return request{path: "/v1/nodes", schema: readSchema + "nodes"}, nil
	case "halt":
		return parsePauseLevel("halt", haltOnLevel, rest)
	case "drain":
		return parsePauseLevel("drain", drainOnLevel, rest)
	case "quota":
		if len(rest) != 0 {
			return request{}, usageErr("quota takes no argument")
		}
		return request{path: "/v1/quota", schema: readSchema + "quota"}, nil
	case "account":
		if len(rest) > 0 && rest[0] == "signed-in" {
			return parseSignedIn(rest[1:])
		}
		return parseOffSwitch(rest, "account", contract.SwitchKindAccountOff)
	case "cli":
		return parseOffSwitch(rest, "cli", contract.SwitchKindCLIOff)
	case "switch":
		if len(rest) != 1 || rest[0] != "list" {
			return request{}, usageErr("switch takes the subcommand list")
		}
		return request{path: "/v1/switches", schema: readSchema + "switch_list"}, nil
	case "events":
		return parseEvents(rest)
	case "insights":
		return parseInsights(rest)
	case "health":
		if len(rest) != 0 {
			return request{}, usageErr("health takes no argument")
		}
		return request{path: "/v1/health", schema: readSchema + "health"}, nil
	default:
		return request{}, usageErr("unknown command %q", args[0])
	}
}

func oneArgument(args []string, command string) (string, error) {
	if len(args) != 1 || args[0] == "" || strings.HasPrefix(args[0], "-") {
		return "", usageErr("%s takes one id", command)
	}
	return args[0], nil
}

func parseTask(args []string) (request, error) {
	if len(args) == 0 {
		return request{}, usageErr("task takes the subcommand list, show, create, submit, release, resume, cancel, label, priority or archive")
	}
	switch args[0] {
	case "create":
		if len(args) != 1 {
			return request{}, usageErr("task create takes no argument")
		}
		return request{path: "/v1/tasks", schema: schemaIntake, post: true}, nil
	case "submit":
		if len(args) != 2 || args[1] == "" {
			return request{}, usageErr("task submit takes one spec path or -")
		}
		req := request{path: "/v1/tasks", schema: schemaIntake, post: true}
		if args[1] != "-" {
			req.file = args[1]
		}
		return req, nil
	case "show":
		if len(args) != 2 {
			return request{}, usageErr("task show takes one task id or #seq")
		}
		id, err := taskRef(args[1])
		return request{path: "/v1/tasks/" + url.PathEscape(id), schema: readSchema + "task_detail"}, err
	case "list":
		return parseTaskList(args[1:])
	case "resume":
		return parseResume(args[1:])
	default:
		return request{}, usageErr("task takes the subcommand list, show, create, submit, release, resume, cancel, label, priority or archive")
	}
}

// parseResume is `task resume <id|#seq> [--from-stage S] [--note TEXT]`: the one ended task to continue from its
// last recorded output, entering at the stage named or the work type's entry.
func parseResume(args []string) (request, error) {
	if len(args) == 0 {
		return request{}, usageErr("task resume takes one task id or #seq")
	}
	ref, err := taskRef(args[0])
	if err != nil {
		return request{}, err
	}
	flags, err := parseFlags(args[1:], "from-stage", "note")
	if err != nil {
		return request{}, err
	}
	key, err := randomIdempotencyKey()
	if err != nil {
		return request{}, err
	}
	body := map[string]any{"schema": "faro.task-resume.v1", "idempotency_key": key}
	for flag, member := range map[string]string{"from-stage": "from_stage", "note": "note"} {
		if value, given := flags[flag]; given {
			if value == "" {
				return request{}, usageErr("--%s is empty", flag)
			}
			body[member] = value
		}
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return request{}, fmt.Errorf("build resume request: %w", err)
	}
	return request{path: "/v1/tasks/" + url.PathEscape(ref) + "/resume", schema: schemaIntake, post: true, body: raw}, nil
}

// The pause levels the owner sets: the drain admits nothing and lets running runs end, the halt also stops them.
const (
	drainOnLevel = 1
	haltOnLevel  = 2
)

// parsePauseLevel is `NOUN on --reason TEXT` and `NOUN off [--reason TEXT]`: the pause switch at onLevel or
// back at 0.
func parsePauseLevel(noun string, onLevel int, args []string) (request, error) {
	if len(args) == 0 || (args[0] != "on" && args[0] != "off") {
		return request{}, usageErr("%s takes on or off", noun)
	}
	level := 0
	if args[0] == "on" {
		level = onLevel
	}
	return switchRequest(args[1:], noun+" "+args[0], contract.SwitchKindPause, "", level)
}

// parseOffSwitch is `account off ID --reason TEXT`, `cli off ID [--reason TEXT]` and `account|cli on ID [--reason TEXT]`.
func parseOffSwitch(args []string, noun string, kind contract.SwitchKind) (request, error) {
	if len(args) < 2 || (args[0] != "on" && args[0] != "off") || args[1] == "" || strings.HasPrefix(args[1], "-") {
		return request{}, usageErr("%s takes on or off and an id", noun)
	}
	value := 0
	if args[0] == "off" {
		value = 1
	}
	return switchRequest(args[2:], noun+" "+args[0], kind, args[1], value)
}

// parseSignedIn is `account signed-in ID`: the owner's word that the account's login works again.
func parseSignedIn(args []string) (request, error) {
	id, err := oneArgument(args, "account signed-in")
	if err != nil {
		return request{}, err
	}
	key, err := randomIdempotencyKey()
	if err != nil {
		return request{}, err
	}
	raw, err := json.Marshal(map[string]any{"schema": "faro.account-signed-in.v1", "idempotency_key": key})
	if err != nil {
		return request{}, fmt.Errorf("build signed-in request: %w", err)
	}
	return request{path: "/v1/quota/" + url.PathEscape(id) + "/signed-in", schema: schemaAccepted, post: true, body: raw}, nil
}

// switchRequest posts one switch.set. Turning something on or off the stop needs no explanation, so only
// the switching-off direction demands --reason, except a cli, which an owner switches off at once; the
// rest record a default.
func switchRequest(args []string, command string, kind contract.SwitchKind, subject string, value int) (request, error) {
	flags, err := parseFlags(args, "reason")
	if err != nil {
		return request{}, err
	}
	reason, ok := flags["reason"]
	switch {
	case ok && reason == "":
		return request{}, usageErr("%s: --reason is empty", command)
	case !ok && value != 0 && kind != contract.SwitchKindCLIOff:
		return request{}, usageErr("%s needs --reason", command)
	case !ok:
		reason = command + " from the faro CLI"
	}
	key, err := randomIdempotencyKey()
	if err != nil {
		return request{}, err
	}
	body := map[string]any{"schema": "faro.switch-set.v1", "kind": kind, "value": value, "reason": reason,
		"expires_at": nil, "idempotency_key": key}
	if subject != "" {
		body["subject"] = subject
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return request{}, fmt.Errorf("build switch request: %w", err)
	}
	return request{path: "/v1/switches", schema: schemaAccepted, post: true, body: raw}, nil
}

// parseGate builds the body of a gate answer from the command line: the
// idempotency key is generated here since the CLI, unlike the pure core,
// already does its own IO and carries no fencing seq of its own (INV-1 does
// not apply to this package).
func parseGate(args []string) (request, error) {
	if len(args) == 0 || args[0] != "answer" {
		return request{}, usageErr("gate takes the subcommand answer")
	}
	args = args[1:]
	if len(args) < 2 || args[0] == "" || args[1] == "" {
		return request{}, usageErr("gate answer takes a gate id and an option")
	}
	id, option := args[0], args[1]
	flags, err := parseFlags(args[2:], "reason", "extend-budget-s")
	if err != nil {
		return request{}, err
	}
	key, err := randomIdempotencyKey()
	if err != nil {
		return request{}, err
	}
	answer := map[string]any{"schema": schemaGate, "option": option, "idempotency_key": key}
	if reason, ok := flags["reason"]; ok {
		answer["reason"] = reason
	}
	seconds, hasSeconds := flags["extend-budget-s"]
	// The gate kind table owns which option takes seconds; the server judges the range.
	switch needs := optionNeedsExtendBudgetS(option); {
	case needs && !hasSeconds:
		return request{}, usageErr("%s needs --extend-budget-s <seconds>", option)
	case !needs && hasSeconds:
		return request{}, usageErr("--extend-budget-s applies only to an option that extends the budget, not %s", option)
	case hasSeconds:
		n, perr := strconv.ParseUint(seconds, 10, 63)
		if perr != nil {
			return request{}, usageErr("--extend-budget-s is a non-negative integer")
		}
		answer["extend_budget_s"] = n
	}
	body, err := json.Marshal(answer)
	if err != nil {
		return request{}, fmt.Errorf("build gate answer: %w", err)
	}
	return request{path: "/v1/gates/" + url.PathEscape(id) + "/answer", schema: schemaAccepted, post: true, body: body}, nil
}

func optionNeedsExtendBudgetS(option string) bool {
	spec, ok := contract.GateKindTable(contract.GateKindFailure)
	if !ok {
		return false
	}
	for _, fo := range spec.FixedOptions {
		if string(fo.ID) == option {
			return fo.NeedsExtendBudgetS
		}
	}
	return false
}

// randomIdempotencyKey is an opaque per-invocation key: repeating one CLI
// command is a distinct intent, not a retry the server should fold together.
func randomIdempotencyKey() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("generate idempotency key: %w", err)
	}
	return "cli:" + hex.EncodeToString(raw[:]), nil
}

func validTaskState(s string) bool {
	switch contract.TaskState(s) {
	case contract.TaskStateBacklog, contract.TaskStateQueued, contract.TaskStateRunning, contract.TaskStateBlocked,
		contract.TaskStateDone, contract.TaskStateCancelled:
		return true
	}
	return false
}

func parseEvents(args []string) (request, error) {
	flags, err := parseFlags(args, "since", "task", "notify-ref", "limit")
	if err != nil {
		return request{}, err
	}
	query := url.Values{}
	if err := numberFlag(flags, query, "since", "since"); err != nil {
		return request{}, err
	}
	if err := numberFlag(flags, query, "limit", "limit"); err != nil {
		return request{}, err
	}
	if ref, ok := flags["notify-ref"]; ok {
		if ref == "" {
			return request{}, usageErr("--notify-ref is not empty")
		}
		query.Set("notify_ref", ref)
	}
	req := request{path: "/v1/events", query: query, schema: readSchema + "events_page", perItem: true}
	if arg, ok := flags["task"]; ok {
		ref, err := taskRef(arg)
		switch {
		case err == nil && isUUID(ref):
			query.Set("task", ref)
		case err == nil && allDigits(ref):
			req.taskSeq = ref
		default:
			return request{}, usageErr("--task is not a task id or #seq")
		}
	}
	return req, nil
}

// resolveTaskSeq names by its id the task a seq means, read from the task's own detail: the events read filters by
// id alone. A seq no task has is the detail read's unknown_task.
func resolveTaskSeq(ctx context.Context, seq string, env Env) (string, error) {
	body, err := fetch(ctx, request{path: "/v1/tasks/" + url.PathEscape(seq), schema: readSchema + "task_detail"}, env)
	if err != nil {
		return "", err
	}
	var detail contract.TaskDetail
	if err := json.Unmarshal(body, &detail); err != nil {
		return "", fmt.Errorf("the answer is not a faro document: %w", err)
	}
	return string(detail.Task.ID), nil
}

func parseInsights(args []string) (request, error) {
	if len(args) == 0 {
		return request{}, usageErr("insights takes usage, time, failure_rate or models")
	}
	switch contract.InsightName(args[0]) {
	case contract.InsightNameUsage, contract.InsightNameTime, contract.InsightNameFailureRate, contract.InsightNameModels:
	default:
		return request{}, usageErr("unknown insight %q", args[0])
	}
	allowed := []string{"from", "to"}
	usage := contract.InsightName(args[0]) == contract.InsightNameUsage
	if usage {
		allowed = append(allowed, "group-by")
	}
	flags, err := parseFlags(args[1:], allowed...)
	if err != nil {
		return request{}, err
	}
	query := url.Values{}
	if by, ok := flags["group-by"]; ok {
		query.Set("group_by", by)
	}
	for _, name := range []string{"from", "to"} {
		value, ok := flags[name]
		if !ok || !isTimestamp(value) {
			return request{}, usageErr("--%s is an RFC 3339 UTC timestamp", name)
		}
		query.Set(name, value)
	}
	req := request{path: "/v1/insights/" + args[0], query: query, schema: readSchema + "insight"}
	if contract.InsightName(args[0]) == contract.InsightNameModels {
		req.render = modelLines
	}
	return req, nil
}

// modelLines renders a decoded models insight as one line per model x stage x tier row. The contract
// keeps the counts; the ratios are printed here, as whole percent and as rounds per landed run.
func modelLines(body []byte) ([]byte, error) {
	var doc contract.Insight
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, fmt.Errorf("the answer is not a faro document: %w", err)
	}
	ratio := func(num, den *int, format func(n, d int) string) string {
		if num == nil || den == nil || *den == 0 {
			return "-"
		}
		return format(*num, *den)
	}
	var out strings.Builder
	for _, r := range doc.Rows {
		if r.Model == nil || r.Stage == nil || r.Tier == nil {
			continue
		}
		fmt.Fprintf(&out, "%s %s %s runs=%d", *r.Model, *r.Stage, *r.Tier, r.Runs)
		fmt.Fprintf(&out, " first_pass=%s", ratio(r.FirstPass, r.FirstAttempts, func(n, d int) string {
			return fmt.Sprintf("%d/%d (%d%%)", n, d, n*100/d)
		}))
		fmt.Fprintf(&out, " rounds_to_land=%s", ratio(r.RoundsToLand, r.Landed, func(n, d int) string {
			return fmt.Sprintf("%d/%d (%.2f)", n, d, float64(n)/float64(d))
		}))
		if u := r.Usage; u != nil {
			fmt.Fprintf(&out, " in=%d out=%d cache_read=%d cache_write=%d", u.InputTokens, u.OutputTokens, u.CacheReadTokens, u.CacheWriteTokens)
			if u.CostUSD != nil {
				fmt.Fprintf(&out, " cost_usd=%s", *u.CostUSD)
			}
		}
		if r.RunningSP50 != nil && r.RunningSP90 != nil {
			fmt.Fprintf(&out, " wall_s_p50=%d wall_s_p90=%d", *r.RunningSP50, *r.RunningSP90)
		}
		out.WriteByte('\n')
	}
	return []byte(out.String()), nil
}

// parseFlags reads "--name value" pairs, each allowed once and only by name.
func parseFlags(args []string, allowed ...string) (map[string]string, error) {
	out, _, err := parseRepeatedFlags(args, nil, allowed...)
	return out, err
}

// parseRepeatedFlags is parseFlags that also takes the flags named in repeatable, each any number of times; their
// values come apart, in the order given.
func parseRepeatedFlags(args, repeatable []string, allowed ...string) (map[string]string, url.Values, error) {
	out, repeated := map[string]string{}, url.Values{}
	for i := 0; i < len(args); i += 2 {
		name, ok := strings.CutPrefix(args[i], "--")
		if !ok || (!contains(allowed, name) && !contains(repeatable, name)) {
			return nil, nil, usageErr("unknown argument %q", args[i])
		}
		if i+1 >= len(args) {
			return nil, nil, usageErr("--%s needs a value", name)
		}
		if contains(repeatable, name) {
			repeated.Add(name, args[i+1])
			continue
		}
		if _, dup := out[name]; dup {
			return nil, nil, usageErr("--%s is repeated", name)
		}
		out[name] = args[i+1]
	}
	return out, repeated, nil
}

func contains(list []string, s string) bool {
	for _, item := range list {
		if item == s {
			return true
		}
	}
	return false
}

// numberFlag copies a non-negative integer flag into the query. The server
// judges its range.
func numberFlag(flags map[string]string, query url.Values, flag, param string) error {
	value, ok := flags[flag]
	if !ok {
		return nil
	}
	if _, err := strconv.ParseUint(value, 10, 63); err != nil {
		return usageErr("--%s is a non-negative integer", flag)
	}
	query.Set(param, value)
	return nil
}

func isUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i := range len(s) {
		switch i {
		case 8, 13, 18, 23:
			if s[i] != '-' {
				return false
			}
		default:
			if (s[i] < '0' || s[i] > '9') && (s[i] < 'a' || s[i] > 'f') {
				return false
			}
		}
	}
	return true
}

// isTimestamp is RFC 3339 in UTC with uppercase T and Z and up to nine fraction digits.
func isTimestamp(s string) bool {
	if len(s) < 20 || len(s) > 30 || s[4] != '-' || s[7] != '-' || s[10] != 'T' || s[13] != ':' || s[16] != ':' ||
		s[len(s)-1] != 'Z' {
		return false
	}
	digits := []int{0, 1, 2, 3, 5, 6, 8, 9, 11, 12, 14, 15, 17, 18}
	for i := 20; i < len(s)-1; i++ {
		digits = append(digits, i)
	}
	if len(s) > 20 && (s[19] != '.' || len(s) == 21) {
		return false
	}
	for _, i := range digits {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// fetch sends the request and returns the body of a successful answer that
// decodes as the command's schema. An error answer becomes its typed code.
func fetch(ctx context.Context, req request, env Env) ([]byte, error) {
	target := strings.TrimRight(env.Base, "/") + req.path
	if len(req.query) > 0 {
		// A colon and a comma are legal in a query and keep a timestamp and a group_by list readable in logs.
		target += "?" + strings.NewReplacer("%3A", ":", "%2C", ",").Replace(req.query.Encode())
	}
	method, payload := http.MethodGet, io.Reader(nil)
	if req.post {
		method = http.MethodPost
		spec := req.body
		if spec == nil {
			var err error
			if req.file != "" {
				spec, err = readSpecFile(req.file)
			} else {
				spec, err = readSpec(env.Stdin)
			}
			if err != nil {
				return nil, err
			}
		}
		payload = bytes.NewReader(spec)
	}
	httpReq, err := http.NewRequestWithContext(ctx, method, target, payload)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	if req.post {
		httpReq.Header.Set("Content-Type", "application/json")
	}
	if env.Token != "" {
		httpReq.Header.Set("Authorization", "Bearer "+env.Token)
	}
	httpReq.Header.Set("Accept", "application/json")
	// A command is one GET to the configured server: a redirect is its answer, not
	// somewhere else to go with the token.
	client := &http.Client{
		Transport:     env.Transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := client.Do(httpReq)
	if err != nil {
		// The URL error text can carry the request; report the cause only.
		var uerr *url.Error
		if errors.As(err, &uerr) {
			err = uerr.Err
		}
		return nil, fmt.Errorf("request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	// One byte past the budget, so an oversized answer is refused and never cut.
	body, err := io.ReadAll(io.LimitReader(resp.Body, decode.MaxReadAnswerBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read answer: %w", err)
	}
	if resp.StatusCode != http.StatusOK && (!req.post || resp.StatusCode != http.StatusCreated) {
		return nil, serverError(resp.StatusCode, body)
	}
	if req.perItem {
		page, refused, err := decode.DecodeEventsPage(body)
		if err != nil {
			return nil, fmt.Errorf("the answer is not a faro document: %w", err)
		}
		for _, r := range refused {
			_, _ = fmt.Fprintf(env.Stderr, "faro: %v\n", r)
		}
		return page, nil
	}
	decoded := decode.DecodeReadAnswer
	if req.post {
		decoded = func(schema string, data []byte) (any, error) { return decode.Decode(schema, data) }
	}
	if _, err := decoded(req.schema, body); err != nil {
		return nil, fmt.Errorf("the answer is not a faro document: %w", err)
	}
	return body, nil
}

// readSpec reads the task spec from standard input, refusing one over the
// message budget instead of cutting it.
func readSpec(in io.Reader) ([]byte, error) {
	if in == nil {
		return nil, errors.New("no standard input")
	}
	spec, err := io.ReadAll(io.LimitReader(in, decode.DefaultMaxMessageBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read standard input: %w", err)
	}
	if len(spec) > decode.DefaultMaxMessageBytes {
		return nil, errors.New("the task spec exceeds the message budget")
	}
	return spec, nil
}

// readSpecFile reads the task spec from the named file, refusing one over the
// message budget instead of cutting it.
func readSpecFile(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	defer func() { _ = f.Close() }()
	spec, err := io.ReadAll(io.LimitReader(f, decode.DefaultMaxMessageBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	if len(spec) > decode.DefaultMaxMessageBytes {
		return nil, fmt.Errorf("%s exceeds the message budget", path)
	}
	return spec, nil
}

// runMaintenance posts the operator's trigger over the Unix socket, then
// polls the command it names about once a second until it ends or N seconds
// pass, printing the final document and exiting 0 only when it is done.
func runMaintenance(ctx context.Context, args []string, env Env) int {
	kind, waitS, err := parseMaintenance(args)
	if err != nil {
		var u errUsage
		if errors.As(err, &u) {
			_, _ = fmt.Fprintf(env.Stderr, "faro: %s\n%s", u.msg, env.Usage)
			return statusUsage
		}
		_, _ = fmt.Fprintf(env.Stderr, "faro: %v\n", err)
		return statusFailure
	}
	body := []byte(`{"schema":"faro.api.v1.maintenance_request","kind":"` + kind + `"}`)
	raw, err := fetch(ctx, request{path: "/v1/maintenance", schema: schemaMaintenance, post: true, body: body}, env)
	if err != nil {
		_, _ = fmt.Fprintf(env.Stderr, "faro: %v\n", err)
		return statusFailure
	}
	doc, err := decodeMaintenanceCommand(raw)
	if err != nil {
		_, _ = fmt.Fprintf(env.Stderr, "faro: %v\n", err)
		return statusFailure
	}
	deadline := time.Now().Add(time.Duration(waitS) * time.Second)
	ticker := time.NewTicker(maintenancePollInterval)
	defer ticker.Stop()
	for maintenanceOpen(doc.State) {
		if !time.Now().Before(deadline) {
			_, _ = fmt.Fprintf(env.Stderr, "faro: maintenance %s did not finish within %ds: %s is %s\n",
				kind, waitS, doc.CommandID, doc.State)
			return statusFailure
		}
		select {
		case <-ctx.Done():
			_, _ = fmt.Fprintf(env.Stderr, "faro: %v\n", ctx.Err())
			return statusFailure
		case <-ticker.C:
		}
		path := "/v1/maintenance/" + url.PathEscape(string(doc.CommandID))
		if raw, err = fetch(ctx, request{path: path, schema: schemaMaintenance}, env); err != nil {
			_, _ = fmt.Fprintf(env.Stderr, "faro: %v\n", err)
			return statusFailure
		}
		if doc, err = decodeMaintenanceCommand(raw); err != nil {
			_, _ = fmt.Fprintf(env.Stderr, "faro: %v\n", err)
			return statusFailure
		}
	}
	if _, err := env.Stdout.Write(raw); err != nil {
		_, _ = fmt.Fprintf(env.Stderr, "faro: write output: %v\n", err)
		return statusFailure
	}
	if doc.State == contract.MaintenanceCommandStateDone {
		return statusOK
	}
	var code, detail string
	if doc.Finished != nil && doc.Finished.Error != nil {
		code = string(doc.Finished.Error.Code)
		if doc.Finished.Error.Detail != nil {
			detail = string(*doc.Finished.Error.Detail)
		}
	}
	_, _ = fmt.Fprintf(env.Stderr, "faro: maintenance %s failed: %s: %s\n", kind, code, detail)
	return statusFailure
}

// parseMaintenance reads the kind and the --wait-s flag of one maintenance
// command line: gc, backup, migrate-transcripts or normalize-transcripts, and a positive integer wait, 3600 by default.
func parseMaintenance(args []string) (kind string, waitS int, err error) {
	if len(args) == 0 || !slices.Contains([]string{"gc", "backup", "migrate-transcripts", "normalize-transcripts"}, args[0]) {
		return "", 0, usageErr("maintenance takes the subcommand gc, backup, migrate-transcripts or normalize-transcripts")
	}
	// The subcommand is spelled with a hyphen; the kind is its enum value.
	kind = strings.ReplaceAll(args[0], "-", "_")
	flags, err := parseFlags(args[1:], "wait-s")
	if err != nil {
		return "", 0, err
	}
	waitS = defaultMaintenanceWaitS
	if value, ok := flags["wait-s"]; ok {
		n, convErr := strconv.ParseUint(value, 10, 31)
		if convErr != nil || n == 0 {
			return "", 0, usageErr("--wait-s is a positive integer")
		}
		waitS = int(n)
	}
	return kind, waitS, nil
}

// maintenanceOpen reports a command still pending or dispatched.
func maintenanceOpen(s contract.MaintenanceCommandState) bool {
	return s == contract.MaintenanceCommandStatePending || s == contract.MaintenanceCommandStateDispatched
}

// decodeMaintenanceCommand reads the fields the wait loop needs from a
// maintenance_command document fetch already validated against its schema.
func decodeMaintenanceCommand(raw []byte) (contract.MaintenanceCommand, error) {
	var doc contract.MaintenanceCommand
	if err := json.Unmarshal(raw, &doc); err != nil {
		return contract.MaintenanceCommand{}, fmt.Errorf("decode maintenance command: %w", err)
	}
	return doc, nil
}

func serverError(status int, body []byte) error {
	v, err := decode.Decode(schemaError, body)
	if err != nil {
		return fmt.Errorf("server answered %d with no faro error", status)
	}
	doc, ok := v.(*contract.Error)
	if !ok {
		return fmt.Errorf("server answered %d with no faro error", status)
	}
	return fmt.Errorf("server answered %d: %s: %s", status, doc.Code, doc.Message)
}
