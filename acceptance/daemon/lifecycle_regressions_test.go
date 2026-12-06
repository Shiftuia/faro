package daemon_test

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// K-63. A remote URL may select reads, but CLI create always targets the
// configured Unix socket, even when the remote bearer also permits submission.
func TestCLICreateUsesUnixWithRemoteURL(t *testing.T) {
	local, remote := newFixture(t), newFixture(t)
	address := configureTCP(t, remote)
	localDaemon, remoteDaemon := start(t, faroBinary, local), start(t, faroBinary, remote)
	for _, target := range []struct {
		process *child
		socket  string
	}{{localDaemon, local.socket}, {remoteDaemon, remote.socket}} {
		target.process.awaitUnix(t, target.socket)
		resp, err := request(t, t.Context(), unixClient(t, target.socket), http.MethodPost, "http://faro/v1/switches", "", pauseBody(t))
		response(t, resp, err, http.StatusOK)
	}

	env := []string{"FARO_URL=http://" + address, "FARO_TOKEN=" + writeCredential}
	body := jsonBytes(t, example[document](t, "task-spec.research"))
	out := local.cliOK(t, body, env, "task", "create")
	intake := decodeAs[*contract.IntakeResponse](t, "faro/api-write.v1#/$defs/intake_response", out)
	if !intake.Created {
		t.Fatal("CLI did not create a new task")
	}
	localList := readDocument(t, "task_list", local.cliOK(t, nil, nil, "task", "list", "--json")).(*contract.TaskList)
	if len(localList.Items) != 1 || localList.Items[0].ID != intake.TaskID {
		t.Errorf("task %s was absent from the configured Unix daemon", intake.TaskID)
	}
	remoteList := readDocument(t, "task_list", local.cliOK(t, nil, env, "task", "list", "--json")).(*contract.TaskList)
	if len(remoteList.Items) != 0 {
		t.Errorf("remote daemon's read CLI returned %d tasks, want zero", len(remoteList.Items))
	}
	remoteDaemon.terminate(t)
	localDaemon.terminate(t)
}

// K-63. On a fresh installation the very first health check can report disk
// space because startup has already established the private run root.
func TestServeCreatesRunRootBeforeHealth(t *testing.T) {
	f := newFixture(t)
	root := filepath.Join(f.dir, "runs")
	must(t, os.Remove(root))

	p := start(t, faroBinary, f)
	p.awaitUnix(t, f.socket)
	info, err := os.Lstat(root)
	if err != nil {
		t.Errorf("run root must exist before serving: %v", err)
	} else if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		t.Errorf("new run root must be a private directory, mode = %v", info.Mode())
	}
	resp, err := request(t, t.Context(), unixClient(t, f.socket), http.MethodGet, "http://faro/v1/health", "", nil)
	readDocument(t, "health", response(t, resp, err, http.StatusOK))
	p.terminate(t)
}

// K-63 and K-56. Both transports must stop admitting connections while an
// already admitted request on each transport still has a chance to finish.
func TestServeSIGTERMDrainsBothListeners(t *testing.T) {
	f := newFixture(t)
	address := configureTCP(t, f)
	p := start(t, faroBinary, f)
	p.awaitUnix(t, f.socket)

	unixBody := pauseBody(t)
	tcpBody := jsonBytes(t, example[document](t, "task-spec.research"))
	finishUnix := holdWrite(t, "unix", f.socket, "/v1/switches", "", unixBody)
	finishTCP := holdWrite(t, "tcp", address, "/v1/tasks", "Bearer "+writeCredential, tcpBody)
	must(t, p.cmd.Process.Signal(syscall.SIGTERM))
	waitForClosedListeners(t, f.socket, address)

	t.Run("unix", func(t *testing.T) {
		decodeAs[*contract.Accepted](t, "faro/api-write.v1#/$defs/accepted", finishUnix(t, http.StatusOK))
	})
	t.Run("tcp", func(t *testing.T) {
		decodeAs[*contract.IntakeResponse](t, "faro/api-write.v1#/$defs/intake_response", finishTCP(t, http.StatusCreated))
	})
	must(t, p.exit(t, exitDeadline))
}

func holdWrite(t *testing.T, network, address, target, authorization string, body []byte) func(*testing.T, int) []byte {
	t.Helper()
	dial := net.Dialer{Timeout: ioDeadline}
	conn, err := dial.DialContext(t.Context(), network, address)
	must(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	must(t, conn.SetDeadline(time.Now().Add(ioDeadline)))
	_, err = fmt.Fprintf(conn, "POST %s HTTP/1.1\r\nHost: faro\r\nContent-Type: application/json\r\nContent-Length: %d\r\nExpect: 100-continue\r\n", target, len(body))
	must(t, err)
	if authorization != "" {
		_, err = fmt.Fprintf(conn, "Authorization: %s\r\n", authorization)
		must(t, err)
	}
	_, err = fmt.Fprint(conn, "\r\n")
	must(t, err)

	reader := bufio.NewReader(conn)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://faro"+target, nil)
	must(t, err)
	interim, err := http.ReadResponse(reader, req)
	must(t, err)
	must(t, interim.Body.Close())
	if interim.StatusCode != http.StatusContinue {
		t.Fatalf("%s handler did not begin reading the body: HTTP %d", network, interim.StatusCode)
	}
	return func(t *testing.T, want int) []byte {
		t.Helper()
		must(t, conn.SetDeadline(time.Now().Add(ioDeadline)))
		if _, err := conn.Write(body); err != nil {
			t.Fatalf("%s request lost before both listeners stopped admitting connections: %v", network, err)
		}
		resp, err := http.ReadResponse(reader, req)
		if err != nil {
			t.Fatalf("%s request lost before both listeners stopped admitting connections: %v", network, err)
		}
		return response(t, resp, nil, want)
	}
}

// K-63 and K-56. A failed TCP bind must leave a pre-existing Unix socket at
// its original inode. This exposes early Unix replacement even after cleanup.
func TestServeTCPBindFailurePreservesStaleSocket(t *testing.T) {
	f := newFixture(t)
	var listen net.ListenConfig
	reserved, err := listen.Listen(t.Context(), "tcp4", "127.0.0.1:0")
	must(t, err)
	t.Cleanup(func() { _ = reserved.Close() })
	f.cfg["server"].(document)["http_listen"] = document{"host": "127.0.0.1", "port": reserved.Addr().(*net.TCPAddr).Port}
	f.writeConfig(t)
	stale := staleSocket(t, f.socket)

	diagnostic := start(t, faroBinary, f).refuse(t, exitDeadline)
	if !strings.Contains(diagnostic, reserved.Addr().String()) && !strings.Contains(strings.ToLower(diagnostic), "address already in use") {
		t.Errorf("expected a TCP bind refusal, got:\n%s", diagnostic)
	}
	sameSocket(t, f.socket, stale)
}

func waitForClosedListeners(t *testing.T, socket, address string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), exitDeadline)
	defer cancel()
	poll := time.NewTicker(15 * time.Millisecond)
	defer poll.Stop()
	for _, target := range []struct{ network, address string }{{"unix", socket}, {"tcp", address}} {
		for {
			var dial net.Dialer
			conn, err := dial.DialContext(ctx, target.network, target.address)
			if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED) {
				break
			}
			must(t, err)
			must(t, conn.Close())
			select {
			case <-ctx.Done():
				t.Fatalf("%s listener did not stop admitting connections: %v", target.network, ctx.Err())
			case <-poll.C:
			}
		}
	}
}
