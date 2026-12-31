package daemon_test

import (
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/internal/fakebin"
)

const (
	spareImage = "localhost/faro-spare@sha256:eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"
	// spareCheckImage is that row's check_ref, the image its checks run.
	spareCheckImage = "localhost/faro-spare-check@sha256:ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff"
)

// imageFixture is a daemon fixture with a hostres broker, an image row no stage names, with a check_ref, beside the
// example's agent image, and a fake podman that logs each call and answers `image exists` with 1 for the ref in bin/missing.
func imageFixture(t *testing.T) (*fixture, []string) {
	t.Helper()
	f := newFixture(t)
	socket := filepath.Join(f.dir, "hostres.sock")
	credential := filepath.Join(f.dir, "state", "broker-credential")
	put(t, credential, []byte(fixtureTenantToken+"\n"))
	f.cfg["broker"] = "hostres"
	f.cfg["hostres"] = document{
		"endpoint": (&url.URL{Scheme: "unix", Path: socket}).String(), "contract": "hostres.v1",
		"tenant_token_file": credential, "sessions_file": filepath.Join(f.dir, "state", "hostres-sessions.json"),
		"session_ttl_s": 300, "timeout_s": 2, "alert_after_s": 120,
	}
	images := f.cfg["images"].(document)
	images["spare"] = document{"ref": spareImage, "check_ref": spareCheckImage}
	f.writeConfig(t)
	var refs []string
	for _, row := range images {
		for _, key := range []string{"ref", "check_ref"} {
			if ref, ok := row.(document)[key].(string); ok {
				refs = append(refs, ref)
			}
		}
	}
	bin := filepath.Join(f.dir, "bin")
	program := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> '" + bin + "/calls'\n" +
		"case \"$1\" in\n" +
		"  ps) printf '[]\\n';;\n" +
		"  image) [ \"$2\" = exists ] || exit 125\n" +
		"    missing=\n    [ -f '" + bin + "/missing' ] && read -r missing < '" + bin + "/missing'\n" +
		"    [ \"$3\" = \"$missing\" ] && exit 1\n    exit 0;;\n" +
		"  *) exit 125;;\nesac\n"
	must(t, fakebin.Write(filepath.Join(bin, "podman"), []byte(program), 0700))
	must(t, fakebin.Write(filepath.Join(bin, "hostres"), []byte("#!/bin/sh\nexit 97\n"), 0700))
	serveFixtureHostres(t, socket)
	return f, refs
}

func startWithBroker(t *testing.T, f *fixture) *child {
	t.Helper()
	return start(t, faroBinary, f, "DBUS_SESSION_BUS_ADDRESS=unix:path="+filepath.Join(f.dir, "no-user-bus.sock"))
}

// Every configured image, a row's ref and its check_ref, is probed by its digest-pinned ref on each start, named by a
// stage or not, before the daemon serves; one missing image refuses startup naming its key and ref, and no socket appears. Faro never pulls.
func TestServeVerifiesEveryConfiguredImage(t *testing.T) {
	t.Run("every image exists", func(t *testing.T) {
		f, refs := imageFixture(t)
		p := startWithBroker(t, f)
		p.awaitUnix(t, f.socket)
		p.terminate(t)
		calls := strings.Split(strings.TrimSpace(string(readFile(t, filepath.Join(f.dir, "bin", "calls")))), "\n")
		for _, ref := range refs {
			if n := strings.Count("\n"+strings.Join(calls, "\n")+"\n", "\nimage exists "+ref+"\n"); n != 1 {
				t.Errorf("%d probes of %s, want one; calls %q", n, ref, calls)
			}
		}
		if slices.ContainsFunc(calls, func(c string) bool { return strings.HasPrefix(c, "pull") || strings.Contains(c, " pull ") }) {
			t.Errorf("faro pulled an image: %q", calls)
		}
	})
	for name, missing := range map[string]string{"ref": spareImage, "check_ref": spareCheckImage} {
		t.Run("the "+name+" of a row no stage names is missing", func(t *testing.T) {
			f, _ := imageFixture(t)
			put(t, filepath.Join(f.dir, "bin", "missing"), []byte(missing+"\n"))
			got := startWithBroker(t, f).refuse(t, exitDeadline)
			if !strings.Contains(got, "spare") || !strings.Contains(got, missing) {
				t.Errorf("refusal does not name key spare and its %s:\n%s", name, got)
			}
			assertMissing(t, f.socket)
		})
	}
}
