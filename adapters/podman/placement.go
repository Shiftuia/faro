package podman

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strconv"
	"strings"
)

// LeasePlacementVerifier checks, from the kernel's own facts, that pid's
// cgroup v2 membership is the broker's granted lease unit itself or a
// descendant of it on a path-component boundary: the production seam of
// Settings.VerifyPlacement (step 10b AC-3). proc is the host's procfs;
// unitCgroup is this process's own granted lease unit, read from the kernel
// before any container is ever touched, never a value a config alone names.
func LeasePlacementVerifier(proc fs.FS, unitCgroup string) func(context.Context, int) error {
	return func(_ context.Context, pid int) error {
		if pid <= 0 {
			return errors.New("adapters/podman: nonpositive container PID")
		}
		if unitCgroup == "" || unitCgroup == "/" {
			return errors.New("adapters/podman: no granted lease unit configured")
		}
		path, err := cgroupV2Membership(proc, pid)
		if err != nil {
			return fmt.Errorf("adapters/podman: %w", err)
		}
		if pathTraversal(path) {
			return errors.New("adapters/podman: cgroup path contains a traversal segment")
		}
		if path == unitCgroup || strings.HasPrefix(path, unitCgroup+"/") {
			return nil
		}
		return fmt.Errorf("adapters/podman: pid %d is outside the granted lease unit %s", pid, unitCgroup)
	}
}

// cgroupV2Membership is pid's sole, unambiguous unified (cgroup v2) hierarchy
// line, "0::<path>", read from proc's /<pid>/cgroup: refused without exactly
// one.
func cgroupV2Membership(proc fs.FS, pid int) (string, error) {
	raw, err := fs.ReadFile(proc, strconv.Itoa(pid)+"/cgroup")
	if err != nil {
		return "", fmt.Errorf("read cgroup: %w", err)
	}
	return parseCgroupV2(raw)
}

// CurrentCgroup is this process's own cgroup v2 membership, read from proc's
// self/cgroup: the kernel fact a unit payload trusts for its own placement,
// never a value a config alone names (step 10b AC-3, K-90).
func CurrentCgroup(proc fs.FS) (string, error) {
	raw, err := fs.ReadFile(proc, "self/cgroup")
	if err != nil {
		return "", fmt.Errorf("adapters/podman: read self cgroup: %w", err)
	}
	path, err := parseCgroupV2(raw)
	if err != nil {
		return "", fmt.Errorf("adapters/podman: %w", err)
	}
	return path, nil
}

// parseCgroupV2 is the sole, unambiguous unified hierarchy line, "0::<path>",
// of a /proc/<pid>/cgroup file's raw bytes.
func parseCgroupV2(raw []byte) (string, error) {
	var found string
	var count int
	for _, line := range strings.Split(strings.TrimRight(string(raw), "\n"), "\n") {
		hierarchy, path, ok := strings.Cut(line, "::")
		if ok && hierarchy == "0" {
			found, count = path, count+1
		}
	}
	if count != 1 {
		return "", errors.New("ambiguous or missing cgroup v2 membership")
	}
	return found, nil
}

// pathTraversal reports a ".." path component anywhere in path.
func pathTraversal(path string) bool {
	for seg := range strings.SplitSeq(path, "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}
