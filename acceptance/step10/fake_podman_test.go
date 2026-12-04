package step10_test

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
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
	must(t, os.WriteFile(executable, []byte(wrapper), 0700))

	// A missing or misconfigured fake cannot resolve a real host agent or runtime.
	t.Setenv("PATH", root)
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

func TestStep10PodmanFixture(t *testing.T) {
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

func fakePodmanCall(root string, args []string) error {
	log, err := os.OpenFile(filepath.Join(root, "calls"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	encodeErr := json.NewEncoder(log).Encode(args)
	if err := log.Close(); err != nil {
		return err
	}
	if encodeErr != nil {
		return encodeErr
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
		return inspectFakeContainer(root, args[len(args)-1])
	case "rm", "stop", "kill":
		return removeFakeContainer(root, args)
	case "run", "create", "start":
		return startFakeContainer(root, verb, args)
	case "exec":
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

func fakeAgentTurn(root string, args []string) error {
	name, err := os.ReadFile(filepath.Join(root, "running"))
	if err != nil || len(name) == 0 || !slices.ContainsFunc(args, func(arg string) bool {
		return matchesFakeContainer(string(name), arg)
	}) {
		return fmt.Errorf("agent turn did not target the live fixture container")
	}
	if err := fakeProxyProbe(root); err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(root, "mutation")); err == nil {
		if err := fakeMutate(root); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(root, "mutation-applied"), nil, 0600); err != nil {
			return err
		}
	}
	if err := fakeTranscript(root); err != nil {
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

// fakeProxyProbe stands in for the CLI inside the container reaching the model
// API: when the test names a socket in proxy-probe, it sends one CONNECT per
// line of proxy-probe-targets through that socket and records each answer's
// status code, or "unreachable", in proxy-probe-results.
func fakeProxyProbe(root string) error {
	socket, err := os.ReadFile(filepath.Join(root, "proxy-probe"))
	if os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	targets, err := os.ReadFile(filepath.Join(root, "proxy-probe-targets"))
	if err != nil {
		return err
	}
	var results strings.Builder
	for target := range strings.FieldsSeq(string(targets)) {
		results.WriteString(target + " " + connectStatus(string(socket), target) + "\n")
	}
	return os.WriteFile(filepath.Join(root, "proxy-probe-results"), []byte(results.String()), 0600)
}

func connectStatus(socket, target string) string {
	// The socket's own path can exceed a Unix socket address; its open
	// directory's /proc descriptor keeps the dialled address short.
	dir, err := os.Open(filepath.Dir(socket))
	if err != nil {
		return "unreachable"
	}
	defer func() { _ = dir.Close() }()
	address := fmt.Sprintf("/proc/self/fd/%d/%s", dir.Fd(), filepath.Base(socket))
	conn, err := net.DialTimeout("unix", address, fakeLiveBound())
	if err != nil {
		return "unreachable"
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(fakeLiveBound()))
	if _, err := fmt.Fprintf(conn, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", target, target); err != nil {
		return "unreachable"
	}
	reply, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: http.MethodConnect})
	if err != nil {
		return "unreachable"
	}
	_ = reply.Body.Close()
	return strconv.Itoa(reply.StatusCode)
}
