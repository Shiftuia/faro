package sshcmd

import (
	"os/exec"
	"slices"
	"testing"
)

// Every word survives the shell the node parses ssh's joined command with.
func TestQuoteKeepsAnyWordWhole(t *testing.T) {
	for _, word := range []string{"", "plain", "two  spaces", "it's", `"double"`, "$HOME `id` $(id)", "a\nb\tc", "*", "-dash", `\`, "GOFLAGS=-trimpath -p=4"} {
		out, err := exec.Command("/bin/sh", "-c", "printf %s "+Quote(word)).Output()
		if err != nil || string(out) != word {
			t.Errorf("Quote(%q) reached the shell as %q (%v)", word, out, err)
		}
	}
}

func TestACommandEndsOptionsBeforeTheAliasAndQuotesEveryWord(t *testing.T) {
	cmd := New("mini-lan").Command(t.Context(), "podman", "exec", "--env", "A=b c")
	want := append(Options(), "--", "mini-lan", "'podman'", "'exec'", "'--env'", "'A=b c'")
	if cmd.Args[0] != "ssh" || !slices.Equal(cmd.Args[1:], want) {
		t.Errorf("args %q, want ssh %q", cmd.Args, want)
	}
}
