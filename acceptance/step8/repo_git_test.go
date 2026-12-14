package step8_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/internal/fakebin"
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
	must(t, fakebin.Write(filepath.Join(dir, "git"), []byte(`#!/bin/sh
args=$(printf '\t%s' "$@")
printf 'call\t%s%s\n' "$PWD" "$args" >> "$FARO_TEST_GIT_TRACE" || exit 1
if [ "$PWD" = "$FARO_TEST_CRASH_WORKTREE_CLONE" ]; then
    tab=$(printf '\t')
    case "$args" in
        *"${tab}worktree${tab}add${tab}"*)
            "$FARO_TEST_REAL_GIT" "$@" || exit $?
            kill -KILL "$PPID"
            exit $?
            ;;
    esac
fi
lookup=
for arg do
    case "$arg" in
        fetch)
            if [ "$PWD" = "$FARO_TEST_BLOCK_FETCH" ]; then
                exec sleep 30
            fi
            break
            ;;
        show-ref|rev-parse) lookup=yes ;;
        --exists) lookup= ;;
        refs/remotes/origin/main|refs/remotes/origin/main:*|refs/remotes/origin/main^*|refs/faro/pin/*)
            [ "$lookup" = yes ] || continue
            ref=${arg%%[:^]*}
            printf 'ref\t%s\t%s\n' "$PWD" "$ref" >> "$FARO_TEST_GIT_TRACE" || exit 1
            move=.git/faro-test-next-ref
            if [ -f "$move" ]; then
                "$FARO_TEST_REAL_GIT" "$@" > "$move.out" || exit $?
                next=$(cat "$move") || exit 1
                "$FARO_TEST_REAL_GIT" update-ref "$ref" "$next" || exit $?
                printf 'moved\t%s\t%s\n' "$PWD" "$next" >> "$FARO_TEST_GIT_TRACE" || exit 1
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

func lastWorktreeAdd(t *testing.T, trace, clone string) string {
	t.Helper()
	var path string
	for line := range strings.SplitSeq(string(read(t, trace)), "\n") {
		call, ok := strings.CutPrefix(line, "call\t"+clone+"\t")
		if !ok {
			continue
		}
		_, args, ok := strings.Cut("\t"+call, "\tworktree\tadd\t")
		if !ok {
			continue
		}
		for arg := range strings.SplitSeq(args, "\t") {
			if filepath.IsAbs(arg) {
				path = arg
				break
			}
		}
	}
	if path == "" {
		t.Fatalf("no worktree add destination recorded for %s", clone)
	}
	return path
}

func checkMovedRepoPin(t *testing.T, trace string, repo contract.ConfigReposElem, next string) {
	t.Helper()
	log := "\n" + string(read(t, trace))
	clone := string(repo.Path)
	if count := strings.Count(log, "\nref\t"+clone+"\t"); count != 1 {
		t.Errorf("Prepare resolved %s's pin %d times, want 1", repo.ID, count)
	}
	if !strings.Contains(log, "\nmoved\t"+clone+"\t"+next+"\n") {
		t.Errorf("fixture did not move %s's fetched ref to %s after the lookup", repo.ID, next)
	}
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
