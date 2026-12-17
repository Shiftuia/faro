package normalizertest

import (
	"testing"

	"github.com/Shiftuia/faro/contract"
)

func TestFakeConforms(t *testing.T) {
	Suite(t, Fake{Ver: "fake/1"}, contract.CLISubscription, []Capture{{Name: "lines", Stdout: []byte("one\ntwo\n")}})
}
