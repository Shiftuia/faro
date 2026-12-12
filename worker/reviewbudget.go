package worker

import (
	"context"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/harvest"
	"github.com/Shiftuia/faro/worker/prepare"
)

// reviewInputBudget is the most bytes a review prompt takes, bytes counted so a character is never
// undercounted. The reviewer CLI refuses a turn whose whole input exceeds 1048576 characters
// (input_too_large, which the same input would meet again); the rest is headroom for what the CLI
// adds around the prompt.
const reviewInputBudget = 950_000

// noticeReserve is what a budgeted patch may add beyond the bodies and list lines it counts: the
// "... and N more files" lines and the separators.
const noticeReserve = 1_000

// reviewDiff is the change a review prompt carries: `git diff --no-renames <diff_base> <commit>`
// and the path of each of its per-file sections, in order.
type reviewDiff struct {
	text  string
	paths []string
	// delta is `git diff --no-renames <delta_base> <commit>` of a later review round, nil in a first one.
	delta *reviewDiff
}

// hunk is one `@@` part of a file's patch with the lines it adds and removes.
type hunk struct {
	text           string
	added, deleted int
}

// fileDiff is one per-file section of a patch: its header and hunks.
type fileDiff struct {
	path   string
	header string
	hunks  []hunk
}

// readReviewDiff reads the patch and the path of each of its sections from clone. The raw listing
// names a type change (a file that becomes a symlink) once, and git writes it as two sections, a
// deletion and an addition, so a path may own two.
func readReviewDiff(ctx context.Context, timeout time.Duration, clone string, base, commit contract.GitSHA) (*reviewDiff, error) {
	text, err := runGit(ctx, timeout, clone, "diff", "--no-renames", string(base), string(commit))
	if err != nil {
		return nil, err
	}
	raw, err := runGit(ctx, timeout, clone, "diff", "--no-renames", "--raw", "-z", string(base), string(commit))
	if err != nil {
		return nil, err
	}
	d := &reviewDiff{text: string(text)}
	fields := strings.Split(strings.TrimSuffix(string(raw), "\x00"), "\x00")
	for i := 0; i+1 < len(fields); i += 2 {
		status := strings.Fields(fields[i])
		if len(status) == 0 {
			return nil, fmt.Errorf("unreadable raw diff entry %q", fields[i])
		}
		d.paths = append(d.paths, fields[i+1])
		if strings.HasPrefix(status[len(status)-1], "T") {
			d.paths = append(d.paths, fields[i+1])
		}
	}
	return d, nil
}

// within is the patch itself when it fits room bytes, else what does (agent-turns: "What the
// review prompt names").
func (d *reviewDiff) within(room int) (string, error) {
	if len(d.text) <= room {
		return d.text, nil
	}
	files, err := d.files()
	if err != nil {
		return "", fmt.Errorf("worker: review diff: %w: %w", prepare.ErrDevSettings, err)
	}
	return budgetFiles(files, room), nil
}

// files cuts the patch into its per-file sections at each `diff --git` header, which no hunk line
// can start (a hunk line begins with a space, + or -), and each section into hunks at each `@@`
// line, counting the lines a hunk adds and removes.
func (d *reviewDiff) files() ([]fileDiff, error) {
	var sections []string
	for rest := d.text; rest != ""; {
		next := strings.Index(rest[1:], "\ndiff --git ")
		if next < 0 {
			sections, rest = append(sections, rest), ""
			break
		}
		sections, rest = append(sections, rest[:next+2]), rest[next+2:]
	}
	if len(sections) != len(d.paths) {
		return nil, fmt.Errorf("the patch has %d sections, git names %d", len(sections), len(d.paths))
	}
	files := make([]fileDiff, len(sections))
	for i, text := range sections {
		files[i] = fileDiff{path: d.paths[i], header: text}
		start := strings.Index(text, "\n@@")
		if start < 0 {
			continue
		}
		files[i].header = text[:start+1]
		for rest := text[start+1:]; rest != ""; {
			end := strings.Index(rest, "\n@@")
			part := rest
			if end >= 0 {
				part = rest[:end+1]
			}
			rest = rest[len(part):]
			h := hunk{text: part}
			for line := range strings.SplitSeq(part, "\n") {
				switch {
				case strings.HasPrefix(line, "+"):
					h.added++
				case strings.HasPrefix(line, "-"):
					h.deleted++
				}
			}
			files[i].hunks = append(files[i].hunks, h)
		}
	}
	return files, nil
}

// candidate is the part of a file's patch that stays when the hunks that only remove lines are
// summarised: its header and its other hunks.
type candidate struct {
	index   int
	text    string
	omitted string
	rank    int
}

// sourceExtensions are the extensions of files a reviewer reads as code; harvest.TestFile adds the
// test files, and any other file (data, generated assets, lockfiles) ranks after them.
var sourceExtensions = map[string]bool{
	".go": true, ".py": true, ".js": true, ".jsx": true, ".ts": true, ".tsx": true, ".rs": true, ".java": true,
	".kt": true, ".c": true, ".h": true, ".cc": true, ".cpp": true, ".hpp": true, ".cs": true, ".rb": true,
	".php": true, ".sh": true, ".sql": true, ".proto": true, ".swift": true, ".lua": true, ".mod": true,
}

func sourceRank(p string) int {
	if sourceExtensions[path.Ext(p)] || harvest.TestFile(p) || path.Base(p) == "Makefile" || path.Base(p) == "Dockerfile" {
		return 0
	}
	return 1
}

const (
	removalHeading = "Removed lines are not carried for these, as they are the old file; a file's other hunks are in the patch or listed omitted:"
	omittedHeading = "Files omitted for size, as the whole patch exceeds the reviewer's input limit; read them from the checkout:"
)

// modeNote is the file-mode lines of a git header, which a summarised or omitted file would
// otherwise lose: a script that stops being executable shows nowhere else.
func modeNote(header string) string {
	var notes []string
	for line := range strings.SplitSeq(header, "\n") {
		if strings.HasPrefix(line, "old mode ") || strings.HasPrefix(line, "new mode ") || strings.HasPrefix(line, "new file mode ") {
			notes = append(notes, line)
		}
	}
	if len(notes) == 0 {
		return ""
	}
	return "  (" + strings.Join(notes, ", ") + ")"
}

// budgetFiles is the patch within room bytes. Hunks that only remove lines are listed by path with
// their line counts, as the removed lines are the old file. The rest competes for what remains,
// source and tests first, the smaller first among equals; a file that no longer fits is listed as
// omitted for size. Both lists, headings included, are counted against room before a body is kept,
// so a path is named whenever the lists fit, and the result never exceeds room.
func budgetFiles(files []fileDiff, room int) string {
	avail := room - noticeReserve
	if avail <= 0 {
		return ""
	}
	var removals []string
	var cands []candidate
	total := 0
	for i, f := range files {
		var b strings.Builder
		b.WriteString(f.header)
		goneLines, keptAdded, keptDeleted, kept := 0, 0, 0, 0
		for _, h := range f.hunks {
			if h.added == 0 && h.deleted > 0 {
				goneLines += h.deleted
				continue
			}
			b.WriteString(h.text)
			keptAdded, keptDeleted, kept = keptAdded+h.added, keptDeleted+h.deleted, kept+1
		}
		note := modeNote(f.header)
		if goneLines > 0 {
			removals = append(removals, f.path+"  +0 -"+strconv.Itoa(goneLines)+note+"\n")
		}
		if kept > 0 || len(f.hunks) == 0 {
			cands = append(cands, candidate{index: i, text: b.String(), rank: sourceRank(f.path),
				omitted: f.path + "  +" + strconv.Itoa(keptAdded) + " -" + strconv.Itoa(keptDeleted) + note + "\n"})
			total += b.Len()
		}
	}
	removed, used := listLines(removalHeading, removals, avail)
	left := avail - used

	order := slices.Clone(cands)
	slices.SortStableFunc(order, func(a, b candidate) int {
		if a.rank != b.rank {
			return a.rank - b.rank
		}
		return len(a.text) - len(b.text)
	})
	// The omitted list's heading and the line of every file not yet decided stay reserved, so a
	// kept body never leaves the list without room; when every body fits there is no list.
	keep := make(map[int]bool, len(order))
	bodies, omittedCost := 0, 0
	if total <= left {
		for _, c := range cands {
			keep[c.index] = true
		}
		bodies = total
	} else {
		tail := len(omittedHeading) + 2
		for _, c := range cands {
			tail += len(c.omitted)
		}
		for _, c := range order {
			tail -= len(c.omitted)
			if bodies+len(c.text)+omittedCost+tail <= left {
				keep[c.index] = true
				bodies += len(c.text)
			} else {
				omittedCost += len(c.omitted)
			}
		}
	}
	var out strings.Builder
	var omitted []string
	for _, c := range cands {
		if keep[c.index] {
			out.WriteString(c.text)
		} else {
			omitted = append(omitted, c.omitted)
		}
	}
	if out.Len() > 0 && !strings.HasSuffix(out.String(), "\n") {
		out.WriteByte('\n')
	}
	out.WriteString(removed)
	list, _ := listLines(omittedHeading, omitted, left-bodies)
	out.WriteString(list)
	return out.String()
}

// listLines is a heading and the lines that fit limit bytes with the heading, and the bytes it
// took; a line that does not fit ends the list with the count left, which noticeReserve covers.
func listLines(heading string, lines []string, limit int) (string, int) {
	if len(lines) == 0 {
		return "", 0
	}
	var b strings.Builder
	b.WriteString("\n" + heading + "\n")
	for i, l := range lines {
		if b.Len()+len(l) > limit {
			fmt.Fprintf(&b, "... and %d more files\n", len(lines)-i)
			break
		}
		b.WriteString(l)
	}
	return b.String(), b.Len()
}
