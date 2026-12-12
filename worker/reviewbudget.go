package worker

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// reviewPatchBudget is the most characters the review patch takes, bytes counted so a character is
// never undercounted. The reviewer CLI refuses a turn whose whole input exceeds 1048576 characters
// (input_too_large, which the same input would meet again), and the prompt around the patch, the
// instructions and the summary below, takes the rest.
const reviewPatchBudget = 800_000

// summaryBudget bounds the paths a budgeted patch lists, so a change of very many files stays below
// reviewPatchBudget too.
const summaryBudget = 100_000

// fileDiff is one file's part of a patch.
type fileDiff struct {
	path           string
	added, deleted int
	text           string
}

// budgetPatch is patch itself when it fits reviewPatchBudget, else what does: the files that only
// lose lines are listed by path with their line counts, the others keep their whole hunks, the
// smallest first, and a file that no longer fits is listed as omitted for size (agent-turns: "What
// the review prompt names"). files is patch split per file, in patch's order.
func budgetPatch(patch string, files []fileDiff) string {
	if len(patch) <= reviewPatchBudget {
		return patch
	}
	var deletions, rest []fileDiff
	for _, f := range files {
		if f.added == 0 && f.deleted > 0 {
			deletions = append(deletions, f)
		} else {
			rest = append(rest, f)
		}
	}
	bySize := slices.Clone(rest)
	slices.SortStableFunc(bySize, func(a, b fileDiff) int { return len(a.text) - len(b.text) })
	room := reviewPatchBudget - summaryBudget
	kept := make(map[string]bool, len(bySize))
	var omitted []fileDiff
	for _, f := range bySize {
		if len(f.text) > room {
			omitted = append(omitted, f)
			continue
		}
		room -= len(f.text)
		kept[f.path] = true
	}
	var b strings.Builder
	for _, f := range rest {
		if kept[f.path] {
			b.WriteString(f.text)
		}
	}
	listFiles(&b, "Files that only lose lines are listed by path, not carried, as their removed lines are the old file:", deletions)
	listFiles(&b, "Files omitted for size, as the whole patch exceeds the reviewer's input limit; read them from the checkout:", omitted)
	return b.String()
}

// listFiles appends a heading and one line per file, stopping at summaryBudget with the count left.
func listFiles(b *strings.Builder, heading string, files []fileDiff) {
	if len(files) == 0 {
		return
	}
	if b.Len() > 0 && !strings.HasSuffix(b.String(), "\n") {
		b.WriteByte('\n')
	}
	fmt.Fprintf(b, "\n%s\n", heading)
	used := 0
	for i, f := range files {
		line := f.path + "  +" + strconv.Itoa(f.added) + " -" + strconv.Itoa(f.deleted) + "\n"
		if used+len(line) > summaryBudget/2 {
			fmt.Fprintf(b, "... and %d more files\n", len(files)-i)
			return
		}
		used += len(line)
		b.WriteString(line)
	}
}

// splitPatch cuts patch into one part per file at each `diff --git` header, which no hunk line can
// start (a hunk line begins with a space, + or -), and counts the lines each hunk adds and deletes.
// Paths come from names, git's own list for the same diff in the same order.
func splitPatch(patch string, names []string) ([]fileDiff, error) {
	var parts []string
	for rest := patch; rest != ""; {
		next := strings.Index(rest[1:], "\ndiff --git ")
		if next < 0 {
			parts, rest = append(parts, rest), ""
			break
		}
		parts, rest = append(parts, rest[:next+2]), rest[next+2:]
	}
	if len(parts) != len(names) {
		return nil, fmt.Errorf("the patch has %d files, git names %d", len(parts), len(names))
	}
	files := make([]fileDiff, len(parts))
	for i, text := range parts {
		files[i] = fileDiff{path: names[i], text: text}
		inHunk := false
		for line := range strings.SplitSeq(text, "\n") {
			switch {
			case strings.HasPrefix(line, "@@"):
				inHunk = true
			case !inHunk:
			case strings.HasPrefix(line, "+"):
				files[i].added++
			case strings.HasPrefix(line, "-"):
				files[i].deleted++
			}
		}
	}
	return files, nil
}
