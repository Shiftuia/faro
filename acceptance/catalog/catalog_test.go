package catalog_test

import (
	"bytes"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/BurntSushi/toml"
	"gopkg.in/yaml.v3"
)

// root is the repository root, where catalog.yaml sits beside go.mod.
const root = "../.."

// catalog is the host catalog v2 shape (the header of the host's _catalog.yaml): exactly these keys, so the
// aggregator concatenates entries unchanged. Keys whose value type the header leaves open decode into any.
type catalog struct {
	Version  int     `yaml:"version"`
	Services []entry `yaml:"services"`
}

type entry struct {
	Name           string           `yaml:"name"`
	Path           string           `yaml:"path"`
	Status         string           `yaml:"status"`
	Type           string           `yaml:"type"`
	Port           *int             `yaml:"port"`
	HostPorts      any              `yaml:"host_ports"`
	PortAccess     any              `yaml:"port_access"`
	Domain         string           `yaml:"domain"`
	DomainAlias    any              `yaml:"domain_alias"`
	PublicDomain   string           `yaml:"public_domain"`
	Description    string           `yaml:"description"`
	GitRemote      string           `yaml:"git_remote"`
	Owner          string           `yaml:"owner"`
	LastReviewed   string           `yaml:"last_reviewed"`
	RunsAs         string           `yaml:"runs_as"`
	ScheduleOwner  string           `yaml:"schedule_owner"`
	Schedule       string           `yaml:"schedule"`
	OneShot        *bool            `yaml:"one_shot"`
	HealthPath     string           `yaml:"health_path"`
	SystemdUnits   []string         `yaml:"systemd_units"`
	ComposeProject string           `yaml:"compose_project"`
	Interface      serviceInterface `yaml:"interface"`
	State          []string         `yaml:"state"`
	Callers        []string         `yaml:"callers"`
}

type serviceInterface struct {
	Kind     string `yaml:"kind"`
	BaseURL  string `yaml:"base_url"`
	SpecURL  string `yaml:"spec_url"`
	DocsURL  string `yaml:"docs_url"`
	Auth     any    `yaml:"auth"`
	Writes   any    `yaml:"writes"`
	Audience string `yaml:"audience"`
}

func readCatalog(t *testing.T) (catalog, []byte) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, "catalog.yaml"))
	if err != nil {
		t.Fatalf("the repo describes its services in a root catalog.yaml: %v", err)
	}
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	var c catalog
	if err := dec.Decode(&c); err != nil {
		t.Fatalf("catalog.yaml is not a catalog v2 document (only its keys): %v", err)
	}
	return c, raw
}

func TestCatalogIsAVersion2ListOfCompleteEntries(t *testing.T) {
	c, _ := readCatalog(t)
	if c.Version != 2 {
		t.Fatalf("version = %d, want 2", c.Version)
	}
	if len(c.Services) == 0 {
		t.Fatal("services lists no entry")
	}
	seen := map[string]bool{}
	for i, s := range c.Services {
		if s.Name == "" || seen[s.Name] {
			t.Errorf("services[%d]: name %q is empty or given twice", i, s.Name)
		}
		seen[s.Name] = true
		required := map[string]string{
			"path": s.Path, "description": s.Description, "runs_as": s.RunsAs, "last_reviewed": s.LastReviewed,
		}
		for key, v := range required {
			if strings.TrimSpace(v) == "" {
				t.Errorf("%s: %s is empty", s.Name, key)
			}
		}
		if _, err := time.Parse(time.DateOnly, s.LastReviewed); err != nil {
			t.Errorf("%s: last_reviewed %q is no YYYY-MM-DD date", s.Name, s.LastReviewed)
		}
		oneOf(t, s.Name, "status", s.Status, "active", "paused", "archived", "decommissioned")
		oneOf(t, s.Name, "type", s.Type, "docker-compose", "systemd-user", "systemd-system")
		oneOf(t, s.Name, "interface.kind", s.Interface.Kind, "none", "rest", "rest-openapi", "cli", "files")
		if s.Interface.Audience != "" {
			oneOf(t, s.Name, "interface.audience", s.Interface.Audience, "lan", "public")
		}
		for _, p := range s.State {
			if strings.TrimSpace(p) == "" {
				t.Errorf("%s: state holds an empty path", s.Name)
			}
		}
	}
}

func oneOf(t *testing.T, name, key, got string, allowed ...string) {
	t.Helper()
	if !slices.Contains(allowed, got) {
		t.Errorf("%s: %s %q is none of %v", name, key, got, allowed)
	}
}

// The repo's own service, named by the repo contract's repo_id, is always among the entries.
func TestCatalogDescribesTheRepositorysOwnService(t *testing.T) {
	var contract struct {
		RepoID string `toml:"repo_id"`
	}
	if _, err := toml.DecodeFile(filepath.Join(root, "faro-contract.toml"), &contract); err != nil {
		t.Fatal(err)
	}
	c, _ := readCatalog(t)
	if !slices.ContainsFunc(c.Services, func(s entry) bool { return s.Name == contract.RepoID }) {
		t.Fatalf("no catalog entry is named %q, the repo contract's repo_id", contract.RepoID)
	}
}

// A systemd entry runs by its units and a compose entry by its project, never both or neither.
func TestEachEntryRunsByUnitsOrByComposeProjectAsItsTypeSays(t *testing.T) {
	c, _ := readCatalog(t)
	for _, s := range c.Services {
		units, compose := len(s.SystemdUnits) > 0, s.ComposeProject != ""
		if strings.HasPrefix(s.Type, "systemd-") && (!units || compose) {
			t.Errorf("%s: type %s wants systemd_units and no compose_project", s.Name, s.Type)
		}
		if s.Type == "docker-compose" && (units || !compose) {
			t.Errorf("%s: type docker-compose wants compose_project and no systemd_units", s.Name)
		}
	}
}

// Every unit is a systemd unit name, and a service unit runs a command this repo builds (cmd/<stem>).
func TestEachServiceUnitRunsACommandThisRepoBuilds(t *testing.T) {
	c, _ := readCatalog(t)
	kinds := []string{".service", ".timer", ".socket", ".path", ".target"}
	for _, s := range c.Services {
		for _, u := range s.SystemdUnits {
			ext := filepath.Ext(u)
			stem := strings.TrimSuffix(u, ext)
			if !slices.Contains(kinds, ext) || stem == "" || strings.ContainsAny(stem, "/ ") {
				t.Errorf("%s: unit %q is no systemd unit name", s.Name, u)
				continue
			}
			if ext != ".service" {
				continue
			}
			if _, err := os.Stat(filepath.Join(root, "cmd", stem, "main.go")); err != nil {
				t.Errorf("%s: unit %q runs no command this repo builds: %v", s.Name, u, err)
			}
		}
	}
}

// interface.spec_url is the spec's path inside this repo; a rest-openapi entry always names one.
func TestEachInterfaceSpecIsAFileInThisRepository(t *testing.T) {
	c, _ := readCatalog(t)
	for _, s := range c.Services {
		p := s.Interface.SpecURL
		if p == "" && s.Interface.Kind != "rest-openapi" {
			continue
		}
		if !filepath.IsLocal(p) || filepath.Clean(p) != p {
			t.Errorf("%s: interface.spec_url %q is no clean path inside the repo", s.Name, p)
			continue
		}
		info, err := os.Stat(filepath.Join(root, p))
		if err != nil || !info.Mode().IsRegular() {
			t.Errorf("%s: interface.spec_url %q is no file in the repo: %v", s.Name, p, err)
		}
	}
}

// A rest-openapi entry's base_url is a server its spec declares, port is that URL's port, and a health_path is
// a path the spec serves.
func TestAnOpenAPIServiceListensWhereItsSpecServes(t *testing.T) {
	c, _ := readCatalog(t)
	checked := 0
	for _, s := range c.Services {
		if s.Interface.Kind != "rest-openapi" {
			continue
		}
		checked++
		servers, paths := readSpec(t, s.Interface.SpecURL)
		if !slices.Contains(servers, s.Interface.BaseURL) {
			t.Errorf("%s: base_url %q is none of its spec's http servers %v", s.Name, s.Interface.BaseURL, servers)
		}
		u, err := url.Parse(s.Interface.BaseURL)
		if err != nil || s.Port == nil || u.Port() != strconv.Itoa(*s.Port) {
			port := "null"
			if s.Port != nil {
				port = strconv.Itoa(*s.Port)
			}
			t.Errorf("%s: port %s is not the port of base_url %q", s.Name, port, s.Interface.BaseURL)
		}
		if s.HealthPath != "" && !slices.Contains(paths, s.HealthPath) {
			t.Errorf("%s: health_path %q is no path of %s", s.Name, s.HealthPath, s.Interface.SpecURL)
		}
	}
	if checked == 0 {
		t.Fatal("no entry has interface kind rest-openapi; faro serves contracts/api.v1.yaml")
	}
}

// readSpec reads an OpenAPI 3 document's http(s) server URLs and its paths.
func readSpec(t *testing.T, spec string) (servers, paths []string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, spec))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		OpenAPI string `yaml:"openapi"`
		Servers []struct {
			URL string `yaml:"url"`
		} `yaml:"servers"`
		Paths map[string]any `yaml:"paths"`
	}
	if err := yaml.Unmarshal(raw, &doc); err != nil || !strings.HasPrefix(doc.OpenAPI, "3.") {
		t.Fatalf("%s is no OpenAPI 3 document (openapi %q): %v", spec, doc.OpenAPI, err)
	}
	for _, srv := range doc.Servers {
		if u, err := url.Parse(srv.URL); err == nil && (u.Scheme == "http" || u.Scheme == "https") {
			servers = append(servers, srv.URL)
		}
	}
	for p := range doc.Paths {
		paths = append(paths, p)
	}
	return servers, paths
}

// Callers are distinct names or roles other than the entry itself; who an entry calls is only ever the callee's
// callers, so the strict decode already refuses any calls key.
func TestCallersNameOtherServices(t *testing.T) {
	c, _ := readCatalog(t)
	for _, s := range c.Services {
		seen := map[string]bool{}
		for _, n := range s.Callers {
			if strings.TrimSpace(n) == "" || n == s.Name || seen[n] {
				t.Errorf("%s: callers holds %q: empty, itself or given twice", s.Name, n)
			}
			seen[n] = true
		}
	}
}

// A description is at most three lines of the file, whatever its YAML style.
func TestEachDescriptionFitsThreeLines(t *testing.T) {
	_, raw := readCatalog(t)
	var doc yaml.Node
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(raw), "\n")
	for _, key := range descriptionKeys(&doc) {
		if n := sourceLines(lines, key); n == 0 || n > 3 {
			t.Errorf("description at line %d spans %d lines, want 1 to 3", key.Line, n)
		}
	}
}

// descriptionKeys finds every services[*].description key node.
func descriptionKeys(doc *yaml.Node) []*yaml.Node {
	var out []*yaml.Node
	if len(doc.Content) == 0 {
		return nil
	}
	top := doc.Content[0]
	for i := 0; i+1 < len(top.Content); i += 2 {
		if top.Content[i].Value != "services" {
			continue
		}
		for _, svc := range top.Content[i+1].Content {
			for j := 0; j+1 < len(svc.Content); j += 2 {
				if svc.Content[j].Value == "description" {
					out = append(out, svc.Content[j])
				}
			}
		}
	}
	return out
}

// sourceLines counts the text lines of a key's value: its own line unless it holds only a block indicator, then
// each following line indented deeper than the key.
func sourceLines(lines []string, key *yaml.Node) int {
	n := 0
	_, rest, _ := strings.Cut(lines[key.Line-1], ":")
	rest = strings.TrimSpace(rest)
	if rest != "" && rest[0] != '|' && rest[0] != '>' {
		n++
	}
	for _, line := range lines[key.Line:] {
		trimmed := strings.TrimLeft(line, " ")
		if strings.TrimSpace(line) == "" || len(line)-len(trimmed) < key.Column {
			break
		}
		n++
	}
	return n
}
