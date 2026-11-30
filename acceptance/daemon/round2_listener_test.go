package daemon_test

import (
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// K-61. The configured localhost must reach the TCP listener as a numeric
// loopback address, even when the resolver would send the bind elsewhere.
func TestServeNormalizesLocalhostBeforeTCPBind(t *testing.T) {
	binary := nonLoopbackLocalhostBinary(t)
	f := newFixture(t)
	address := configureTCP(t, f)
	_, port, err := net.SplitHostPort(address)
	must(t, err)
	f.cfg["server"].(document)["http_listen"].(document)["host"] = "localhost"
	f.writeConfig(t)

	p := start(t, binary, f)
	p.awaitUnix(t, f.socket)
	transport := &http.Transport{DisableKeepAlives: true}
	client := &http.Client{Transport: transport, Timeout: ioDeadline}
	for _, host := range []string{"127.0.0.1", "::1"} {
		url := "http://" + net.JoinHostPort(host, port) + "/v1/health"
		resp, err := request(t, t.Context(), client, http.MethodGet, url, "", nil)
		if err == nil {
			readDocument(t, "health", response(t, resp, nil, http.StatusOK))
			p.terminate(t)
			return
		}
	}
	t.Fatal("localhost published the Unix socket without serving health on either numeric TCP loopback address")
}

// Override resolution inside this binary so the fixture needs neither a
// privileged hosts-file edit nor a particular DNS or network configuration.
func nonLoopbackLocalhostBinary(t *testing.T) string {
	t.Helper()
	scratch := t.TempDir()
	cmd := exec.CommandContext(t.Context(), "go", "env", "GOROOT")
	cmd.Env = append(os.Environ(), "GOTOOLCHAIN=local")
	root, err := cmd.Output()
	must(t, err)
	lookup := filepath.Join(strings.TrimSpace(string(root)), "src", "net", "lookup.go")
	source := string(readFile(t, lookup))
	const signature = "func (r *Resolver) lookupIPAddr(ctx context.Context, network, host string) ([]IPAddr, error) {"
	if strings.Count(source, signature) != 1 {
		t.Fatal("resolver fixture needs updating for this Go toolchain's net.lookupIPAddr")
	}
	const override = `
	if host == "localhost" {
		return []IPAddr{{IP: ParseIP("192.0.2.1")}}, nil
	}
`
	backing := filepath.Join(scratch, "lookup.go")
	put(t, backing, []byte(strings.Replace(source, signature, signature+override, 1)))
	overlay := filepath.Join(scratch, "overlay.json")
	put(t, overlay, jsonBytes(t, struct{ Replace map[string]string }{map[string]string{lookup: backing}}))
	binary := filepath.Join(scratch, "faro")
	must(t, buildFaro(binary, "-overlay", overlay))
	return binary
}
