package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const previewProposal = `# Change: grow the demo

## Why
The demo capability needs a second behaviour so the preview has a delta to archive and measure.

## What Changes
- Adds the notes requirement to the demo capability.
`

const previewAdded = `## ADDED Requirements

### Requirement: Notes
Faro SHALL keep every note it is given, in order, for as long as its task exists.

#### Scenario: Notes (step1: TestWriter)
- **WHEN** a note is written
- **THEN** it is kept
`

const previewRemoved = `## REMOVED Requirements

### Requirement: Static binary (NFR-2)
**Reason**: the demo drops it.
**Migration**: none.
`

// archived lays out an OpenSpec tree holding the demo capability and one
// change with the given delta, runs the real openspec CLI's archive on it, as
// scripts/openspec-preview.sh does on its scratch copy, and returns the root
// with the size of the specs before the archive.
func archived(t *testing.T, delta string) (root string, before int) {
	t.Helper()
	if _, err := exec.LookPath("openspec"); err != nil {
		t.Fatalf("the openspec CLI is required on PATH, as make check requires it: %v", err)
	}
	root, _ = buildTree(t, map[string]string{
		openspecConfig:                             "schema: spec-driven\n",
		decisionsDoc:                               goodDecisions,
		"openspec/specs/demo/spec.md":              goodSpec,
		"openspec/changes/grow/proposal.md":        previewProposal,
		"openspec/changes/grow/specs/demo/spec.md": delta,
	})
	cmd := exec.Command("openspec", "archive", "-y", "grow")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "OPENSPEC_TELEMETRY=0", "NO_COLOR=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("openspec archive: %v\n%s", err, out)
	}
	return root, len(goodSpec)
}

// The budget is checked on what the archive would leave, so a delta that
// pushes the specs past it fails at the proposal, before any code.
func TestPreviewFailsADeltaOverTheBudget(t *testing.T) {
	withPreserved(t, "INV-1 FR-1 NFR-2 FR-9")
	root, before := archived(t, previewAdded)
	b, err := os.ReadFile(filepath.Join(root, "openspec", "specs", "demo", "spec.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "### Requirement: Notes") {
		t.Fatalf("the archive did not merge the delta:\n%s", b)
	}
	if p := CheckOpenSpecTree(root, len(b)); len(p) != 0 {
		t.Fatalf("within budget, want no problem, got:\n%s", strings.Join(p, "\n"))
	}
	p := CheckOpenSpecTree(root, before)
	if !strings.Contains(strings.Join(p, "\n"), "budget") {
		t.Fatalf("over budget after the archive, want a budget problem, got:\n%s", strings.Join(p, "\n"))
	}
}

// A delta that removes a requirement carrying a preserved id loses that id,
// and the preview says so before the change merges.
func TestPreviewFailsADeltaThatDropsAnID(t *testing.T) {
	withPreserved(t, "INV-1 FR-1 NFR-2 FR-9")
	root, _ := archived(t, previewRemoved)
	p := CheckOpenSpecTree(root, specMaxBytes)
	if !strings.Contains(strings.Join(p, "\n"), "NFR-2 appears 0 times") {
		t.Fatalf("want the removed id reported, got:\n%s", strings.Join(p, "\n"))
	}
}
