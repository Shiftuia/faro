package worker

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Shiftuia/faro/contract"
)

// splitBuilt splits ids into the changes workspace holds built, which the check archives, and the note naming each one
// left open and why. A change is built only when its tasks.md lists a task and every one is ticked: archiving any
// other would write behaviour nobody built into the live specs.
func splitBuilt(workspace string, ids []contract.Key) (built []contract.Key, leftOpen string, err error) {
	if len(ids) == 0 {
		return nil, "", nil
	}
	// The tree is the agent's: a link in it must not lead the host outside the workspace.
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = root.Close() }()
	var note strings.Builder
	for _, id := range ids {
		raw, err := root.ReadFile(path.Join(openspecChanges, string(id), "tasks.md"))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, "", err
		}
		switch total, unchecked := countTasks(string(raw)); {
		case total == 0:
			fmt.Fprintf(&note, "\nfaro: OpenSpec change %s left open, not archived: no task listed in its tasks.md\n", id)
		case unchecked > 0:
			fmt.Fprintf(&note, "\nfaro: OpenSpec change %s left open, not archived: %d of %d tasks in its tasks.md unchecked\n",
				id, unchecked, total)
		default:
			built = append(built, id)
		}
	}
	return built, note.String(), nil
}

// countTasks counts the Markdown task items of a tasks.md and those not ticked.
func countTasks(body string) (total, unchecked int) {
	for line := range strings.SplitSeq(body, "\n") {
		if task, done := taskLine(line); task {
			total++
			if !done {
				unchecked++
			}
		}
	}
	return total, unchecked
}

// taskLine reports whether line is a task item (a bullet or numbered item opening with a box of at most one mark) and
// whether its mark is x. It reads at least every line `openspec archive` counts as a task, so -y never forces that
// command past one it holds incomplete.
func taskLine(line string) (task, done bool) {
	blank := func(r rune) bool { return unicode.IsSpace(r) || r == '\ufeff' }
	item := strings.TrimLeftFunc(line, blank)
	digits := 0
	for digits < len(item) && item[digits] >= '0' && item[digits] <= '9' {
		digits++
	}
	switch {
	case digits == 0 && item != "" && strings.IndexByte("-*+", item[0]) >= 0:
	case digits > 0 && digits <= 9 && digits < len(item) && (item[digits] == '.' || item[digits] == ')'):
	default:
		return false, false
	}
	box, ok := strings.CutPrefix(strings.TrimLeftFunc(item[digits+1:], blank), "[")
	if !ok {
		return false, false
	}
	mark, rest, ok := strings.Cut(box, "]")
	mark = strings.TrimFunc(mark, blank)
	// A one-character label before a link target is a link bullet, not a box.
	link := mark != "" && (strings.HasPrefix(rest, "(") || strings.HasPrefix(rest, "["))
	if !ok || link || utf8.RuneCountInString(mark) > 1 {
		return false, false
	}
	return true, mark == "x" || mark == "X"
}
