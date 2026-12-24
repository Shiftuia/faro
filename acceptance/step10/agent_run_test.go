package step10_test

// agent-run-work-type: an agent.run task through the write API, the writer, the dispatcher and the container worker
// on the fake Podman. Its input files reach the turn as read-only files under the workspace's inputs/, named by the
// prompt after the brief, and never as a host mount; the worker checks the envelope's output against the task's own
// result schema.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/mcptest"
	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/adapters/mcpsource"
	"github.com/Shiftuia/faro/api"
	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/dispatch"
	"github.com/Shiftuia/faro/engine"
	"github.com/Shiftuia/faro/store"
	"github.com/Shiftuia/faro/worker"
	"github.com/Shiftuia/faro/worktype"
)

const agentRunToken = "step10-agent-run-client"

// agentRunBrief is the brief every agent.run fixture task carries.
const agentRunBrief = "Title the cover frame and tag it."

// inputFile is one input file a client sends.
type inputFile struct {
	name    string
	content []byte
}

// agentRun is one agent.run task through the worker.
type agentRun struct {
	files []inputFile
	// output is the result's output; nil sends null.
	output map[string]any
	// status is the envelope's status, done when empty.
	status string
	// declined is the envelope's declined member; nil sends null.
	declined map[string]any
	// afterIntake runs once intake stored the files, before the run is dispatched.
	afterIntake func(t *testing.T, cfg contract.Config, task contract.UUID)
	// mcpServers is the spec's mcp; nil leaves the member out.
	mcpServers []map[string]any
	// mcpHome is the account's mcp_home; empty gives it none.
	mcpHome string
	// workdir is the spec's workdir; empty leaves the member out.
	workdir string
	// root is the client's one workdir_roots row; empty gives it none.
	root string
}

type agentRunOutcome struct {
	detail    contract.TaskDetail
	published *contract.Job
	db        *sql.DB
}

// agentRunSchema is the client's schema: a title and a list of tags.
func agentRunSchema() map[string]any {
	return map[string]any{"type": "object", "additionalProperties": false, "required": []any{"title", "tags"},
		"properties": map[string]any{
			"title": map[string]any{"type": "string", "x-faro-text": "line", "maxLength": 200},
			"tags":  map[string]any{"type": "array", "maxItems": 10, "items": map[string]any{"type": "string", "x-faro-text": "key"}},
		}}
}

// postAgentRun submits run's agent.run spec, with its files, MCP servers and workdir, as multipart through the write
// API and returns the task.
func postAgentRun(t *testing.T, handler http.Handler, run agentRun) contract.UUID {
	t.Helper()
	files, mcpServers := run.files, run.mcpServers
	entries := []any{}
	for _, f := range files {
		sum := sha256.Sum256(f.content)
		entries = append(entries, map[string]any{"name": f.name, "size_bytes": len(f.content), "sha256": hex.EncodeToString(sum[:])})
	}
	spec := map[string]any{"schema": "faro.task-spec.v1", "idempotency_key": "agent-run-step10", "title": "Title the frame",
		"brief_md": agentRunBrief, "work_type": "agent.run", "acceptance": []any{}, "repos": []any{},
		"priority_class": "p2", "tier": "S", "result_schema": agentRunSchema(), "inputs": entries}
	if mcpServers != nil {
		spec["mcp"] = mcpServers
	}
	if run.workdir != "" {
		spec["workdir"] = run.workdir
	}
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	h := textproto.MIMEHeader{}
	h.Set("Content-Disposition", `form-data; name="spec"`)
	h.Set("Content-Type", "application/json")
	part, err := w.CreatePart(h)
	must(t, err)
	must(t, json.NewEncoder(part).Encode(spec))
	for _, f := range files {
		h := textproto.MIMEHeader{}
		h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="input"; filename=%q`, f.name))
		h.Set("Content-Type", "application/octet-stream")
		part, err := w.CreatePart(h)
		must(t, err)
		_, err = io.Copy(part, bytes.NewReader(f.content))
		must(t, err)
	}
	must(t, w.Close())
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/tasks", &body)
	req.Header.Set("Content-Type", w.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+agentRunToken)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("agent.run intake: %d %s", rec.Code, rec.Body)
	}
	var reply struct {
		TaskID contract.UUID `json:"task_id"`
	}
	must(t, json.Unmarshal(rec.Body.Bytes(), &reply))
	return reply.TaskID
}

// agentRunTurn is the recorded structured-ok terminal event carrying run's agent.run envelope: its status (done
// unless set), output and declined.
func agentRunTurn(t *testing.T, job contract.Job, run agentRun) []byte {
	t.Helper()
	raw := read(t, "../../testdata/claude/structured-ok.stdout.jsonl")
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	var terminal map[string]json.RawMessage
	must(t, json.Unmarshal([]byte(lines[len(lines)-1]), &terminal))
	var out, declined any
	if run.output != nil {
		out = maps.Clone(run.output)
	}
	if run.declined != nil {
		declined = maps.Clone(run.declined)
	}
	status := run.status
	if status == "" {
		status = "done"
	}
	body, err := json.Marshal(map[string]any{"status": status, "summary": "Titled the frame.", "output": out, "declined": declined})
	must(t, err)
	terminal["structured_output"] = body
	line, err := json.Marshal(terminal)
	must(t, err)
	return append([]byte(strings.ReplaceAll(string(line), "00000000-0000-4000-8000-0000000000a1",
		job.Spec.Agent.Session.SessionID)), '\n')
}

// writableTrees makes every directory under roots writable again, so a test's cleanup can remove read-only inputs.
func writableTrees(roots ...string) {
	for _, root := range roots {
		_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err == nil && d.IsDir() {
				_ = os.Chmod(path, 0o700)
			}
			return nil
		})
	}
}

func runAgentRun(t *testing.T, f runFixture, run agentRun) agentRunOutcome {
	t.Helper()
	ctx := withTimeout(t)
	db := migratedResearchDB(t)
	cfg := example[contract.Config](t, "config.example")
	configureRunRoots(&cfg, f)
	t.Cleanup(func() { writableTrees(string(cfg.Server.RunRoot), string(cfg.Server.WorkspaceRoot)) })
	sum := sha256.Sum256([]byte(agentRunToken))
	cfg.Clients[0].TokenSHA256 = contract.SHA256(hex.EncodeToString(sum[:]))
	cfg.Roles.RwAllowed = append(cfg.Roles.RwAllowed, "agent-run")
	if run.root != "" {
		cfg.WorkdirRoots = []contract.ConfigWorkdirRootsElem{{Client: cfg.Clients[0].Name, Root: contract.AbsPath(run.root)}}
	}
	if run.mcpHome != "" {
		home := contract.AbsPath(run.mcpHome)
		cfg.Routing.Accounts[0].McpHome = &home
	}
	rev := contract.GitSHA(strings.Repeat("a", 40))
	local := broker.NewNone()
	writer := engine.NewWithBroker(db, cfg, suiteRoles(), fixtureClock, nil, local)
	writer.SetMCPCLIs(map[contract.CLI][]contract.McpSourceKind{contract.CLISubscription: mcptest.Kinds()})
	writer.SetMCPRegistry(mcptest.Registry(t, mcpsource.All(mcptest.Logins{}),
		mcptest.Entry("studio-media", contract.McpSourceKindClient, "", "agent.run"),
		mcptest.Entry("elevenlabs", contract.McpSourceKindAccountLogin, mcptest.ElevenLabsURL, "agent.run"),
		mcptest.Entry("library", contract.McpSourceKindNone, libraryURL, "agent.run")))
	files := map[string][]byte{"agent.run.json": shipped.WorkType(t, "agent.run"),
		"schemas/result.agent-run.v1.json": shipped.Read(t, "config/work-types/schemas/result.agent-run.v1.json")}
	decls, err := worktype.Load(files)
	must(t, err)
	must(t, writer.ApplyConfig(ctx, rev, []engine.WorkTypeBody{{Ref: decls[0].Ref, JSON: files["agent.run.json"], Schemas: decls[0].Schemas}}))
	task := postAgentRun(t, api.NewWriteHandler(writer, cfg), run)
	if run.afterIntake != nil {
		run.afterIntake(t, cfg, task)
	}
	must(t, writer.Schedule(ctx))

	out := agentRunOutcome{db: db}
	units := &quietUnit{}
	w := containerWorker(f.settings, worker.Dependencies{
		State: writer, Systemd: units, Launcher: local.(broker.Launcher), Process: forbiddenHostProcess{},
		Now: fixtureClock, Build: contract.FaroBuild{Version: "v0.0.0-test", Commit: rev}, Executable: "/fixture/faro", Checkout: pinnedCheckout, Repos: shipped.Remotes(cfg),
		Instructions: func(context.Context, contract.Job) (string, error) { return "Fixture role", nil },
	})
	units.start = func(ctx context.Context, spec worker.UnitSpec) {
		dir := spec.Launch.Argv[len(spec.Launch.Argv)-1]
		var job contract.Job
		must(t, json.Unmarshal(read(t, filepath.Join(dir, "job.json")), &job))
		out.published = &job
		turn := string(agentRunTurn(t, job, run))
		f.fake.put(t, "turn-false", turn)
		f.fake.put(t, "turn-true", turn)
		f.fake.put(t, "running", runName(job.StageRunID))
		_ = w.Exec(ctx, string(job.Paths.RunDir))
	}
	stamp, err := store.CanonicalTS(fixtureClock().Format(time.RFC3339Nano))
	must(t, err)
	must(t, dispatch.Once(ctx, db, stamp, 20, writer.ClaimCommandAttempt, func(cmd contract.CommandRecord, attempt int64) error {
		if cmd.Kind != contract.CommandKindStartJob {
			return nil
		}
		if err := writer.ReconcileCapacity(ctx); err != nil {
			return err
		}
		return w.Handle(ctx, cmd, attempt)
	}))
	detail, found, err := engine.TaskDetail(ctx, db, cfg, contract.Timestamp(stamp), task)
	must(t, err)
	if !found {
		t.Fatal("the agent.run task is missing")
	}
	out.detail = detail
	return out
}

func agentRunFiles() []inputFile {
	binary := make([]byte, 0, 2048)
	for i := range 2048 {
		binary = append(binary, byte(i*13))
	}
	return []inputFile{{"cover-frame.png", binary}, {"notes.txt", []byte("Dusk at the harbour; two boats.\n")}}
}

func validAgentRunOutput() map[string]any {
	return map[string]any{"title": "Harbour at dusk", "tags": []any{"harbour", "dusk"}}
}

// onlyRun is the task's one run, failing when there is another.
func onlyRun(t *testing.T, detail contract.TaskDetail) contract.StageRunRecord {
	t.Helper()
	if len(detail.StageRuns) != 1 {
		t.Fatalf("runs %v, want one", ended(detail.StageRuns))
	}
	return detail.StageRuns[0]
}

func TestAgentRunInputsAreFilesTheTurnReads(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		t.Run("present", func(t *testing.T) {
			t.Parallel()
			f := preparedRun(t)
			files := agentRunFiles()
			out := runAgentRun(t, f, agentRun{files: files, output: validAgentRunOutput()})
			if r := onlyRun(t, out.detail); r.State != contract.StageRunStateSucceeded {
				t.Fatalf("run %v, want succeeded", ended(out.detail.StageRuns))
			}
			job := out.published
			workspace := string(job.Paths.Workspace)
			for _, in := range files {
				path := filepath.Join(workspace, "inputs", in.name)
				if got := read(t, path); !bytes.Equal(got, in.content) {
					t.Errorf("%s holds other bytes", path)
				}
				info, err := os.Lstat(path)
				must(t, err)
				if !info.Mode().IsRegular() || info.Mode().Perm()&0o222 != 0 {
					t.Errorf("%s mode %v, want a read-only regular file", path, info.Mode())
				}
			}
			prompt := string(read(t, filepath.Join(string(job.Paths.RunDir), "prompt.md")))
			brief := strings.Index(prompt, agentRunBrief)
			if brief < 0 {
				t.Fatalf("the prompt lacks the brief:\n%s", prompt)
			}
			for _, in := range files {
				if at := strings.Index(prompt[brief:], "inputs/"+in.name); at < 0 {
					t.Errorf("the prompt names no inputs/%s after the brief:\n%s", in.name, prompt)
				}
			}
			store := filepath.Join(filepath.Dir(string(job.Paths.RunDir)), "inputs")
			for src := range bindMounts(created(t, f)) {
				if strings.Contains(src, string(filepath.Separator)+"inputs") {
					t.Errorf("the container mounts %s; inputs are copies in the workspace, not mounts of %s", src, store)
				}
			}
		})
		t.Run("changed after intake", func(t *testing.T) {
			t.Parallel()
			f := preparedRun(t)
			files := agentRunFiles()
			out := runAgentRun(t, f, agentRun{files: files, output: validAgentRunOutput(),
				afterIntake: func(t *testing.T, cfg contract.Config, task contract.UUID) {
					path := filepath.Join(string(cfg.Server.RunRoot), "inputs", strings.ReplaceAll(string(task), "-", ""), files[1].name)
					must(t, os.Chmod(path, 0o600))
					must(t, os.WriteFile(path, []byte("Dusk at the harbour; three boats.\n"), 0o400))
				}})
			// spawn_error is no ends_on_failure class: the retry ladder may queue the next run, which this
			// drive never starts.
			if len(out.detail.StageRuns) == 0 {
				t.Fatal("the task has no run")
			}
			r := out.detail.StageRuns[0]
			if r.State != contract.StageRunStateFailed || r.FailureClass == nil || *r.FailureClass != contract.FailureClassSpawnError {
				t.Fatalf("runs %v, want the first failed(spawn_error)", ended(out.detail.StageRuns))
			}
			if args := created(t, f); args != nil {
				t.Errorf("a run with a changed input created a container: %q", args)
			}
		})
	})
}

func TestAgentRunOutputIsCheckedAgainstTheClientSchema(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		t.Run("fits", func(t *testing.T) {
			t.Parallel()
			out := runAgentRun(t, preparedRun(t), agentRun{output: validAgentRunOutput()})
			r := onlyRun(t, out.detail)
			if r.State != contract.StageRunStateSucceeded || r.Result == nil {
				t.Fatalf("run %v, want succeeded with a result", ended(out.detail.StageRuns))
			}
			got, err := json.Marshal((*r.Result)["output"])
			must(t, err)
			want, err := json.Marshal(validAgentRunOutput())
			must(t, err)
			if !bytes.Equal(got, want) {
				t.Errorf("stored output %s, want %s", got, want)
			}
			if out.published.Spec.Agent.Result.OutputSchema == nil {
				t.Error("the published job carries no output_schema")
			}
		})
		breaking := map[string]struct {
			output map[string]any
			path   string
		}{
			"a required member missing": {map[string]any{"title": "Harbour at dusk"}, "/output"},
			"a member it does not name": {map[string]any{"title": "Harbour", "tags": []any{}, "mood": "calm"}, "/output"},
			"a line with a newline":     {map[string]any{"title": "Harbour\nat dusk", "tags": []any{}}, "/output/title"},
			"no output on done":         {nil, "/output"},
		}
		for name, c := range breaking {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				out := runAgentRun(t, preparedRun(t), agentRun{output: c.output})
				r := onlyRun(t, out.detail)
				if r.State != contract.StageRunStateFailed || r.FailureClass == nil || *r.FailureClass != contract.FailureClassInvalidOutput {
					t.Fatalf("run %v, want failed(invalid_output)", ended(out.detail.StageRuns))
				}
				var raw string
				must(t, out.db.QueryRowContext(t.Context(), `SELECT json_extract(payload_json,'$.failure.validator_errors')
					FROM events WHERE kind='stage_run.ended' AND stage_run_id=?`, r.ID).Scan(&raw))
				var violations []struct{ Path, Keyword string }
				must(t, json.Unmarshal([]byte(raw), &violations))
				found := false
				for _, v := range violations {
					found = found || strings.HasPrefix(v.Path, c.path)
				}
				if !found {
					t.Errorf("violations %s name nothing under %s", raw, c.path)
				}
			})
		}
	})
}

// validatorErrors is the validator_errors the run's stage_run.ended recorded.
func validatorErrors(t *testing.T, out agentRunOutcome, run contract.UUID) []struct{ Path, Keyword string } {
	t.Helper()
	var raw string
	must(t, out.db.QueryRowContext(t.Context(), `SELECT json_extract(payload_json,'$.failure.validator_errors')
		FROM events WHERE kind='stage_run.ended' AND stage_run_id=?`, run).Scan(&raw))
	var violations []struct{ Path, Keyword string }
	must(t, json.Unmarshal([]byte(raw), &violations))
	return violations
}

// result.agent-run.v1 holds declined exactly when status is declined, as it holds output exactly when status is
// done: the worker refuses either broken as invalid_output naming the member, so a declined result always carries
// its reason and a done one none.
func TestAgentRunDeclinedIsPresentExactlyWhenDeclined(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		t.Run("declined with its reason", func(t *testing.T) {
			t.Parallel()
			out := runAgentRun(t, preparedRun(t), agentRun{status: "declined",
				declined: map[string]any{"reason": "The brief names no frame to title."}})
			r := onlyRun(t, out.detail)
			if r.State != contract.StageRunStateSucceeded {
				t.Fatalf("run %v, want succeeded", ended(out.detail.StageRuns))
			}
			task := out.detail.Task
			if task.State != contract.TaskStateDone || task.Outcome == nil || task.Outcome.Code != "declined" {
				t.Fatalf("task %s outcome %+v, want done(declined)", task.State, task.Outcome)
			}
		})
		breaking := map[string]struct {
			run  agentRun
			path string
		}{
			"declined without declined": {agentRun{status: "declined"}, "/declined"},
			"done with declined": {agentRun{output: validAgentRunOutput(),
				declined: map[string]any{"reason": "Not really."}}, "/declined"},
			"declined with output": {agentRun{status: "declined", output: validAgentRunOutput(),
				declined: map[string]any{"reason": "No frame."}}, "/output"},
		}
		for name, c := range breaking {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				out := runAgentRun(t, preparedRun(t), c.run)
				r := onlyRun(t, out.detail)
				if r.State != contract.StageRunStateFailed || r.FailureClass == nil || *r.FailureClass != contract.FailureClassInvalidOutput {
					t.Fatalf("run %v, want failed(invalid_output)", ended(out.detail.StageRuns))
				}
				violations := validatorErrors(t, out, r.ID)
				found := false
				for _, v := range violations {
					found = found || v.Path == c.path
				}
				if !found {
					t.Errorf("violations %v name no %s", violations, c.path)
				}
				if task := out.detail.Task; task.Outcome == nil || task.Outcome.Code != "failed" {
					t.Errorf("task %s outcome %+v, want done(failed)", task.State, task.Outcome)
				}
			})
		}
	})
}
