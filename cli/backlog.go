package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// listPageLimit is the page a view reads: the server's largest.
const listPageLimit = 500

// attentionHours is how far back `faro attention` looks for tasks that ended cancelled.
const attentionHours = 24

// fieldNames are the columns of a task line, in the default order of the first eight.
var (
	defaultFields = []string{"seq", "state", "work_type", "repo", "labels", "age", "title", "hint"}
	fieldNames    = append(slices.Clone(defaultFields), "id", "priority")
)

// taskListFlags are the flags that become the list read's query parameters of the same meaning.
var taskListFlags = [][2]string{
	{"state", "state"}, {"repo", "repo"}, {"work-type", "work_type"}, {"text", "text"},
	{"limit", "limit"}, {"before-seq", "before_seq"},
}

// labelFlags are the filter flags that repeat, each value one query parameter.
var labelFlags = [][2]string{{"label", "label"}, {"any-label", "any_label"}}

// parseTaskList reads `task list`: the filters as query parameters, then how the page prints.
func parseTaskList(args []string) (request, error) {
	flags, repeated, bools, err := parseFlagsWith(args, []string{"archived", "json"}, flagNames(labelFlags),
		flagNames(taskListFlags, "fields")...)
	if err != nil {
		return request{}, err
	}
	query, err := listQuery(flags, repeated)
	if err != nil {
		return request{}, err
	}
	if bools["archived"] {
		query.Set("archived", "true")
	}
	req := request{path: "/v1/tasks", query: query, schema: readSchema + "task_list"}
	if bools["json"] {
		if _, set := flags["fields"]; set {
			return request{}, usageErr("--fields and --json do not go together")
		}
		return req, nil
	}
	fields, err := fieldsOf(flags)
	if err != nil {
		return request{}, err
	}
	req.render = func(body []byte) ([]byte, error) { return taskLines(body, fields) }
	return req, nil
}

func flagNames(pairs [][2]string, extra ...string) []string {
	names := make([]string, 0, len(pairs)+len(extra))
	for _, p := range pairs {
		names = append(names, p[0])
	}
	return append(names, extra...)
}

// listQuery turns the filter flags in flags into query parameters.
func listQuery(flags map[string]string, repeated url.Values) (url.Values, error) {
	query := url.Values{}
	for _, p := range labelFlags {
		for _, value := range repeated[p[0]] {
			if value == "" {
				return nil, usageErr("--%s needs a value", p[0])
			}
			query.Add(p[1], value)
		}
	}
	for _, p := range taskListFlags {
		value, ok := flags[p[0]]
		if !ok {
			continue
		}
		switch p[0] {
		case "state":
			if !validTaskState(value) {
				return nil, usageErr("--state is not a task state")
			}
		case "limit", "before-seq":
			if err := numberFlag(flags, query, p[0], p[1]); err != nil {
				return nil, err
			}
			continue
		default:
			if value == "" {
				return nil, usageErr("--%s needs a value", p[0])
			}
		}
		query.Set(p[1], value)
	}
	return query, nil
}

// fieldsOf reads --fields: a comma-separated list of column names, the default columns without it.
func fieldsOf(flags map[string]string) ([]string, error) {
	text, ok := flags["fields"]
	if !ok {
		return defaultFields, nil
	}
	fields := strings.Split(text, ",")
	for _, f := range fields {
		if !slices.Contains(fieldNames, f) {
			return nil, usageErr("--fields names one of %s", strings.Join(fieldNames, ", "))
		}
	}
	return fields, nil
}

// parseFlagsWith is parseRepeatedFlags that also takes bare switches: a switch is on when present, once.
func parseFlagsWith(
	args, switches, repeatable []string, allowed ...string,
) (map[string]string, url.Values, map[string]bool, error) {
	valued, on := []string{}, map[string]bool{}
	for i := 0; i < len(args); i++ {
		name, isFlag := strings.CutPrefix(args[i], "--")
		if isFlag && slices.Contains(switches, name) {
			if on[name] {
				return nil, nil, nil, usageErr("--%s is repeated", name)
			}
			on[name] = true
			continue
		}
		valued = append(valued, args[i])
		if i+1 < len(args) {
			i++
			valued = append(valued, args[i])
		}
	}
	flags, repeated, err := parseRepeatedFlags(valued, repeatable, allowed...)
	return flags, repeated, on, err
}

// taskLines prints one line per task of a task_list answer: the chosen columns, tab-separated.
func taskLines(body []byte, fields []string) ([]byte, error) {
	var list contract.TaskList
	if err := json.Unmarshal(body, &list); err != nil {
		return nil, fmt.Errorf("the answer is not a faro document: %w", err)
	}
	return renderTasks(list.Items, list.ComputedAt, fields), nil
}

func renderTasks(items []contract.TaskSummary, now contract.Timestamp, fields []string) []byte {
	var out strings.Builder
	for _, t := range items {
		for i, f := range fields {
			if i > 0 {
				out.WriteByte('\t')
			}
			out.WriteString(field(t, f, now))
		}
		out.WriteByte('\n')
	}
	return []byte(out.String())
}

// field is one column of a task's line; a missing value is "-", and a tab or line break in a text reads as a space.
func field(t contract.TaskSummary, name string, now contract.Timestamp) string {
	switch name {
	case "id":
		return string(t.ID)
	case "seq":
		return strconv.Itoa(int(t.Seq))
	case "state":
		return string(t.State)
	case "work_type":
		return string(t.WorkType)
	case "repo":
		return orDash(t.PrimaryRepo)
	case "labels":
		if len(t.Labels) == 0 {
			return "-"
		}
		labels := make([]string, len(t.Labels))
		for i, l := range t.Labels {
			labels[i] = string(l)
		}
		return strings.Join(labels, ",")
	case "age":
		return age(t.CreatedAt, now)
	case "title":
		return strings.NewReplacer("\t", " ", "\r", " ", "\n", " ").Replace(t.Title)
	case "priority":
		return string(t.PriorityClass)
	default:
		return hint(t)
	}
}

func orDash[T ~string](p *T) string {
	if p == nil {
		return "-"
	}
	return string(*p)
}

// hint is what a reader needs next to the state: the class while it waits, the stage while it runs, the gate
// kind while it is blocked, the outcome once it ended.
func hint(t contract.TaskSummary) string {
	switch t.State {
	case contract.TaskStateBacklog, contract.TaskStateQueued:
		return string(t.PriorityClass)
	case contract.TaskStateRunning:
		return orDash(t.CurrentStage)
	case contract.TaskStateBlocked:
		if t.OpenGate != nil {
			return "gate:" + string(t.OpenGate.Kind)
		}
		return "-"
	case contract.TaskStateDone, contract.TaskStateCancelled:
		return orDash(t.OutcomeCode)
	}
	return "-"
}

// age is the time from created to now floored to its largest whole unit: days, hours, minutes or seconds.
func age(created, now contract.Timestamp) string {
	from, errFrom := time.Parse(time.RFC3339Nano, string(created))
	to, errTo := time.Parse(time.RFC3339Nano, string(now))
	if errFrom != nil || errTo != nil || to.Before(from) {
		return "0s"
	}
	d := to.Sub(from)
	switch {
	case d >= 24*time.Hour:
		return strconv.Itoa(int(d/(24*time.Hour))) + "d"
	case d >= time.Hour:
		return strconv.Itoa(int(d/time.Hour)) + "h"
	case d >= time.Minute:
		return strconv.Itoa(int(d/time.Minute)) + "m"
	}
	return strconv.Itoa(int(d/time.Second)) + "s"
}

// taskRef is a task id, or a seq written 7 or #7; a # without digits is no reference.
func taskRef(arg string) (string, error) {
	ref, hashed := strings.CutPrefix(arg, "#")
	if arg == "" || strings.HasPrefix(arg, "-") || (hashed && !allDigits(ref)) {
		return "", usageErr("%q is not a task id or #seq", arg)
	}
	return ref, nil
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// runBacklog runs the commands that take more than one request: the backlog's writes, the views over lists.
// handled is false for any other command line.
func runBacklog(ctx context.Context, args []string, env Env) (status int, handled bool) {
	var run func() (int, error)
	switch {
	case len(args) > 0 && args[0] == "ready":
		run = func() (int, error) { return runReady(ctx, args[1:], env) }
	case len(args) > 0 && args[0] == "attention":
		run = func() (int, error) { return runAttention(ctx, args[1:], env) }
	case len(args) > 1 && args[0] == "task" && slices.Contains([]string{"release", "archive", "cancel", "label", "priority"}, args[1]):
		run = func() (int, error) { return runTaskWrites(ctx, args[1], args[2:], env) }
	default:
		return 0, false
	}
	status, err := run()
	if err != nil {
		var u errUsage
		if errors.As(err, &u) {
			_, _ = fmt.Fprintf(env.Stderr, "faro: %s\n%s", u.msg, env.Usage)
			return statusUsage, true
		}
		_, _ = fmt.Fprintf(env.Stderr, "faro: %v\n", err)
		return statusFailure, true
	}
	return status, true
}

// runTaskWrites posts one input per task, in order: a refusal of one is reported and the rest still go, so a
// batch is never half-forgotten; the exit is 1 if any was refused.
func runTaskWrites(ctx context.Context, sub string, args []string, env Env) (int, error) {
	refs, build, err := parseTaskWrite(sub, args)
	if err != nil {
		return 0, err
	}
	status := statusOK
	for _, ref := range refs {
		key, err := randomIdempotencyKey()
		if err != nil {
			return 0, err
		}
		body, err := json.Marshal(build(key))
		if err != nil {
			return 0, fmt.Errorf("build %s: %w", sub, err)
		}
		req := request{path: "/v1/tasks/" + url.PathEscape(ref) + "/" + sub, schema: schemaAccepted, post: true, body: body}
		if sub == "label" {
			req.path = "/v1/tasks/" + url.PathEscape(ref) + "/labels"
		}
		if _, err := fetch(ctx, req, env); err != nil {
			_, _ = fmt.Fprintf(env.Stderr, "faro: task %s: %v\n", ref, err)
			status = statusFailure
		}
	}
	return status, nil
}

// parseTaskWrite reads the command line of a backlog write into the tasks it names and the body to post for
// each, given the idempotency key of that post.
func parseTaskWrite(sub string, args []string) ([]string, func(key string) map[string]any, error) {
	switch sub {
	case "release", "archive":
		if len(args) == 0 {
			return nil, nil, usageErr("task %s takes one or more task ids", sub)
		}
		refs, err := taskRefs(args)
		return refs, func(key string) map[string]any {
			return map[string]any{"schema": "faro.task-" + sub + ".v1", "idempotency_key": key}
		}, err
	case "cancel":
		return parseCancel(args)
	case "priority":
		if len(args) != 2 || !slices.Contains([]string{"p1", "p2", "p3"}, args[1]) {
			return nil, nil, usageErr("task priority takes a task id and p1, p2 or p3")
		}
		refs, err := taskRefs(args[:1])
		return refs, func(key string) map[string]any {
			return map[string]any{"schema": "faro.task-priority.v1", "priority_class": args[1], "idempotency_key": key}
		}, err
	default:
		return parseLabelEdit(args)
	}
}

// parseCancel reads `task cancel <id|#seq>... --reason TEXT`: the tasks come first, then the one reason that
// the server records in each task.cancelled event.
func parseCancel(args []string) ([]string, func(string) map[string]any, error) {
	split := slices.IndexFunc(args, func(a string) bool { return strings.HasPrefix(a, "--") })
	if split < 0 {
		split = len(args)
	}
	if split == 0 {
		return nil, nil, usageErr("task cancel takes one or more task ids")
	}
	refs, err := taskRefs(args[:split])
	if err != nil {
		return nil, nil, err
	}
	flags, err := parseFlags(args[split:], "reason")
	if err != nil {
		return nil, nil, err
	}
	reason := flags["reason"]
	if reason == "" {
		return nil, nil, usageErr("task cancel needs a non-empty --reason")
	}
	return refs, func(key string) map[string]any {
		return map[string]any{"schema": "faro.task-cancel.v1", "reason": reason, "idempotency_key": key}
	}, nil
}

// parseLabelEdit reads `task label <id> +x -y`: the labels to add and to remove, at least one.
func parseLabelEdit(args []string) ([]string, func(string) map[string]any, error) {
	if len(args) < 2 {
		return nil, nil, usageErr("task label takes a task id and +label or -label")
	}
	refs, err := taskRefs(args[:1])
	if err != nil {
		return nil, nil, err
	}
	add, remove := []string{}, []string{}
	for _, edit := range args[1:] {
		if edit == "" {
			return nil, nil, usageErr("an empty argument is neither +label nor -label")
		}
		sign, label := edit[:1], edit[1:]
		switch {
		case label == "":
			return nil, nil, usageErr("%q names no label", edit)
		case sign == "+" && !slices.Contains(add, label):
			add = append(add, label)
		case sign == "-" && !slices.Contains(remove, label):
			remove = append(remove, label)
		case sign != "+" && sign != "-":
			return nil, nil, usageErr("%q is neither +label nor -label", edit)
		}
	}
	return refs, func(key string) map[string]any {
		return map[string]any{"schema": "faro.task-labels.v1", "add": add, "remove": remove, "idempotency_key": key}
	}, nil
}

func taskRefs(args []string) ([]string, error) {
	refs := make([]string, len(args))
	for i, a := range args {
		ref, err := taskRef(a)
		if err != nil {
			return nil, err
		}
		refs[i] = ref
	}
	return refs, nil
}

// readAll follows next_before_seq through every page of a list read and returns the items, in the server's
// order, with the read clock of the first page.
func readAll(ctx context.Context, env Env, query url.Values) ([]contract.TaskSummary, contract.Timestamp, error) {
	var items []contract.TaskSummary
	var computed contract.Timestamp
	query.Set("limit", strconv.Itoa(listPageLimit))
	for {
		body, err := fetch(ctx, request{path: "/v1/tasks", query: query, schema: readSchema + "task_list"}, env)
		if err != nil {
			return nil, "", err
		}
		var page contract.TaskList
		if err := json.Unmarshal(body, &page); err != nil {
			return nil, "", fmt.Errorf("the answer is not a faro document: %w", err)
		}
		if computed == "" {
			computed = page.ComputedAt
		}
		items = append(items, page.Items...)
		if page.NextBeforeSeq == nil {
			return items, computed, nil
		}
		query.Set("before_seq", strconv.Itoa(int(*page.NextBeforeSeq)))
	}
}

// runReady prints the whole backlog in release order: class first, then seq.
func runReady(ctx context.Context, args []string, env Env) (int, error) {
	flags, repeated, err := parseRepeatedFlags(args, flagNames(labelFlags), "repo", "work-type", "text", "fields")
	if err != nil {
		return 0, err
	}
	query, err := listQuery(flags, repeated)
	if err != nil {
		return 0, err
	}
	fields, err := fieldsOf(flags)
	if err != nil {
		return 0, err
	}
	query.Set("state", string(contract.TaskStateBacklog))
	items, now, err := readAll(ctx, env, query)
	if err != nil {
		return 0, err
	}
	slices.SortStableFunc(items, func(a, b contract.TaskSummary) int {
		if c := strings.Compare(string(a.PriorityClass), string(b.PriorityClass)); c != 0 {
			return c
		}
		return int(a.Seq) - int(b.Seq)
	})
	return writeOut(env, renderTasks(items, now, fields))
}

// runAttention prints what needs the owner: the tasks behind a gate, then the tasks that ended cancelled within
// the last --hours (24).
func runAttention(ctx context.Context, args []string, env Env) (int, error) {
	flags, err := parseFlags(args, "hours")
	if err != nil {
		return 0, err
	}
	hours := attentionHours
	if value, ok := flags["hours"]; ok {
		n, err := strconv.ParseUint(value, 10, 31)
		if err != nil || n == 0 {
			return 0, usageErr("--hours is a positive integer")
		}
		hours = int(n)
	}
	blocked, now, err := readAll(ctx, env, url.Values{"state": {string(contract.TaskStateBlocked)}})
	if err != nil {
		return 0, err
	}
	cancelled, _, err := readAll(ctx, env, url.Values{"state": {string(contract.TaskStateCancelled)}})
	if err != nil {
		return 0, err
	}
	at, err := time.Parse(time.RFC3339Nano, string(now))
	if err != nil {
		return 0, fmt.Errorf("the answer is not a faro document: %w", err)
	}
	since := at.Add(-time.Duration(hours) * time.Hour)
	recent := slices.DeleteFunc(cancelled, func(t contract.TaskSummary) bool {
		closed, err := time.Parse(time.RFC3339Nano, string(orEmpty(t.ClosedAt)))
		return err != nil || closed.Before(since)
	})
	return writeOut(env, renderTasks(append(blocked, recent...), now, defaultFields))
}

func orEmpty[T ~string](p *T) T {
	if p == nil {
		return ""
	}
	return *p
}

func writeOut(env Env, out []byte) (int, error) {
	if _, err := env.Stdout.Write(out); err != nil {
		return 0, fmt.Errorf("write output: %w", err)
	}
	return statusOK, nil
}
