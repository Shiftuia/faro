package prepare

import (
	"errors"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

func TestServesDevNamesWhatTheRepoContractLacks(t *testing.T) {
	known := func(toolchain string) bool { return toolchain == "go" }
	cases := []struct {
		name     string
		declared *contract.RepoContract
		want     error
		naming   string
	}{
		{"no contract file", nil, ErrDevSettings, "faro-contract.toml"},
		{"no [dev] table", &contract.RepoContract{}, ErrDevSettings, "[dev]"},
		{"unknown toolchain", &contract.RepoContract{Dev: &contract.DevSettings{Toolchain: "rust"}}, ErrToolchainMissing, "rust"},
		{"served", &contract.RepoContract{Dev: &contract.DevSettings{Toolchain: "go"}}, nil, ""},
	}
	for _, c := range cases {
		err := ServesDev(c.declared, "automation", known)
		if !errors.Is(err, c.want) || (c.want != nil && (!strings.Contains(err.Error(), "automation") || !strings.Contains(err.Error(), c.naming))) {
			t.Errorf("%s: ServesDev = %v, want %v naming automation and %q", c.name, err, c.want, c.naming)
		}
	}
}

// An integrate run reads only the protected paths of the repo contract, and none when the stage writes them.
func TestResolveProtectedPublishesTheContractsProtectedPaths(t *testing.T) {
	declared := &contract.RepoContract{Dev: &contract.DevSettings{ProtectedPaths: []contract.RelPath{"contracts/"}}}
	dev := &contract.DevSpec{}
	if err := ResolveProtected("automation", dev, declared); err != nil || len(dev.Protected) != 1 || dev.Protected[0] != "contracts/" {
		t.Fatalf("protected %v, err %v; want [contracts/]", dev.Protected, err)
	}
	writes := true
	dev = &contract.DevSpec{WritesProtectedPaths: &writes}
	if err := ResolveProtected("automation", dev, declared); err != nil || len(dev.Protected) != 0 {
		t.Fatalf("protected %v, err %v; want none for a stage that writes them", dev.Protected, err)
	}
	if err := ResolveProtected("automation", &contract.DevSpec{}, &contract.RepoContract{}); !errors.Is(err, ErrDevSettings) {
		t.Fatalf("a repo with no [dev] table: %v, want ErrDevSettings", err)
	}
}
