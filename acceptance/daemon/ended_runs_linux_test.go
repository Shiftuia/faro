package daemon_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
)

// TestServeLeavesEndedRunsAlone (AC-1, AC-2, AC-3): closed tasks hold ended runs this build can no longer read: a
// stored start job whose job lacks a member, one whose integrate spec does, and one pinned to a declaration that
// builds no graph. On each of two boots faro answers /v1/health 200, and it neither logs a line about a manifest or any of
// those runs nor touches their manifests. Broker hostres, since broker none starts no worker.
func TestServeLeavesEndedRunsAlone(t *testing.T) {
	f := newFixture(t)
	env := useFixtureHostres(t, f)
	db, cfg := f.seedDB(t)
	unreadable, ungraphed := seedTask(t, db, cfg, f.pin), liveTask(t, f, db)

	oldJob := &gcRun{id: "0193a1b2-0000-7000-8000-000000000f01", created: "0193a1b2-0000-7000-8000-000000000f11", attempt: 1}
	oldSpec := &gcRun{id: "0193a1b2-0000-7000-8000-000000000f02", created: "0193a1b2-0000-7000-8000-000000000f12", attempt: 2}
	noGraph := &gcRun{id: "0193a1b2-0000-7000-8000-000000000f03", created: "0193a1b2-0000-7000-8000-000000000f13", attempt: 1}
	f.seedGCRun(t, db, unreadable, oldJob)
	f.seedGCRun(t, db, unreadable, oldSpec)
	f.seedGCRun(t, db, ungraphed, noGraph)
	put(t, filepath.Join(noGraph.runDir, "manifest.json"), jsonBytes(t, example[document](t, "run-manifest.research")))

	integrate := example[document](t, "job.integrate-batch")
	delete(integrate["spec"].(document)["integrate"].(document), "remote")
	untimed := example[document](t, "command.start-job")["payload"].(document)
	delete(untimed["job"].(document), "timeouts")
	valid := example[document](t, "command.start-job")["payload"].(document)
	valid["job"].(document)["paths"].(document)["run_dir"] = noGraph.runDir
	runs := []*gcRun{oldJob, oldSpec, noGraph}
	for i, payload := range []document{untimed, {"job": integrate}, valid} {
		execSQL(t, db, `INSERT INTO outbox(id,kind,task_id,stage_run_id,caused_by_event,payload_json,state,attempts,created_at,done_at)
			SELECT ?,'start_job',task_id,id,?,?,'done',1,?,? FROM stage_runs WHERE id=?`,
			"0193a1b2-0000-7000-8000-000000000f2"+string(rune('1'+i)), runs[i].created, string(jsonBytes(t, payload)),
			fixtureTime, fixtureTime, runs[i].id)
	}

	var old document
	must(t, json.Unmarshal(f.declaration, &old))
	old["version"], old["entry"] = 1, "gone"
	raw := jsonBytes(t, old)
	execSQL(t, db, "INSERT INTO work_types(sha256,name,version,declaration_json,applied_event_id) VALUES(?,'research',1,?,?)",
		digest(raw), string(raw), appliedEvent)
	execSQL(t, db, "UPDATE tasks SET work_type_sha256=? WHERE id=?", digest(raw), ungraphed)
	execSQL(t, db, `UPDATE tasks SET state='cancelled', outcome_code='cancelled', closed_at=?,
		outcome_json='{"code":"cancelled","delivery_ref":null,"gate_id":null}'`, fixtureTime)

	before := make(map[string][]byte)
	for _, r := range runs {
		path := filepath.Join(r.runDir, "manifest.json")
		before[path] = readFile(t, path)
	}
	for _, boot := range []string{"first", "second"} {
		p := start(t, faroBinary, f, env...)
		p.awaitUnix(t, f.socket)
		resp, err := request(t, t.Context(), unixClient(t, f.socket), http.MethodGet, "http://faro/v1/health", "", nil)
		response(t, resp, err, http.StatusOK)
		p.terminate(t)
		for line := range strings.Lines(p.output.String()) {
			about := strings.Contains(line, "manifest")
			for _, r := range runs {
				about = about || strings.Contains(line, r.id)
			}
			if about {
				t.Errorf("%s boot logged about an ended run: %s", boot, redact(line))
			}
		}
		for path, want := range before {
			if !bytes.Equal(readFile(t, path), want) {
				t.Errorf("%s boot rewrote %s", boot, path)
			}
		}
	}
}
