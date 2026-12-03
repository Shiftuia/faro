package delivertest

import (
	"context"
	"crypto/sha1" //nolint:gosec // names a fake object the way Git does; no security role
	"encoding/hex"
	"encoding/json"
	"strconv"
	"sync"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
)

// Rejections the Memory adapter declares: its place holds other content, or
// four writers in a row moved its branch first.
const (
	MemoryPathExists contract.Key = "path_exists"
	MemoryPushRaced  contract.Key = "push_raced"
)

// Memory is an in-memory Deliverer and its own Target, shaped like notes on a
// shared branch. It keeps one intent per delivery dir, so a replay probes
// before it writes, as the port requires.
type Memory struct {
	mu              sync.Mutex
	head            string
	commits         map[string]bool
	places          map[string]string // ref to blob
	intents         map[contract.AbsPath]intent
	writes, advance int
	down, cut       bool
}

type intent struct{ ref, commit, blob string }

func NewMemory() *Memory {
	return &Memory{commits: map[string]bool{}, places: map[string]string{}, intents: map[contract.AbsPath]intent{}}
}

// CheckStage accepts any params and source, as a test double need not refuse anything the real
// adapter might.
func (m *Memory) CheckStage(contract.StageDeliverParams, []contract.OutputContract) error { return nil }

func (m *Memory) Rejections() []contract.Key {
	return []contract.Key{MemoryPathExists, MemoryPushRaced}
}

// Deliver puts the result at a place named by the task's creation date and seq.
func (m *Memory) Deliver(ctx context.Context, req worker.DeliverRequest) (worker.DeliverOutcome, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	spec := req.Spec
	in, found := m.intents[spec.DeliveryDir]
	raw, _ := json.Marshal(spec.Result)
	switch {
	case ctx.Err() != nil:
		return worker.DeliverOutcome{}, ctx.Err()
	case m.down && found:
		return worker.DeliverOutcome{Failure: contract.FailureClassUnreconciled}, nil
	case m.down:
		return worker.DeliverOutcome{Failure: contract.FailureClassSpawnError}, nil
	case !found:
		in = intent{ref: place(spec), blob: digest(string(raw), spec.Title)}
	}
	if held, ok := m.places[in.ref]; found && (m.commits[in.commit] || held == in.blob) {
		return delivered(in, true), nil
	} else if ok && held != in.blob {
		return rejected(MemoryPathExists), nil
	}
	for range 4 {
		in.commit = digest(m.head, in.blob, in.ref)
		m.intents[spec.DeliveryDir] = in
		if m.advance > 0 {
			m.advance--
			m.move("another writer")
			continue
		}
		m.places[in.ref], m.head, m.commits[in.commit] = in.blob, in.commit, true
		m.writes++
		if m.cut {
			m.cut, m.down = false, true
			return worker.DeliverOutcome{Failure: contract.FailureClassUnreconciled}, nil
		}
		return delivered(in, false), nil
	}
	return rejected(MemoryPushRaced), nil
}

func (m *Memory) Aim(req worker.DeliverRequest) worker.DeliverRequest {
	req.Spec.Target, req.Spec.RepoID, req.Spec.Remote = "memory", "notes", "memory:notes"
	req.Repo = contract.JobReposElem{RepoID: "notes", Kind: contract.RepoKindPrimary, ClonePath: "/nonexistent/notes", MainBranch: "main"}
	return req
}

func (m *Memory) Writes() int           { m.mu.Lock(); defer m.mu.Unlock(); return m.writes }
func (m *Memory) Holds(ref string) bool { m.mu.Lock(); defer m.mu.Unlock(); return m.places[ref] != "" }
func (m *Memory) Advance(n int)         { m.mu.Lock(); defer m.mu.Unlock(); m.advance = n }
func (m *Memory) Raced() contract.Key   { return MemoryPushRaced }
func (m *Memory) Cut(down bool)         { m.mu.Lock(); defer m.mu.Unlock(); m.down = down }
func (m *Memory) CutAtWrite()           { m.mu.Lock(); defer m.mu.Unlock(); m.cut = true }

func (m *Memory) Occupy(_ *testing.T, req worker.DeliverRequest) contract.Key {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.places[place(req.Spec)] = digest("other content")
	m.move("occupy")
	return MemoryPathExists
}

func (m *Memory) move(why string) {
	m.head = digest(m.head, why)
	m.commits[m.head] = true
}

func place(spec contract.DeliverSpec) string {
	return "notes/" + string(spec.Created)[:10] + "-" + strconv.FormatInt(int64(spec.TaskSeq), 10) + ".md"
}

func delivered(in intent, recovered bool) worker.DeliverOutcome {
	return worker.DeliverOutcome{Delivered: &worker.Delivered{Ref: in.ref, Commit: contract.GitSHA(in.commit), Recovered: recovered,
		Detail: contract.DeliveryResultDetail{"blob": in.blob}}}
}

func rejected(why contract.Key) worker.DeliverOutcome {
	return worker.DeliverOutcome{Rejected: &worker.Rejected{Reason: why}}
}

func digest(parts ...string) string {
	h := sha1.New() //nolint:gosec // see the import
	for _, p := range parts {
		h.Write([]byte(p + "\x00"))
	}
	return hex.EncodeToString(h.Sum(nil))
}
