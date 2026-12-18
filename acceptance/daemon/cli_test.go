package daemon_test

import (
	"errors"
	"net/http"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
)

const unknownRunID = "0193a1b2-0000-7000-8000-000000000090"

// AC-9 and the read and write API rows. The shipped
// commands and server share a real Unix listener. Pause keeps the valid task
// queued without any worker host ports. An offline create cannot write the DB.
func TestServeCLIRoundTrip(t *testing.T) {
	f := newFixture(t)
	p := start(t, faroBinary, f)
	p.awaitUnix(t, f.socket)
	resp, err := request(t, t.Context(), unixClient(t, f.socket), http.MethodPost, "http://faro/v1/switches", "", pauseBody(t))
	decodeAs[*contract.Accepted](t, "faro/api-write.v1#/$defs/accepted", response(t, resp, err, http.StatusOK))

	spec := example[document](t, "task-spec.research")
	spec["unrecognized"] = true
	_, stderr, err := f.cli(t, jsonBytes(t, spec), nil, "task", "create")
	requireCLIFailure(t, err, stderr, "schema_invalid")
	delete(spec, "unrecognized")
	out := f.cliOK(t, jsonBytes(t, spec), nil, "task", "create")
	reply := decodeAs[*contract.IntakeResponse](t, "faro/api-write.v1#/$defs/intake_response", out)
	if !reply.Created || reply.State != contract.TaskStateQueued {
		t.Fatalf("create returned created=%v state=%s, want a newly queued task", reply.Created, reply.State)
	}
	checkCLIReads(t, f, reply, spec["title"].(string))

	p.terminate(t)
	db := f.openDB(t, "ro")
	count := countEvents(t, db)
	spec["idempotency_key"] = "daemon-acceptance:offline"
	_, stderr, err = f.cli(t, jsonBytes(t, spec), nil, "task", "create")
	requireCLIFailure(t, err, stderr, "")
	if countEvents(t, db) != count {
		t.Error("CLI appended an event with the daemon offline")
	}
}

func checkCLIReads(t *testing.T, f *fixture, reply *contract.IntakeResponse, title string) {
	t.Helper()
	list := readDocument(t, "task_list", f.cliOK(t, nil, nil, "task", "list", "--json")).(*contract.TaskList)
	if len(list.Items) != 1 || list.Items[0].ID != reply.TaskID || list.Items[0].Title != title {
		t.Fatalf("list did not return the submitted task %s", reply.TaskID)
	}
	id := string(reply.TaskID)
	detail := readDocument(t, "task_detail", f.cliOK(t, nil, nil, "task", "show", id)).(*contract.TaskDetail)
	if detail.Task.ID != reply.TaskID || detail.Task.Spec.Title != title || detail.Task.WorkType != reply.WorkType {
		t.Errorf("show did not return the submitted spec and work type for %s", id)
	}
	queue := readDocument(t, "queue", f.cliOK(t, nil, nil, "queue")).(*contract.Queue)
	if len(queue.Tasks) != 1 || queue.Tasks[0].Task.ID != reply.TaskID {
		t.Errorf("queue did not contain the submitted task %s", id)
	}
	events := readDocument(t, "events_page", f.cliOK(t, nil, nil, "events", "--task", id)).(*contract.EventsPage)
	if !slices.ContainsFunc(events.Items, func(e contract.EventRecord) bool {
		return e.Kind == contract.EventKindTaskSubmitted && e.Seq == reply.Seq && e.TaskID != nil && *e.TaskID == reply.TaskID
	}) {
		t.Errorf("events did not contain task.submitted at seq %d for %s", reply.Seq, id)
	}
	for _, name := range []string{"usage", "time", "failure_rate"} {
		out := f.cliOK(t, nil, nil, "insights", name, "--from", "2000-01-01T00:00:00Z", "--to", "2100-01-01T00:00:00Z")
		readDocument(t, "insight", out)
	}
	f.cliOK(t, nil, nil, "insights", "models", "--from", "2000-01-01T00:00:00Z", "--to", "2100-01-01T00:00:00Z")
	readDocument(t, "health", f.cliOK(t, nil, nil, "health"))
	_, stderr, err := f.cli(t, nil, nil, "stage-run", "show", unknownRunID)
	requireCLIFailure(t, err, stderr, "not_found")
}

func requireCLIFailure(t *testing.T, err error, stderr, code string) {
	t.Helper()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 {
		t.Fatalf("CLI exit = %v, want failure status 1\n%s", err, stderr)
	}
	if code != "" && !strings.Contains(stderr, code) {
		t.Errorf("CLI stderr lacks %q: %s", code, stderr)
	}
}

func readDocument(t *testing.T, kind string, body []byte) any {
	t.Helper()
	data, err := decode.DecodeReadAnswer("faro/api-read.v1#/$defs/"+kind, body)
	must(t, err)
	return data
}

// AC-10 and the startup bullet. SIGTERM drives the real
// command's context cancellation, closes its listener, and frees the lock
// so the same configured data path and Unix socket can be served again.
func TestServeSIGTERMAndRestart(t *testing.T) {
	f := newFixture(t)
	p := start(t, faroBinary, f)
	p.awaitUnix(t, f.socket)
	p.terminate(t)
	assertClosed(t, "unix", f.socket)

	again := start(t, faroBinary, f)
	again.awaitUnix(t, f.socket)
	socketMode(t, f.socket)
	again.terminate(t)
	assertClosed(t, "unix", f.socket)
}
