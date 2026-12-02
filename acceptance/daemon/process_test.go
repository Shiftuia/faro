package daemon_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/livewait"
)

// Every real-time wait in this suite only bounds liveness: a start, an exit or
// one I/O step. The names keep the call sites readable; runSuite gives all of
// them the shared livewait bound.
var startDeadline, exitDeadline, ioDeadline time.Duration

var faroBinary string

func TestMain(m *testing.M) {
	os.Exit(runSuite(m))
}

func runSuite(m *testing.M) int {
	bound, err := livewait.FromEnv()
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		return 1
	}
	startDeadline, exitDeadline, ioDeadline = bound, bound, bound
	dir, err := os.MkdirTemp("", "faro-daemon-build-")
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer func() { _ = os.RemoveAll(dir) }()
	faroBinary = filepath.Join(dir, "faro")
	if err := buildFaro(faroBinary); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return m.Run()
}

func buildFaro(binary string, flags ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	args := append([]string{"build", "-o", binary}, flags...)
	cmd := exec.CommandContext(ctx, "go", append(args, "./cmd/faro")...)
	cmd.Dir = "../.."
	cmd.Env = append(os.Environ(), "GOPROXY=off", "GOWORK=off", "GOTOOLCHAIN=local", "CGO_ENABLED=0")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("build faro: %w\n%s", err, out)
	}
	return nil
}

func foreignPeerBinary(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs("../..")
	must(t, err)
	scratch := t.TempDir()
	backing, err := filepath.Abs("testdata/foreign_peer.go")
	must(t, err)
	overlay := filepath.Join(scratch, "overlay.json")
	put(t, overlay, jsonBytes(t, struct{ Replace map[string]string }{map[string]string{
		filepath.Join(root, "cmd", "faro", "zz_acceptance_foreign_peer.go"): backing,
	}}))
	binary := filepath.Join(scratch, "faro")
	must(t, buildFaro(binary, "-overlay", overlay))
	return binary
}

type child struct {
	cmd    *exec.Cmd
	output bytes.Buffer
	done   chan struct{}
	err    error
}

func command(ctx context.Context, binary string, f *fixture, env []string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Dir = f.dir
	cmd.Env = append([]string{"PATH=" + filepath.Join(f.dir, "bin"), "FARO_CONFIG=" + f.configPath, "TMPDIR=" + os.TempDir()}, env...)
	cmd.WaitDelay = time.Second
	return cmd
}

func start(t *testing.T, binary string, f *fixture, env ...string) *child {
	t.Helper()
	p := &child{cmd: command(t.Context(), binary, f, env, "serve"), done: make(chan struct{})}
	p.cmd.Stdout, p.cmd.Stderr = &p.output, &p.output
	must(t, p.cmd.Start())
	go func() {
		p.err = p.cmd.Wait()
		close(p.done)
	}()
	t.Cleanup(func() {
		select {
		case <-p.done:
		default:
			_ = p.cmd.Process.Kill()
			<-p.done
		}
	})
	return p
}

func (p *child) exit(t *testing.T, within time.Duration) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), within)
	defer cancel()
	select {
	case <-p.done:
		return p.err
	case <-ctx.Done():
		t.Fatalf("faro serve must exit within %s", within)
		return nil
	}
}

func (p *child) refuse(t *testing.T, within time.Duration) string {
	t.Helper()
	err := p.exit(t, within)
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() <= 0 {
		t.Fatalf("faro serve must refuse with a normal nonzero exit, got %v\n%s", err, redact(p.output.String()))
	}
	return redact(p.output.String())
}

func (p *child) terminate(t *testing.T) {
	t.Helper()
	must(t, p.cmd.Process.Signal(syscall.SIGTERM))
	if err := p.exit(t, exitDeadline); err != nil {
		t.Fatalf("SIGTERM must shut down gracefully: %v\n%s", err, redact(p.output.String()))
	}
}

// Recheck the condition until it is observable or the process exits. The timer
// bounds a failure and the polling interval says nothing about startup speed.
func (p *child) await(t *testing.T, description string, probe func(context.Context) bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), startDeadline)
	defer cancel()
	tick := time.NewTicker(15 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-p.done:
			t.Fatalf("faro serve exited before %s: %v\n%s", description, p.err, redact(p.output.String()))
		case <-ctx.Done():
			t.Fatalf("timed out waiting for %s", description)
		default:
		}
		if probe(ctx) {
			return
		}
		select {
		case <-p.done:
		case <-ctx.Done():
		case <-tick.C:
		}
	}
}

func (f *fixture) cli(t *testing.T, stdin []byte, env []string, args ...string) ([]byte, string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), exitDeadline)
	defer cancel()
	cmd := command(ctx, faroBinary, f, env, args...)
	cmd.Stdin = bytes.NewReader(stdin)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if ctx.Err() != nil {
		t.Fatalf("faro %v did not exit: %v", args, ctx.Err())
	}
	return out, redact(stderr.String()), err
}

func (f *fixture) cliOK(t *testing.T, stdin []byte, env []string, args ...string) []byte {
	t.Helper()
	out, stderr, err := f.cli(t, stdin, env, args...)
	if err != nil {
		t.Fatalf("faro %v: %v\n%s", args, err, stderr)
	}
	return out
}

func redact(s string) string {
	return strings.NewReplacer(readCredential, "[redacted]", writeCredential, "[redacted]", unknownCredential, "[redacted]").Replace(s)
}

func unixClient(t *testing.T, path string) *http.Client {
	t.Helper()
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var dialer net.Dialer
			return dialer.DialContext(ctx, "unix", path)
		},
		DisableKeepAlives: true,
	}
	t.Cleanup(transport.CloseIdleConnections)
	return &http.Client{Transport: transport, Timeout: ioDeadline}
}

func request(t *testing.T, ctx context.Context, client *http.Client, method, target, credential string, body []byte) (*http.Response, error) {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(body))
	must(t, err)
	req.Header.Set("Content-Type", "application/json")
	if credential != "" {
		req.Header.Set("Authorization", "Bearer "+credential)
	}
	return client.Do(req)
}

func response(t *testing.T, resp *http.Response, err error, want int) []byte {
	t.Helper()
	must(t, err)
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	must(t, err)
	if resp.StatusCode != want {
		t.Fatalf("%s %s: status %d, want %d\n%s", resp.Request.Method, resp.Request.URL.Path, resp.StatusCode, want, redact(string(body)))
	}
	return body
}

func requireDiagnosticCode(t *testing.T, diagnostic, code string) {
	t.Helper()
	// Both structured slog formats and a CLI-style code prefix carry a stable
	// code. Do not mistake an arbitrary occurrence in a free-form message for it.
	for line := range strings.SplitSeq(diagnostic, "\n") {
		var record struct{ Code string }
		if json.Unmarshal([]byte(line), &record) == nil && record.Code == code {
			return
		}
		for field := range strings.FieldsSeq(line) {
			if field == "code="+code || field == "code=\""+code+"\"" || field == code+":" {
				return
			}
		}
	}
	t.Errorf("expected typed diagnostic %q, got:\n%s", code, diagnostic)
}
