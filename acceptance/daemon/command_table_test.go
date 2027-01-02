package daemon_test

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// AC-6 checks that top-level help works with no daemon or config to read.
func TestCLIHelpDoesNotStartDaemon(t *testing.T) {
	for _, args := range [][]string{nil, {"help"}, {"--help"}} {
		name := strings.Join(args, " ")
		if name == "" {
			name = "no-arguments"
		}
		t.Run(name, func(t *testing.T) {
			pilotHelp(t, args...)
		})
	}
}

// AC-6 walks the production command table, including preexisting commands, and
// compares its entries against the help printed by the shipped binary.
func TestCLIHelpFromCommandTable(t *testing.T) {
	table := pilotCommandTable(t)
	if len(table) == 0 {
		t.Fatal("production dispatch has no enumerable commandTable")
	}
	help := pilotHelp(t, "help")
	for _, name := range table {
		if !slices.ContainsFunc(strings.Split(help, "\n"), func(line string) bool {
			line = strings.TrimSpace(line)
			line = strings.TrimPrefix(line, "faro ")
			return line == name || strings.HasPrefix(line, name+" ") || strings.HasPrefix(line, name+"\t")
		}) {
			t.Errorf("help omitted the command table entry %q", name)
		}
	}
}

// The list filters that repeat say so in the help, which is also the usage text.
func TestCLIHelpShowsTheRepeatableLabelFilters(t *testing.T) {
	help := strings.Split(pilotHelp(t, "help"), "\n")
	for _, name := range []string{"task list", "ready"} {
		i := slices.IndexFunc(help, func(line string) bool {
			return strings.HasPrefix(strings.TrimPrefix(strings.TrimSpace(line), "faro "), name+" ")
		})
		if i < 0 {
			t.Errorf("help has no %q line", name)
			continue
		}
		for _, synopsis := range []string{"[--label L]...", "[--any-label L]..."} {
			if !strings.Contains(help[i], synopsis) {
				t.Errorf("help line %q lacks %s", help[i], synopsis)
			}
		}
	}
}

// AC-6. A client syntax error prints its diagnostic followed by the same help the top-level command prints, so
// usage and help come from the one command table (TestCLIHelpFromCommandTable pins the table in that help).
func TestCLIUsageFromCommandTable(t *testing.T) {
	help := pilotHelp(t, "help")
	f := newFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), exitDeadline)
	defer cancel()
	for _, args := range [][]string{{"task", "submit"}, {"gate", "answer"}, {"task", "list", "--limit", "bad"}} {
		var stderr strings.Builder
		cmd := command(ctx, faroBinary, f, nil, args...)
		cmd.Stderr = &stderr
		stdout, err := cmd.Output()
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 2 || len(stdout) != 0 {
			t.Errorf("faro %v should exit with a usage error on stderr: %v\n%s%s", args, err, stdout, stderr.String())
		}
		if !strings.HasSuffix(stderr.String(), help) || stderr.Len() == len(help) {
			t.Errorf("faro %v should print a diagnostic followed by help from the command table:\n%s", args, stderr.String())
		}
	}
}

func pilotCommandTable(t *testing.T) (names []string) {
	t.Helper()
	files, err := filepath.Glob("../../cmd/faro/*.go")
	must(t, err)
	fs := token.NewFileSet()
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(fs, file, nil, 0)
		must(t, err)
		for _, decl := range parsed.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv != nil || fn.Name.Name != "commandTable" {
				continue
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				entry, ok := n.(*ast.CompositeLit)
				if !ok {
					return true
				}
				name := pilotCommandField(entry, "name")
				if name == nil {
					return true
				}
				commandName, err := strconv.Unquote(name.Value)
				must(t, err)
				names = append(names, commandName)
				return false
			})
		}
	}
	return names
}

func pilotCommandField(entry *ast.CompositeLit, field string) *ast.BasicLit {
	for _, elt := range entry.Elts {
		pair, ok := elt.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		key, ok := pair.Key.(*ast.Ident)
		if ok && key.Name == field {
			if value, ok := pair.Value.(*ast.BasicLit); ok && value.Kind == token.STRING {
				return value
			}
		}
	}
	return nil
}

func pilotHelp(t *testing.T, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), exitDeadline)
	defer cancel()
	cmd := exec.CommandContext(ctx, faroBinary, args...)
	cmd.Env = []string{"FARO_CONFIG=" + filepath.Join(t.TempDir(), "absent.toml")}
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(strings.ToLower(string(out)), "usage") {
		t.Fatalf("faro %v should show help successfully without reading config: %v\n%s", args, err, out)
	}
	return string(out)
}

// AC-6 goes through the Unix socket with both spec sources, then reads the
// created tasks through the shipped show and list commands.
func TestCLITaskSubmitFromFileAndStdin(t *testing.T) {
	f := newFixture(t)
	p := start(t, faroBinary, f)
	p.awaitUnix(t, f.socket)
	var submitted []contract.UUID
	for _, input := range []string{"file", "stdin"} {
		spec := example[document](t, "task-spec.research")
		spec["idempotency_key"], spec["title"] = "pilot-submit:"+input, "Pilot "+input
		raw := jsonBytes(t, spec)
		path := "-"
		if input == "file" {
			path = filepath.Join(f.dir, "task.json")
			must(t, os.WriteFile(path, raw, 0600))
			raw = nil
		}
		out := f.cliOK(t, raw, []string{"FARO_URL=http://127.0.0.1:1"}, "task", "submit", path)
		reply := decodeAs[*contract.IntakeResponse](t, "faro/api-write.v1#/$defs/intake_response", out)
		if !reply.Created || reply.TaskID == "" {
			t.Fatalf("submit via %s failed to create a task: %s", input, out)
		}
		submitted = append(submitted, reply.TaskID)
		detail := readDocument(t, "task_detail", f.cliOK(t, nil, nil, "task", "show", string(reply.TaskID))).(*contract.TaskDetail)
		if detail.Task.ID != reply.TaskID || detail.Task.Spec.Title != spec["title"] {
			t.Errorf("show did not return the spec submitted via %s: %+v", input, detail.Task.Spec)
		}
	}
	list := readDocument(t, "task_list", f.cliOK(t, nil, nil, "task", "list", "--json")).(*contract.TaskList)
	for _, id := range submitted {
		if !slices.ContainsFunc(list.Items, func(entry contract.TaskSummary) bool { return entry.ID == id }) {
			t.Errorf("list omitted submitted task %s", id)
		}
	}
}

// TestCLITaskCancelIsALocalWrite pins task 1520's AC-1: `task cancel` is a
// command table entry that, like the other task writes, always goes over the
// configured Unix socket whatever FARO_URL names.
func TestCLITaskCancelIsALocalWrite(t *testing.T) {
	files, err := filepath.Glob("../../cmd/faro/*.go")
	must(t, err)
	fs := token.NewFileSet()
	found := false
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(fs, file, nil, 0)
		must(t, err)
		ast.Inspect(parsed, func(n ast.Node) bool {
			entry, ok := n.(*ast.CompositeLit)
			if !ok {
				return true
			}
			name := pilotCommandField(entry, "name")
			if name == nil || name.Value != strconv.Quote("task cancel") {
				return true
			}
			found = true
			for _, elt := range entry.Elts {
				pair, ok := elt.(*ast.KeyValueExpr)
				if !ok {
					continue
				}
				if key, isKey := pair.Key.(*ast.Ident); isKey && key.Name == "local" {
					if value, isIdent := pair.Value.(*ast.Ident); isIdent && value.Name == "true" {
						return false
					}
				}
			}
			t.Errorf("command table entry %q is not local: true", "task cancel")
			return false
		})
	}
	if !found {
		t.Fatal("commandTable has no task cancel entry")
	}
}
