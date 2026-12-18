package step10_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/livewait"
	"github.com/Shiftuia/faro/internal/fakebin"
)

const fakeDirEnv = "FARO_STEP10_FAKE_PODMAN_DIR"

var errNoContainer = errors.New("no such container")

// fakeLiveBound is the shared liveness bound inside the fake podman process,
// which has no test to fail; a bad override falls back to the default.
func fakeLiveBound() time.Duration {
	if bound, err := livewait.FromEnv(); err == nil {
		return bound
	}
	return livewait.DefaultSeconds * time.Second
}

type fakePodman struct {
	root, executable string
}

func newFakePodman(t *testing.T) fakePodman {
	t.Helper()
	root := shortDir(t)
	executable := filepath.Join(root, "podman")
	binary, err := os.Executable()
	must(t, err)
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'" }
	wrapper := "#!/bin/sh\n" + fakeDirEnv + "=" + quote(root) +
		" exec " + quote(binary) + " -test.run=TestStep10PodmanFixture -- \"$@\"\n"
	must(t, fakebin.Write(executable, []byte(wrapper), 0700))
	// The adapter reaches this fake by its path (containerSettings.executable) and never by PATH, which TestMain
	// leaves holding the host's git alone, so tests sharing the process can run in parallel.
	f := fakePodman{root: root, executable: executable}
	f.put(t, "inventory", "[]")
	f.put(t, "info", `{"host":{"security":{"rootless":true},"ociRuntime":{"name":"crun"},"cgroupVersion":"v2"}}`)
	return f
}

func (f fakePodman) put(t *testing.T, name, content string) {
	t.Helper()
	must(t, os.WriteFile(filepath.Join(f.root, name), []byte(content), 0600))
}

func (f fakePodman) calls(t *testing.T) [][]string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(f.root, "calls"))
	if os.IsNotExist(err) {
		return nil
	}
	must(t, err)
	if len(raw) == 0 {
		return nil
	}
	var out [][]string
	for line := range strings.SplitSeq(strings.TrimSpace(string(raw)), "\n") {
		var args []string
		must(t, json.Unmarshal([]byte(line), &args))
		out = append(out, args)
	}
	return out
}

// environs is every podman call with the environment it ran with, in call order.
func (f fakePodman) environs(t *testing.T) []environCall {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(f.root, "environs"))
	if os.IsNotExist(err) {
		return nil
	}
	must(t, err)
	var out []environCall
	for line := range strings.SplitSeq(strings.TrimSpace(string(raw)), "\n") {
		var call environCall
		must(t, json.Unmarshal([]byte(line), &call))
		out = append(out, call)
	}
	return out
}

func TestStep10PodmanFixture(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("Linux container command fixture")
	}
	at := slices.Index(os.Args, "--")
	root := os.Getenv(fakeDirEnv)
	if at < 0 || root == "" {
		f := newFakePodman(t)
		cmd := exec.CommandContext(withTimeout(t), f.executable, "info", "--format", "json")
		out, err := cmd.Output()
		must(t, err)
		if !json.Valid(out) || len(f.calls(t)) != 1 {
			t.Fatalf("fake executable did not record its info call and return JSON: %q", out)
		}
		run := func(args ...string) error {
			return exec.CommandContext(withTimeout(t), f.executable, args...).Run()
		}
		if err := run("rm", "-f", "absent"); err == nil {
			t.Fatal("fake removed an absent container without --ignore")
		}
		must(t, run("rm", "-f", "--ignore", "absent"))
		f.put(t, "running", "present")
		must(t, run("rm", "-f", "present"))
		if err := run("rm", "-f", "present"); err == nil {
			t.Fatal("fake still has the removed container")
		}
		return
	}
	args := os.Args[at+1:]
	if err := fakePodmanCall(root, args); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		if errors.Is(err, errNoContainer) {
			os.Exit(1)
		}
		os.Exit(125)
	}
	os.Exit(0)
}

// environCall is one podman call with the environment it ran with, the fake's own variable left out.
type environCall struct {
	Args []string `json:"args"`
	Env  []string `json:"env"`
}

func appendJSONLine(path string, value any) error {
	log, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	encodeErr := json.NewEncoder(log).Encode(value)
	if err := log.Close(); err != nil {
		return err
	}
	return encodeErr
}

func fakePodmanCall(root string, args []string) error {
	if err := appendJSONLine(filepath.Join(root, "calls"), args); err != nil {
		return err
	}
	env := slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, fakeDirEnv+"=") })
	if err := appendJSONLine(filepath.Join(root, "environs"), environCall{Args: args, Env: env}); err != nil {
		return err
	}
	if len(args) == 0 {
		return fmt.Errorf("fixture called without a command")
	}
	verb := args[0]
	if verb == "container" && len(args) > 1 {
		verb, args = args[1], args[1:]
	}
	// unconfirmed-close: once a turn has run, nothing can confirm or bring about the container's end, as when
	// Podman times out; never an answer that the container is absent.
	if _, err := os.Stat(filepath.Join(root, "turned")); err == nil && slices.Contains([]string{"inspect", "exists", "rm", "stop", "kill"}, verb) {
		return fmt.Errorf("fixture: podman %s timed out", verb)
	}
	switch verb {
	case "info":
		return fakeOutput(root, "info")
	case "ps", "list":
		if !slices.Contains(args, "--all") && !slices.Contains(args, "-a") {
			_, err := fmt.Fprintln(os.Stdout, "[]")
			return err
		}
		return fakeOutput(root, "inventory")
	case "inspect":
		// inspect-absent: inspect exits 1 as for no such container, while "container exists" still finds it.
		if _, err := os.Stat(filepath.Join(root, "inspect-absent")); err == nil {
			return errNoContainer
		}
		return inspectFakeContainer(root, args[len(args)-1])
	case "exists":
		// exists-fails: "container exists" answers neither present (0) nor absent (1).
		if _, err := os.Stat(filepath.Join(root, "exists-fails")); err == nil {
			return errors.New("fixture: podman container exists failed")
		}
		return inspectFakeContainer(root, args[len(args)-1])
	case "rm", "stop", "kill":
		return removeFakeContainer(root, args)
	case "run", "create", "start":
		return startFakeContainer(root, verb, args)
	case "exec":
		if slices.Contains(args, "openspec") {
			return fakeOpenSpecArchive(root, args)
		}
		if slices.Contains(args, checkArgv[0]) {
			return fakeCheckCommand(root, args)
		}
		if err := fakeAgentTurn(root, args); err != nil {
			return err
		}
		if _, err := os.Stat(filepath.Join(root, "unconfirmed-close")); err == nil {
			return os.WriteFile(filepath.Join(root, "turned"), nil, 0600)
		}
		return nil
	case "version", "--version":
		_, err := fmt.Fprintln(os.Stdout, "podman version 5.7.0")
		return err
	default:
		return fmt.Errorf("unexpected fake Podman command %q", verb)
	}
}

func inspectFakeContainer(root, target string) error {
	inventory, err := fakeListings(root, "inspect-inventory")
	if os.IsNotExist(err) {
		inventory, err = fakeListings(root, "inventory")
	}
	if err != nil {
		return err
	}
	for _, entry := range inventory {
		if entry.ID == target || slices.Contains(entry.Names, target) {
			return json.NewEncoder(os.Stdout).Encode([]containerInspection{inspectListing(entry)})
		}
	}
	if running, err := os.ReadFile(filepath.Join(root, "running")); err != nil || !matchesFakeContainer(string(running), target) {
		return errNoContainer
	}
	if _, err := os.Stat(filepath.Join(root, "inspection")); err == nil {
		return fakeOutput(root, "inspection")
	}
	return fakeOutput(root, "created-inspection")
}

func fakeListings(root, file string) ([]listing, error) {
	raw, err := os.ReadFile(filepath.Join(root, file))
	if err != nil {
		return nil, err
	}
	var listed []listing
	err = json.Unmarshal(raw, &listed)
	return listed, err
}

func removeFakeContainer(root string, args []string) error {
	if _, err := os.Stat(filepath.Join(root, "refuse-rm")); err == nil {
		return fmt.Errorf("fixture refused to remove container")
	}
	// rm-noop: the removal answers success and removes nothing.
	if _, err := os.Stat(filepath.Join(root, "rm-noop")); err == nil {
		return nil
	}
	target := args[len(args)-1]
	for _, file := range []string{"running", "created"} {
		path := filepath.Join(root, file)
		if name, err := os.ReadFile(path); err == nil && matchesFakeContainer(string(name), target) {
			if file == "running" {
				if err := os.Remove(filepath.Join(root, "in-container-process")); err != nil && !os.IsNotExist(err) {
					return err
				}
			}
			return os.Remove(path)
		}
	}
	listed, err := fakeListings(root, "inventory")
	if err != nil {
		return err
	}
	kept := slices.DeleteFunc(listed, func(entry listing) bool {
		return entry.ID == target || slices.Contains(entry.Names, target)
	})
	if len(kept) < len(listed) {
		raw, err := json.Marshal(kept)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(root, "inventory"), raw, 0600)
	}
	if slices.Contains(args, "--ignore") || option(args, "--ignore") == "true" {
		return nil
	}
	return errNoContainer
}

func startFakeContainer(root, verb string, args []string) error {
	name := option(args, "--name")
	if verb == "start" {
		if _, err := os.Stat(filepath.Join(root, "refuse-start")); err == nil {
			return errors.New("fixture refused attached start")
		}
		created, err := os.ReadFile(filepath.Join(root, "created"))
		if err != nil || !matchesFakeContainer(string(created), args[len(args)-1]) {
			return errNoContainer
		}
		name = string(created)
		if err := os.Remove(filepath.Join(root, "created")); err != nil {
			return err
		}
	} else if err := writeFakeInspection(root, name, args); err != nil {
		return err
	}
	if verb == "create" {
		if err := os.WriteFile(filepath.Join(root, "created"), []byte(name), 0600); err != nil {
			return err
		}
		_, err := fmt.Fprintln(os.Stdout, fakeContainerID(name))
		return err
	}
	if err := os.WriteFile(filepath.Join(root, "running"), []byte(name), 0600); err != nil {
		return err
	}
	if slices.Contains(args, "--detach") || slices.Contains(args, "-d") ||
		(verb == "start" && !slices.Contains(args, "--attach") && !slices.Contains(args, "-a")) {
		_, err := fmt.Fprintln(os.Stdout, name)
		return err
	}
	timeout := time.NewTimer(fakeLiveBound())
	defer timeout.Stop()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-timeout.C:
			return fmt.Errorf("fixture container was never reaped")
		case <-tick.C:
			if _, err := os.Stat(filepath.Join(root, "running")); os.IsNotExist(err) {
				return nil
			}
		}
	}
}

// turnLeft is what a turn-leaves turn writes into its working directory.
const turnLeft = "<!-- the turn's composition -->\n"

func fakeAgentTurn(root string, args []string) error {
	name, err := os.ReadFile(filepath.Join(root, "running"))
	if err != nil || len(name) == 0 || !slices.ContainsFunc(args, func(arg string) bool {
		return matchesFakeContainer(string(name), arg)
	}) {
		return fmt.Errorf("agent turn did not target the live fixture container")
	}
	if err := fakeTranscript(root); err != nil {
		return err
	}
	if err := snapshotMCPConfig(root, args); err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(root, "detach-turn")); err == nil {
		// Like a real Podman exec client, this process can die without
		// changing the lifecycle of the process the container started.
		if err := os.WriteFile(filepath.Join(root, "in-container-process"), nil, 0600); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(root, "turn-started"), nil, 0600); err != nil {
			return err
		}
	}
	// turn-leaves: the turn leaves a file of that name in its working directory, as an agent writing its work.
	if name, err := os.ReadFile(filepath.Join(root, "turn-leaves")); err == nil {
		if err := os.WriteFile(filepath.Join(option(args, "--workdir"), string(name)), []byte(turnLeft), 0o600); err != nil {
			return err
		}
	}
	turn := "turn-" + strconv.FormatBool(option(args, "--resume") != "")
	stream, err := os.Open(filepath.Join(root, turn))
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(os.Stdout, stream)
	if err := errors.Join(copyErr, stream.Close()); err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(root, "stderr")); err == nil {
		body, err := os.ReadFile(filepath.Join(root, "stderr"))
		if err != nil {
			return err
		}
		if _, err = os.Stderr.Write(body); err != nil {
			return err
		}
	}
	if action, err := os.ReadFile(filepath.Join(root, "hold-turn")); err == nil {
		delay, err := time.ParseDuration(string(action))
		if err != nil {
			return err
		}
		time.Sleep(delay) //nolint:forbidigo // the fake podman process holds its turn for a real duration
	}
	if status, err := os.ReadFile(filepath.Join(root, "exit-code")); err == nil {
		code, err := strconv.Atoi(string(status))
		if err != nil {
			return err
		}
		os.Exit(code)
	}
	return nil
}

// fakeCheckCommand stands in for a repo's check inside the live container: it writes check-stderr to stderr, then
// check-stdout to stdout; with check-hang it runs until its container is removed or it is killed; otherwise it
// exits with check-exit, 0 when absent.
func fakeCheckCommand(root string, args []string) error {
	name, err := os.ReadFile(filepath.Join(root, "running"))
	if err != nil || len(name) == 0 || !slices.ContainsFunc(args, func(arg string) bool {
		return matchesFakeContainer(string(name), arg)
	}) {
		return fmt.Errorf("check command did not target the live fixture container")
	}
	if err := fakeCheckSideEffects(root, option(args, "--workdir")); err != nil {
		return err
	}
	for _, stream := range []struct {
		file string
		out  *os.File
	}{{"check-stderr", os.Stderr}, {"check-stdout", os.Stdout}} {
		body, err := os.ReadFile(filepath.Join(root, stream.file))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		if _, err := stream.out.Write(body); err != nil {
			return err
		}
	}
	if _, err := os.Stat(filepath.Join(root, "check-hang")); err == nil {
		timeout := time.NewTimer(fakeLiveBound())
		defer timeout.Stop()
		tick := time.NewTicker(10 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-timeout.C:
				return errors.New("fixture check was never ended")
			case <-tick.C:
				if _, err := os.Stat(filepath.Join(root, "running")); os.IsNotExist(err) {
					os.Exit(137)
				}
			}
		}
	}
	if status, err := os.ReadFile(filepath.Join(root, "check-exit")); err == nil {
		code, err := strconv.Atoi(string(status))
		if err != nil {
			return err
		}
		os.Exit(code)
	}
	return nil
}

func fakeTranscript(root string) error {
	path, err := os.ReadFile(filepath.Join(root, "transcript-path"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	file, err := os.OpenFile(string(path), os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return err
	}
	body, err := os.ReadFile(filepath.Join(root, "transcript-append"))
	if err != nil {
		return errors.Join(err, file.Close())
	}
	_, err = file.Write(body)
	return errors.Join(err, file.Close())
}

func matchesFakeContainer(name, target string) bool {
	return target == name || target == fakeContainerID(name)
}

func fakeContainerID(name string) string {
	hex := strings.TrimPrefix(name, "faro-")
	return hex + hex
}

func writeFakeInspection(root, name string, args []string) error {
	entry := listing{ID: fakeContainerID(name), Names: []string{name}, Labels: map[string]string{}}
	for _, flag := range []string{"--label", "-l"} {
		for _, value := range values(args, flag) {
			key, value, _ := strings.Cut(value, "=")
			entry.Labels[key] = value
		}
	}
	inspected := inspectListing(entry)
	inspected.State.Pid, inspected.State.Running = 4242, true
	raw, err := json.Marshal([]containerInspection{inspected})
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(root, "created-inspection"), raw, 0600)
}

func fakeOutput(root, name string) error {
	raw, err := os.ReadFile(filepath.Join(root, name))
	if err != nil {
		return err
	}
	_, err = os.Stdout.Write(raw)
	return err
}

// mcpSnapshot is what a turn's --mcp-config named while the turn ran: the file's mode and bytes, read from the host
// at the path the turn names (the run's CLI directory is mounted at its own path), or why it could not be read.
type mcpSnapshot struct {
	Path  string      `json:"path"`
	Mode  os.FileMode `json:"mode"`
	Body  string      `json:"body"`
	Error string      `json:"error,omitempty"`
}

// snapshotMCPConfig appends to mcp-configs one snapshot per agent turn whose argv names --mcp-config, as the CLI
// would read it at that moment.
func snapshotMCPConfig(root string, args []string) error {
	path := option(args, "--mcp-config")
	if path == "" {
		return nil
	}
	snap := mcpSnapshot{Path: path}
	if info, err := os.Lstat(path); err != nil {
		snap.Error = err.Error()
	} else if body, err := os.ReadFile(path); err != nil {
		snap.Error = err.Error()
	} else {
		snap.Mode, snap.Body = info.Mode(), string(body)
	}
	return appendJSONLine(filepath.Join(root, "mcp-configs"), snap)
}

// mcpConfigs are the snapshots of every turn that named --mcp-config, in turn order.
func (f fakePodman) mcpConfigs(t *testing.T) []mcpSnapshot {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(f.root, "mcp-configs"))
	if os.IsNotExist(err) {
		return nil
	}
	must(t, err)
	var out []mcpSnapshot
	for line := range strings.SplitSeq(strings.TrimSpace(string(raw)), "\n") {
		var snap mcpSnapshot
		must(t, json.Unmarshal([]byte(line), &snap))
		out = append(out, snap)
	}
	return out
}

func option(argv []string, key string) string {
	for i, arg := range argv {
		if arg == key && i+1 < len(argv) {
			return argv[i+1]
		}
		if value, ok := strings.CutPrefix(arg, key+"="); ok {
			return value
		}
	}
	return ""
}

// fakeCheckSideEffects is what a check does besides its output: with check-writes it leaves that slash path in its
// working directory, as a build artifact; with check-moves-main (a clone of the repo's remote, one shot) the owner
// appends a line to racer.txt on the remote's current main in that clone, so each shot is a new commit, and pushes it
// to the remote while the check runs.
func fakeCheckSideEffects(root, workdir string) error {
	if rel, err := os.ReadFile(filepath.Join(root, "check-writes")); err == nil {
		path := filepath.Join(workdir, filepath.FromSlash(string(rel)))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(path, []byte("check artifact\n"), 0o644); err != nil {
			return err
		}
	}
	hook := filepath.Join(root, "check-moves-main")
	repo, err := os.ReadFile(hook)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := os.Remove(hook); err != nil {
		return err
	}
	dir := string(repo)
	gitIn := func(args ...string) error {
		cmd := exec.Command(filepath.Join(root, "git"), append([]string{"-c", "core.hooksPath=/dev/null",
			"-c", "user.name=Racer", "-c", "user.email=racer@example.invalid", "-c", "commit.gpgsign=false"}, args...)...)
		cmd.Dir = dir
		cmd.Env = []string{"PATH=" + root, "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("fixture racer: git %v: %w: %s", args, err, out)
		}
		return nil
	}
	for _, args := range [][]string{{"fetch", "-q", "origin"}, {"reset", "-q", "--hard", "origin/main"}} {
		if err := gitIn(args...); err != nil {
			return err
		}
	}
	racer, err := os.OpenFile(filepath.Join(dir, "racer.txt"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, err = racer.WriteString("landed while the check ran\n")
	if cerr := racer.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	for _, args := range [][]string{{"add", "racer.txt"}, {"commit", "-qm", "another landing"}, {"push", "-q", "origin", "HEAD:refs/heads/main"}} {
		if err := gitIn(args...); err != nil {
			return err
		}
	}
	return nil
}

// fakeOpenSpecArchive stands in for `openspec archive <id> -y` inside the live container, in its working directory:
// each capability's delta in change <id> becomes that capability's spec, and the change folder moves into the changes
// archive folder as 2026-12-07-<id>, as the real command leaves it. Any other openspec argv, or a change that does not
// exist, exits 1.
func fakeOpenSpecArchive(root string, args []string) error {
	name, err := os.ReadFile(filepath.Join(root, "running"))
	if err != nil || len(name) == 0 || !slices.ContainsFunc(args, func(arg string) bool {
		return matchesFakeContainer(string(name), arg)
	}) {
		return fmt.Errorf("openspec did not target the live fixture container")
	}
	at := slices.Index(args, "openspec")
	tail := args[at:]
	if len(tail) != 4 || tail[1] != "archive" || tail[3] != "-y" {
		_, _ = fmt.Fprintf(os.Stderr, "fixture openspec: unexpected argv %q\n", tail)
		os.Exit(1)
	}
	workdir := option(args, "--workdir")
	change := filepath.Join(workdir, "openspec", "changes", tail[2])
	if info, err := os.Stat(change); err != nil || !info.IsDir() {
		_, _ = fmt.Fprintf(os.Stderr, "fixture openspec: no change %q\n", tail[2])
		os.Exit(1)
	}
	deltas, err := os.ReadDir(filepath.Join(change, "specs"))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	for _, d := range deltas {
		body, err := os.ReadFile(filepath.Join(change, "specs", d.Name(), "spec.md"))
		if err != nil {
			return err
		}
		spec := filepath.Join(workdir, "openspec", "specs", d.Name(), "spec.md")
		if err := os.MkdirAll(filepath.Dir(spec), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(spec, body, 0o644); err != nil {
			return err
		}
	}
	archive := filepath.Join(workdir, "openspec", "changes", "archive")
	if err := os.MkdirAll(archive, 0o755); err != nil {
		return err
	}
	_, err = fmt.Fprintf(os.Stdout, "Change '%s' archived as '2026-12-07-%s'.\n", tail[2], tail[2])
	return errors.Join(err, os.Rename(change, filepath.Join(archive, "2026-12-07-"+tail[2])))
}
