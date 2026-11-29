package acceptance_test

// The hostres pin, checked both ways (validate_contracts.py check 9; ADR-0003 §11; X-10):
//   - the pin itself: contracts/hostres/v1 equals PIN.json, PIN.json names the re-pinned commit, and go.mod
//     requires the hostres module at that same commit with no replace;
//   - vendored = upstream: the vendored files equal the pinned hostres module's contracts/v1, byte for byte, in both
//     directions (no file missing, extra or changed);
//   - fixtures: every hostres fixture is strict against the pin;
//   - outbound: faro's lease requests are valid pinned requests, and faro's narrowed request rejects what hostres
//     rejects;
//   - inbound: every hostres lease view, wait status and warning event, projected by the ADR-0001 §9 rule, validates
//     against faro's projections, unknown values included.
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

// TestPinFile: PIN.json is hostres.v1 at the re-pinned commit, and its sha256 map covers exactly the vendored files
// and matches their bytes (faro never edits them). Spec: ADR-0003 §11; contracts/README.md (hostres.v1); brief
// f3-01c addendum (pin hostres main), D-130 (tag v0.6.0); validate_contracts.py check 9.
func TestPinFile(t *testing.T) {
	var pin struct {
		Contract string            `json:"contract"`
		Commit   string            `json:"commit"`
		Tag      string            `json:"tag"`
		Files    map[string]string `json:"files"`
	}
	if err := json.Unmarshal(readRepoFile(t, "contracts/hostres/PIN.json"), &pin); err != nil {
		t.Fatal(err)
	}
	if pin.Contract != "hostres.v1" {
		t.Errorf("PIN.json contract = %q, want hostres.v1", pin.Contract)
	}
	if pin.Commit != hostresPin {
		t.Errorf("PIN.json commit = %q, want %s (re-pin per D-130)", pin.Commit, hostresPin)
	}
	if pin.Tag != hostresPinTag {
		t.Errorf("PIN.json tag = %q, want %s (D-130)", pin.Tag, hostresPinTag)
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

// TestHostresModuleIsPinned: go.mod requires github.com/Shiftuia/hostres at the pinned commit (a pseudo-version
// ending in its first 12 hex digits, or a version whose origin hash is the commit), with no replace directive.
// Spec: brief f3-01a ("a go.mod require pinned to the hostres commit; a pseudo-version is fine").
func TestHostresModuleIsPinned(t *testing.T) {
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
	pseudo := i >= 0 && m.Version[i+1:] == hostresPin[:12]
	origin := m.Origin != nil && m.Origin.Hash == hostresPin
	tagged := m.Version == hostresPinTag && cachedOriginHash(t, m.Version) == hostresPin
	if !pseudo && !origin && !tagged {
		t.Errorf("go.mod requires hostres %s, which is not commit %s", m.Version, hostresPin[:12])
	}
}

// cachedOriginHash returns the commit the module cache recorded for the hostres version (the Origin.Hash of its
// download .info file), or "" if there is none. `go list -m` under GOPROXY=off omits Origin for a tagged version.
func cachedOriginHash(t *testing.T, version string) string {
	t.Helper()
	out, err := exec.Command("go", "env", "GOMODCACHE").Output()
	if err != nil {
		t.Fatalf("go env GOMODCACHE: %v", err)
	}
	// Module path case-encoding: each upper-case letter becomes "!" plus its lower-case form.
	var enc strings.Builder
	for _, r := range hostresModule {
		if r >= 'A' && r <= 'Z' {
			enc.WriteByte('!')
			r += 'a' - 'A'
		}
		enc.WriteRune(r)
	}
	info := filepath.Join(strings.TrimSpace(string(out)), "cache", "download", filepath.FromSlash(enc.String()), "@v", version+".info")
	data, err := os.ReadFile(info)
	if err != nil {
		return ""
	}
	var v struct{ Origin struct{ Hash string } }
	if json.Unmarshal(data, &v) != nil {
		return ""
	}
	return v.Origin.Hash
}

// TestVendoredEqualsPinnedModule: contracts/hostres/v1 equals the pinned hostres module's contracts/v1, byte for
// byte and in both directions: as embedded in package github.com/Shiftuia/hostres/contracts (what contractv1
// validates with) and as files in the module cache. Spec: brief f3-01a ("the pin is checked both ways");
// ADR-0003 §11; validate_contracts.py check 9.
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
// validates with the same bytes as the vendored files (TestVendoredEqualsPinnedModule). Spec: validate_contracts.py
// check 9 ("every hostres fixture is strict against it").
func TestHostresFixturesStrictAgainstThePin(t *testing.T) {
	vend := loadVendored(t)
	fixtures := hostresFixtures(t, "")
	if len(fixtures) < 40 {
		t.Fatalf("found only %d hostres fixtures", len(fixtures))
	}
	for _, fx := range fixtures {
		schema := fx.dir + ".schema.json"
		if _, ok := vend[schema]; !ok {
			t.Errorf("hostres fixture dir %s has no vendored schema", fx.dir)
			continue
		}
		dec, ok := contractv1.Decoders[schema]
		if !ok {
			t.Errorf("contractv1.Decoders has no %s", schema)
			continue
		}
		_, err := dec(fx.data)
		if fx.invalid && err == nil {
			t.Errorf("hostres %s/%s is accepted by the pin", fx.dir, fx.name)
		}
		if !fx.invalid && err != nil {
			t.Errorf("hostres %s/%s is rejected by the pin: %v", fx.dir, fx.name, err)
		}
	}
}

func enumSet(node any) map[string]bool {
	out := map[string]bool{}
	list, _ := stringList(dig(node, "enum"))
	for _, v := range list {
		out[v] = true
	}
	return out
}

// TestProjectionEnumsFollowThePin: faro's hostres projections carry exactly the pinned enums plus `unknown` (wait
// reason, lease state, end reason, wait_ms_by_reason keys), the pinned resource enum, and a subset of the pinned
// class (without interactive) and gpu. Spec: validate_contracts.py check 9; contracts/README.md (received).
func TestProjectionEnumsFollowThePin(t *testing.T) {
	fc := object(dig(loadSchemas(t)["common.v1.json"], "$defs"))
	hc := object(dig(loadVendored(t)["common.schema.json"], "$defs"))
	plusUnknown := func(mine, theirs map[string]bool) bool {
		if !mine["unknown"] {
			return false
		}
		m := maps.Clone(mine)
		delete(m, "unknown")
		return maps.Equal(m, theirs)
	}
	for mine, theirs := range map[string]string{"hostres_wait_reason": "wait_reason", "hostres_lease_state": "lease_state", "hostres_end_reason": "end_reason"} {
		if !plusUnknown(enumSet(fc[mine]), enumSet(hc[theirs])) {
			t.Errorf("common.v1 %s must be hostres %s + unknown", mine, theirs)
		}
	}
	keys := func(node any) map[string]bool {
		out := map[string]bool{}
		for k := range object(dig(node, "properties")) {
			out[k] = true
		}
		return out
	}
	if !plusUnknown(keys(fc["hostres_wait_ms_by_reason"]), keys(hc["wait_ms_by_reason"])) {
		t.Error("common.v1 hostres_wait_ms_by_reason keys must be hostres wait_ms_by_reason keys + unknown")
	}
	if !maps.Equal(enumSet(fc["hostres_resource"]), enumSet(hc["resource"])) {
		t.Error("common.v1 hostres_resource must equal hostres resource")
	}
	for k := range enumSet(fc["hostres_class"]) {
		if !enumSet(hc["class"])[k] || k == "interactive" {
			t.Errorf("common.v1 hostres_class value %s must be a non-interactive hostres class", k)
		}
	}
	for k := range enumSet(fc["hostres_gpu"]) {
		if !enumSet(hc["gpu"])[k] {
			t.Errorf("common.v1 hostres_gpu value %s is not a hostres gpu", k)
		}
	}
}

// TestOutboundLeaseRequests: every lease request in a valid faro example (lease_request members and the
// hostres_lease_request examples) is a valid pinned hostres lease-request; faro's narrowed request accepts the
// hostres faro-* fixtures and rejects every invalid-* fixture and every interactive request. Spec:
// validate_contracts.py check 9 (outbound); ADR-0001 §9; contracts/README.md (sent).
func TestOutboundLeaseRequests(t *testing.T) {
	pinned := contractv1.Decoders["lease-request.schema.json"]
	if pinned == nil {
		t.Fatal("contractv1.Decoders has no lease-request.schema.json")
	}
	n := 0
	for _, ex := range loadExamples(t) {
		if !ex.valid {
			continue
		}
		var reqs []any
		if ex.schema == "faro/common.v1#/$defs/hostres_lease_request" {
			reqs = append(reqs, ex.instance)
		}
		walkSchema(ex.instance, "", func(_, key string, value any) {
			if key == "lease_request" && object(value) != nil {
				reqs = append(reqs, value)
			}
		})
		for _, r := range reqs {
			n++
			if _, err := pinned(mustMarshal(t, r)); err != nil {
				t.Errorf("examples/%s: a lease request is rejected by the pinned lease-request: %v", ex.name, err)
			}
		}
	}
	if n < 3 {
		t.Errorf("only %d faro lease requests found", n)
	}
	narrowed := decoderFor(t, "faro/common.v1#/$defs/hostres_lease_request")
	for _, fx := range hostresFixtures(t, "lease-request") {
		_, err := narrowed(fx.data)
		interactive := dig(mustParseJSON(t, fx.name, fx.data), "class") == "interactive"
		switch {
		case fx.invalid && err == nil:
			t.Errorf("faro accepts hostres lease-request/%s, which hostres rejects", fx.name)
		case strings.HasPrefix(fx.name, "faro-") && err != nil:
			t.Errorf("faro rejects hostres fixture lease-request/%s: %v", fx.name, err)
		case interactive && err == nil:
			t.Errorf("faro accepts an interactive request (lease-request/%s)", fx.name)
		}
	}
}

// projector is the inbound rule of ADR-0001 §9 and contracts/README.md: unknown fields are dropped, an unknown
// daemon-sent enum value becomes `unknown`, unknown wait_ms_by_reason keys are summed into `unknown`.
type projector struct {
	known     map[string]map[string]bool // projection enum -> values
	waitKeys  map[string]bool
	usageKeys map[string]bool
}

func newProjector(t *testing.T) projector {
	t.Helper()
	fc := object(dig(loadSchemas(t)["common.v1.json"], "$defs"))
	vend := loadVendored(t)
	p := projector{known: map[string]map[string]bool{}, waitKeys: map[string]bool{}, usageKeys: map[string]bool{}}
	for _, k := range []string{"hostres_wait_reason", "hostres_lease_state", "hostres_end_reason", "hostres_resource"} {
		p.known[k] = enumSet(fc[k])
	}
	for k := range object(dig(vend["common.schema.json"], "$defs", "wait_ms_by_reason", "properties")) {
		p.waitKeys[k] = true
	}
	for k := range object(dig(vend["usage-summary.schema.json"], "properties")) {
		p.usageKeys[k] = true
	}
	return p
}

func (p projector) enum(v any, k string) any {
	if s, ok := v.(string); ok && p.known[k][s] {
		return s
	}
	return "unknown"
}

func (p projector) ms(m any) map[string]any {
	out := map[string]any{}
	sums := map[string]int64{}
	for k, v := range object(m) {
		kk := k
		if !p.waitKeys[k] {
			kk = "unknown"
		}
		n, _ := v.(json.Number).Int64()
		sums[kk] += n
	}
	for k, v := range sums {
		out[k] = v
	}
	return out
}

func (p projector) usage(u any) any {
	if u == nil {
		return nil
	}
	out := map[string]any{}
	for k, v := range object(u) {
		if p.usageKeys[k] {
			out[k] = v
		}
	}
	return out
}

func (p projector) wait(w any) map[string]any {
	wm := object(w)
	var reasons []any
	list, _ := wm["reasons"].([]any)
	for _, r := range list {
		rm := object(r)
		var resource any
		if s, ok := rm["resource"].(string); ok && p.known["hostres_resource"][s] {
			resource = s
		}
		reasons = append(reasons, map[string]any{"reason": p.enum(rm["reason"], "hostres_wait_reason"), "resource": resource,
			"short_by": rm["short_by"], "blocked_by": rm["blocked_by"], "eta_at": rm["eta_at"]})
	}
	return map[string]any{"position": wm["position"], "class_position": wm["class_position"], "eligible_wait_ms": wm["eligible_wait_ms"],
		"wait_deadline_at": wm["wait_deadline_at"], "wait_ms_by_reason": p.ms(wm["wait_ms_by_reason"]), "reasons": reasons}
}

func (p projector) lease(lv any) map[string]any {
	m := object(lv)
	var end any
	if m["end_reason"] != nil {
		end = p.enum(m["end_reason"], "hostres_end_reason")
	}
	_, confirmed := m["confirmed_at"]
	return map[string]any{"lease_id": m["lease_id"], "session_id": m["session_id"], "rev": m["rev"], "state": p.enum(m["state"], "hostres_lease_state"),
		"end_reason": end, "confirmed": confirmed, "waited_ms": m["waited_ms"], "wait_ms_by_reason": p.ms(m["wait_ms_by_reason"]), "usage": p.usage(m["usage"])}
}

func (p projector) event(e any) map[string]any {
	m := object(e)
	return map[string]any{"host_id": m["host_id"], "instance_id": m["instance_id"], "event_id": m["event_id"], "seq": m["seq"],
		"kind": m["kind"], "severity": m["severity"], "lease_id": m["lease_id"]}
}

// TestInboundProjections: every valid hostres wait status, lease view (and its embedded wait) and warning or alert
// event, projected by the inbound rule, is accepted by faro's projection decoders; every terminal view of a granted
// lease keeps usage and waited_ms (G-10); and a wait reason, wait_ms key, lease state or field from a later hostres
// minor is rejected by the pin but projected to `unknown` and accepted. Spec: validate_contracts.py check 9
// (inbound); ADR-0001 §9; ADR-0003 §11; contracts/README.md (received); NFR-4.
func TestInboundProjections(t *testing.T) {
	p := newProjector(t)
	decWait := decoderFor(t, "faro/common.v1#/$defs/hostres_wait")
	decLease := decoderFor(t, "faro/common.v1#/$defs/hostres_lease")
	decEvent := decoderFor(t, "faro/common.v1#/$defs/hostres_event_ref")
	accept := func(dec func([]byte) (any, error), v any, where string) {
		t.Helper()
		if _, err := dec(mustMarshal(t, v)); err != nil {
			t.Errorf("projection of hostres %s is rejected: %v", where, err)
		}
	}
	var firstWait, firstLease any
	counts := map[string]int{}
	for _, fx := range hostresFixtures(t, "") {
		if fx.invalid {
			continue
		}
		doc := mustParseJSON(t, fx.name, fx.data)
		where := fx.dir + "/" + fx.name
		switch fx.dir {
		case "wait-status":
			counts["wait"]++
			accept(decWait, p.wait(doc), where)
			if firstWait == nil {
				firstWait = doc
			}
		case "lease":
			counts["lease"]++
			if w := dig(doc, "wait"); w != nil {
				accept(decWait, p.wait(w), where+" .wait")
			}
			pl := p.lease(doc)
			accept(decLease, pl, where)
			st, _ := dig(doc, "state").(string)
			if _, granted := object(doc)["granted_at"]; granted && (st == "released" || st == "expired" || st == "revoked") {
				counts["terminal"]++
				if pl["usage"] == nil || pl["waited_ms"] == nil {
					t.Errorf("hostres %s is terminal after a grant but its projection lacks usage or waited_ms", where)
				}
			}
			if firstLease == nil {
				firstLease = doc
			}
		case "event":
			if sev := dig(doc, "severity"); sev == "warning" || sev == "alert" {
				counts["event"]++
				accept(decEvent, p.event(doc), where)
			}
		}
	}
	if counts["wait"] == 0 || counts["lease"] == 0 || counts["event"] == 0 || counts["terminal"] == 0 {
		t.Fatalf("too few hostres fixtures projected: %v", counts)
	}
	w := object(deepCopy(firstWait))
	object(object(w)["reasons"].([]any)[0])["reason"] = "reason_from_a_later_minor"
	object(w["wait_ms_by_reason"])["reason_from_a_later_minor"] = json.Number("5")
	if _, err := contractv1.Decoders["wait-status.schema.json"](mustMarshal(t, w)); err == nil {
		t.Error("the pin accepts an unknown wait reason; expected a strict rejection")
	}
	pw := p.wait(w)
	if dig(pw["reasons"].([]any)[0], "reason") != "unknown" || pw["wait_ms_by_reason"].(map[string]any)["unknown"].(int64) < 5 {
		t.Error("the projection did not map an unknown wait reason to unknown")
	}
	accept(decWait, pw, "wait-status with an unknown reason")
	lv := object(deepCopy(firstLease))
	lv["state"], lv["future_field"] = "state_from_a_later_minor", json.Number("1")
	accept(decLease, p.lease(lv), "lease view with an unknown state and field")
}
