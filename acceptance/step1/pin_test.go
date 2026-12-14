package acceptance_test

// The hostres pin, checked both ways:
//   - the pin itself: contracts/hostres/v1 equals PIN.json, PIN.json names the re-pinned commit, and go.mod
//     requires the hostres module at that same commit with no replace;
//   - vendored = upstream: the vendored files equal the pinned hostres module's contracts/v1, byte for byte, in both
//     directions (no file missing, extra or changed);
//   - fixtures: every hostres fixture is strict against the pin;
// The adapter transport suite checks outbound requests and inbound projections.
// No network: the hostres module comes from the local module cache (GOPROXY=off).

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	hostrescontracts "github.com/Shiftuia/hostres/contracts"
	"github.com/Shiftuia/hostres/contractv1"
)

// goModule is the part of `go list -m -json` these tests read.
type goModule struct {
	Path, Version, Dir string
	Replace            *goModule
	Origin             *struct{ Hash string }
}

var hostresModCache *goModule

// hostresModule runs `go list -m -json github.com/Shiftuia/hostres` in the module root, offline.
func hostresModuleInfo(t *testing.T) *goModule {
	t.Helper()
	if hostresModCache != nil {
		return hostresModCache
	}
	if _, err := exec.LookPath("go"); err != nil {
		t.Skipf("go not on PATH: %v", err)
	}
	cmd := exec.Command("go", "list", "-m", "-json", hostresModule)
	cmd.Dir = repoRoot
	cmd.Env = append(os.Environ(), "GOPROXY=off", "GOWORK=off", "GOTOOLCHAIN=local")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list -m -json %s: %v\n%s", hostresModule, err, stderr.String())
	}
	var m goModule
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatalf("go list output: %v", err)
	}
	hostresModCache = &m
	return &m
}

func hostresModuleDir(t *testing.T) string {
	t.Helper()
	m := hostresModuleInfo(t)
	if m.Dir == "" {
		t.Fatalf("hostres module %s is not in the module cache (run `go mod download` once, online)", m.Version)
	}
	return m.Dir
}

// hostresPinFile is contracts/hostres/PIN.json, the one record of the hostres pin: go.mod, go.sum and the vendored
// files are checked against it, never against a copy kept here.
type hostresPinFile struct {
	Contract string            `json:"contract"`
	Commit   string            `json:"commit"`
	Tag      string            `json:"tag"`
	Files    map[string]string `json:"files"`
}

func readHostresPin(t *testing.T) hostresPinFile {
	t.Helper()
	var pin hostresPinFile
	if err := json.Unmarshal(readRepoFile(t, "contracts/hostres/PIN.json"), &pin); err != nil {
		t.Fatal(err)
	}
	if len(pin.Commit) != 40 {
		t.Fatalf("PIN.json commit %q is not a full commit id", pin.Commit)
	}
	return pin
}

// TestPinFile: PIN.json is hostres.v1 at a full commit id, and its sha256 map covers exactly the vendored files
// and matches their bytes (faro never edits them).
func TestPinFile(t *testing.T) {
	pin := readHostresPin(t)
	if pin.Contract != "hostres.v1" {
		t.Errorf("PIN.json contract = %q, want hostres.v1", pin.Contract)
	}
	vend := slices.Sorted(maps.Keys(loadVendored(t)))
	if got := slices.Sorted(maps.Keys(pin.Files)); !slices.Equal(got, vend) {
		t.Errorf("PIN.json files %v differ from contracts/hostres/v1 %v", got, vend)
	}
	for name, want := range pin.Files {
		data, err := os.ReadFile(filepath.Join(vendoredDir, name))
		if err != nil {
			continue
		}
		sum := sha256.Sum256(data)
		if got := hex.EncodeToString(sum[:]); got != want {
			t.Errorf("contracts/hostres/v1/%s: sha256 %s != PIN.json %s", name, got, want)
		}
	}
}

// TestHostresModuleIsPinned: go.mod requires github.com/Shiftuia/hostres at PIN.json's commit (a pseudo-version
// ending in its first 12 hex digits, a version whose origin hash is the commit, or PIN.json's tag with its go.sum
// line), with no replace directive.
func TestHostresModuleIsPinned(t *testing.T) {
	pin := readHostresPin(t)
	inReplace := false
	for line := range strings.SplitSeq(string(readRepoFile(t, "go.mod")), "\n") {
		f := strings.Fields(line)
		switch {
		case len(f) == 0:
		case len(f) > 1 && f[0] == "replace" && f[1] == "(":
			inReplace = true
		case inReplace && f[0] == ")":
			inReplace = false
		case (inReplace || f[0] == "replace") && strings.Contains(line, hostresModule):
			t.Errorf("go.mod replaces hostres (%s); the pin must come from the module cache", strings.TrimSpace(line))
		}
	}
	m := hostresModuleInfo(t)
	if m.Replace != nil {
		t.Errorf("hostres module is replaced by %s %s", m.Replace.Path, m.Replace.Version)
	}
	i := strings.LastIndexByte(m.Version, '-')
	pseudo := i >= 0 && m.Version[i+1:] == pin.Commit[:12]
	origin := m.Origin != nil && m.Origin.Hash == pin.Commit
	tagged := false
	if pin.Tag != "" && m.Version == pin.Tag {
		sumLine := hostresModule + " " + pin.Tag + " h1:"
		for line := range strings.SplitSeq(string(readRepoFile(t, "go.sum")), "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), sumLine) {
				tagged = true
			}
		}
		if !tagged {
			t.Errorf("go.sum lacks a %q line", sumLine)
		}
	}
	if !pseudo && !origin && !tagged {
		t.Errorf("go.mod requires hostres %s, which is not PIN.json's commit %s", m.Version, pin.Commit[:12])
	}
}

// TestVendoredEqualsPinnedModule: contracts/hostres/v1 equals the pinned hostres module's contracts/v1, byte for
// byte and in both directions: as embedded in package github.com/Shiftuia/hostres/contracts (what contractv1
// validates with) and as files in the module cache.
func TestVendoredEqualsPinnedModule(t *testing.T) {
	vend := map[string][]byte{}
	for name := range loadVendored(t) {
		data, err := os.ReadFile(filepath.Join(vendoredDir, name))
		if err != nil {
			t.Fatal(err)
		}
		vend[name] = data
	}
	embedded := map[string][]byte{}
	entries, err := fs.ReadDir(hostrescontracts.V1, "v1")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		data, err := fs.ReadFile(hostrescontracts.V1, "v1/"+e.Name())
		if err != nil {
			t.Fatal(err)
		}
		embedded[e.Name()] = data
	}
	files := map[string][]byte{}
	dir := filepath.Join(hostresModuleDir(t), "contracts", "v1")
	cached, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range cached {
		if strings.HasSuffix(e.Name(), ".schema.json") {
			data, err := os.ReadFile(filepath.Join(dir, e.Name()))
			if err != nil {
				t.Fatal(err)
			}
			files[e.Name()] = data
		}
	}
	for what, upstream := range map[string]map[string][]byte{"embedded hostres contracts.V1": embedded, "module cache contracts/v1": files} {
		if len(upstream) == 0 {
			t.Errorf("%s is empty", what)
		}
		for name, data := range upstream {
			mine, ok := vend[name]
			switch {
			case !ok:
				t.Errorf("%s has %s; contracts/hostres/v1 does not (re-vendor)", what, name)
			case !bytes.Equal(mine, data):
				t.Errorf("contracts/hostres/v1/%s differs from %s (re-vendor at the pin)", name, what)
			}
		}
		for name := range vend {
			if _, ok := upstream[name]; !ok {
				t.Errorf("contracts/hostres/v1/%s is not in %s", name, what)
			}
		}
	}
}

// TestHostresFixturesStrictAgainstThePin: every fixture of the pinned hostres module (contracts/examples/<schema>/)
// has a vendored schema and is accepted (valid) or rejected (invalid-*) by the pinned contractv1 decoder, which
// validates with the same bytes as the vendored files (TestVendoredEqualsPinnedModule).
func TestHostresFixturesStrictAgainstThePin(t *testing.T) {
	vend := loadVendored(t)
	fixtures := hostresFixtures(t, "")
	if len(fixtures) == 0 {
		t.Fatal("found no hostres fixture")
	}
	for _, fx := range fixtures {
		schema := fx.dir + ".schema.json"
		if _, ok := vend[schema]; !ok {
			t.Errorf("hostres fixture dir %s has no vendored schema", fx.dir)
			continue
		}
		_, err := contractv1.Decode(schema, fx.data)
		if fx.invalid && err == nil {
			t.Errorf("hostres %s/%s is accepted by the pin", fx.dir, fx.name)
		}
		if !fx.invalid && err != nil {
			t.Errorf("hostres %s/%s is rejected by the pin: %v", fx.dir, fx.name, err)
		}
	}
}
