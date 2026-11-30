package step8_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

func moveRepoRefOnLookup(t *testing.T, repo contract.ConfigReposElem, next string) {
	t.Helper()
	must(t, os.WriteFile(filepath.Join(string(repo.Path), ".git", "faro-test-next-ref"), []byte(next), 0600))
}

// The shim delegates to real Git. A fixture can keep the answer to its first
// ref lookup while changing the ref before the caller can use that answer.
func tracePrepareGit(t *testing.T) string {
	t.Helper()
	git, err := exec.LookPath("git")
	must(t, err)
	dir := t.TempDir()
	trace := filepath.Join(dir, "trace")
	t.Setenv("FARO_TEST_REAL_GIT", git)
	t.Setenv("FARO_TEST_GIT_TRACE", trace)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	must(t, os.WriteFile(filepath.Join(dir, "git"), []byte(`#!/bin/sh
args=$(printf '\t%s' "$@")
printf 'call\t%s%s\n' "$PWD" "$args" >> "$FARO_TEST_GIT_TRACE" || exit 1
for arg do
    case "$arg" in
        fetch)
            if [ "$PWD" = "$FARO_TEST_BLOCK_FETCH" ]; then
                exec sleep 30
            fi
            break
            ;;
        refs/remotes/origin/main|refs/remotes/origin/main:*|refs/remotes/origin/main^*|origin/main|origin/main:*|origin/main^*)
            printf 'ref\t%s\n' "$PWD" >> "$FARO_TEST_GIT_TRACE" || exit 1
            move=.git/faro-test-next-ref
            if [ -f "$move" ]; then
                "$FARO_TEST_REAL_GIT" "$@" > "$move.out" || exit $?
                next=$(cat "$move") || exit 1
                "$FARO_TEST_REAL_GIT" update-ref refs/remotes/origin/main "$next" || exit $?
                cat "$move.out" || exit 1
                exec rm "$move" "$move.out"
            fi
            break
            ;;
    esac
done
exec "$FARO_TEST_REAL_GIT" "$@"
`), 0700))
	return trace
}

func checkOversizedContractGitCalls(t *testing.T, trace, clone, blob, object string) {
	t.Helper()
	foundSize := false
	for line := range strings.SplitSeq(string(read(t, trace)), "\n") {
		call, ok := strings.CutPrefix(line, "call\t"+clone+"\t")
		if !ok {
			continue
		}
		args := strings.Split(call, "\t")
		switch {
		case slices.Contains(args, "ls-tree"):
			foundSize = foundSize || slices.Contains(args, "-l") || slices.Contains(args, "--long") ||
				strings.Contains(call, "%(objectsize)")
		case slices.Contains(args, "cat-file"):
			switch {
			case slices.Contains(args, "-s"), slices.Contains(args, "--batch-check"):
				foundSize = true
			case slices.Contains(args, "-t"), slices.Contains(args, "-e"):
				// These options query type and existence without reading content.
			default:
				if strings.Contains(call, "--batch-check=") && strings.Contains(call, "%(objectsize)") {
					foundSize = true
				} else {
					t.Errorf("Prepare asked Git for oversized contract contents: %q", args)
				}
			}
		case slices.Contains(args, "show") && (slices.Contains(args, blob) || slices.Contains(args, object) ||
			strings.Contains(call, ":"+repoContractName)):
			t.Errorf("Prepare asked Git for oversized contract contents: %q", args)
		}
	}
	if !foundSize {
		t.Error("Prepare rejected the oversized contract without querying its blob size")
	}
}
