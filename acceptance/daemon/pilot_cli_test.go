package daemon_test

import (
	"context"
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
	"time"

	"github.com/Shiftuia/faro/contract"
)

// AC-6 checks that top-level help works with no daemon or config to read.
func TestPilotCLIHelpDoesNotStartDaemon(t *testing.T) {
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
func TestPilotCLIHelpFromCommandTable(t *testing.T) {
	files, err := filepath.Glob("../../cmd/faro/*.go")
	must(t, err)
	fs := token.NewFileSet()
	var names []string
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(fs, file, nil, 0)
		must(t, err)
		for _, decl := range parsed.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if ok && fn.Recv == nil && fn.Name.Name == "commandTable" {
				ast.Inspect(fn.Body, func(n ast.Node) bool {
					entry, ok := n.(*ast.KeyValueExpr)
					if !ok {
						return true
					}
					key, ok := entry.Key.(*ast.Ident)
					if !ok || key.Name != "name" {
						return true
					}
					value, ok := entry.Value.(*ast.BasicLit)
					if !ok || value.Kind != token.STRING {
						t.Error("commandTable names must be literal strings")
						return true
					}
					name, err := strconv.Unquote(value.Value)
					must(t, err)
					names = append(names, name)
					return true
				})
			}
		}
	}
	if len(names) == 0 {
		t.Fatal("production dispatch has no enumerable commandTable")
	}
	for _, name := range []string{"serve", "worker exec", "task submit", "task show", "task list", "gate answer",
		"stage-run show", "queue", "events", "insights", "health"} {
		if !slices.Contains(names, name) {
			t.Errorf("commandTable omits %q", name)
		}
	}
	help := pilotHelp(t, "help")
	for _, name := range names {
		if !slices.ContainsFunc(strings.Split(help, "\n"), func(line string) bool {
			line = strings.TrimSpace(line)
			line = strings.TrimPrefix(line, "faro ")
			return line == name || strings.HasPrefix(line, name+" ") || strings.HasPrefix(line, name+"\t")
		}) {
			t.Errorf("help omitted the command table entry %q", name)
		}
	}
}

func pilotHelp(t *testing.T, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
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
func TestPilotCLITaskSubmitFromFileAndStdin(t *testing.T) {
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
	list := readDocument(t, "task_list", f.cliOK(t, nil, nil, "task", "list")).(*contract.TaskList)
	for _, id := range submitted {
		if !slices.ContainsFunc(list.Items, func(entry contract.TaskSummary) bool { return entry.ID == id }) {
			t.Errorf("list omitted submitted task %s", id)
		}
	}
}
