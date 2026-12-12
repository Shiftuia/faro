package step10_test

import (
	"testing"
	"testing/fstest"

	"github.com/Shiftuia/faro/adapters/podman"
)

// Step 10b AC-3: the production Linux seam accepts the granted unit or a descendant on a path-component boundary
// and refuses missing, malformed, ambiguous and misplaced evidence, read from a fake procfs.
func TestLeasePlacementCases(t *testing.T) {
	t.Parallel()
	const granted = "/user.slice/user-1000.slice/res-faro-L0193a1b2000070008000000000000032.slice/faro-R0193a1b2c3d47e5f8a9b000000000002.service"
	for _, tc := range []struct {
		name, unit, proc string
		pid              int
		accept           bool
	}{
		{"unit", granted, "0::" + granted + "\n", 4242, true},
		{"descendant", granted, "0::" + granted + "/descendant.scope\n", 4242, true},
		{"prefix-sibling", granted, "0::" + granted + "-other\n", 4242, false},
		{"outside", granted, "0::/user.slice/other.service\n", 4242, false},
		{"parent-slice", granted, "0::/user.slice/user-1000.slice\n", 4242, false},
		{"missing-pid", granted, "0::" + granted + "\n", 9999, false},
		{"zero-pid", granted, "0::" + granted + "\n", 0, false},
		{"v1-only", granted, "4:cpu:" + granted + "\n", 4242, false},
		{"root", "/", "0::" + granted + "\n", 4242, false},
		{"missing-unit", "", "0::" + granted + "\n", 4242, false},
		{"traversal", granted, "0::" + granted + "/../other.service\n", 4242, false},
		{"ambiguous-membership", granted, "0::" + granted + "\n0::/other.service\n", 4242, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			proc := fstest.MapFS{
				"4242/cgroup": {Data: []byte(tc.proc)},
				"0/cgroup":    {Data: []byte(tc.proc)},
			}
			verify := podman.LeasePlacementVerifier(proc, tc.unit)
			if err := verify(t.Context(), tc.pid); (err == nil) != tc.accept {
				t.Errorf("placement accepted = %t, want %t (error: %v)", err == nil, tc.accept, err)
			}
		})
	}
}
