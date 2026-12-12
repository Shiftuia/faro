package roles

import (
	"testing"

	"github.com/Shiftuia/faro/contract"
)

func TestRolesManifestAndPaths(t *testing.T) {
	if _, err := (Set{}).For("dev", "research"); err == nil {
		t.Fatal("zero Set accepted lookup")
	}
	if validGitRef("-flag") || validGitRef("") || validGitRef("a b") {
		t.Fatal("accepted invalid git ref")
	}
	if _, err := resolveInstructionPath("dev", "../../../outside.md"); err == nil {
		t.Fatal("accepted parent escape")
	}
	if got, err := resolveInstructionPath("dev", "../shared/charter.md"); err != nil || got != "roles/shared/charter.md" {
		t.Fatalf("resolveInstructionPath = (%q, %v)", got, err)
	}
	nonStringItem := []byte("version: \"1\"\nid: dev\nstatus: active\ninstructions:\n  - 42\n")
	if _, err := decodeManifest(nonStringItem, "dev"); err == nil {
		t.Fatal("accepted integer element in instructions")
	}
	trailingDoc := []byte("version: \"1\"\nid: dev\nstatus: active\ninstructions:\n  - instructions.md\n---\nextra: true\n")
	if _, err := decodeManifest(trailingDoc, "dev"); err == nil {
		t.Fatal("accepted trailing YAML document")
	}
}

func TestCloneBridgeCopiesTheRoleImage(t *testing.T) {
	image := contract.Key("video")
	src := contract.RoleBridge{Image: &image}
	got := cloneBridge(src)
	if got.Image == nil || *got.Image != "video" {
		t.Fatalf("clone image = %v, want video", got.Image)
	}
	*got.Image = "agent"
	if image != "video" {
		t.Fatal("clone shares the image pointer with its source")
	}
}
