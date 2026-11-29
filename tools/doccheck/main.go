// Command doccheck keeps the agent-facing documentation small and true.
//
// It fails when Markdown appears outside the allowed tree, when a document
// outgrows its budget, when a backticked repo path, a link target or a stable
// id (INV-n, FR-n, NFR-n, a scenario id, X-n, ADR NNNN) does not resolve, when
// a Go comment points at a document section or a retired decision id, when an
// invariant has no test citing it, or when the shared skills symlink is broken
// in the work tree or the index. It checks the files of the git index, so stage
// a new document before running it. Run it from the repository root; make
// check does.
package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

func main() {
	out, err := exec.Command("git", "ls-files", "-s", "-z").Output()
	if err != nil {
		fail("git ls-files: %v", err)
	}
	var files []string
	seen := map[string]bool{}
	var link LinkEntry
	for _, rec := range bytes.Split(out, []byte{0}) {
		// "<mode> <object> <stage>\t<path>"; a conflicted path has one record
		// per stage.
		meta, name, ok := strings.Cut(string(rec), "\t")
		if !ok || seen[name] {
			continue
		}
		seen[name] = true
		fields := strings.Fields(meta)
		if len(fields) != 3 {
			fail("git ls-files: unexpected record %q", rec)
		}
		if name == skillsLink {
			link.Mode = fields[0]
			if link.Mode == "120000" {
				target, err := exec.Command("git", "cat-file", "blob", fields[1]).Output()
				if err != nil {
					fail("git cat-file %s: %v", skillsLink, err)
				}
				link.Target = string(target)
			}
		}
		// A file deleted in the work tree but still in the index is not part
		// of the tree being checked.
		if _, err := os.Lstat(name); err != nil {
			continue
		}
		files = append(files, name)
	}
	problems := Check(".", files, link)
	for _, p := range problems {
		fmt.Fprintln(os.Stderr, "doccheck:", p)
	}
	if len(problems) > 0 {
		fmt.Fprintf(os.Stderr, "doccheck: %d problem(s); the documentation rules are in AGENTS.md\n", len(problems))
		os.Exit(1)
	}
}

func fail(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "doccheck: "+format+"\n", args...)
	os.Exit(2)
}
