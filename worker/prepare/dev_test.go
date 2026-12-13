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
