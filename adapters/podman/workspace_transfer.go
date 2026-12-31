package podman

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/internal/sshcmd"
	"github.com/Shiftuia/faro/worker/prepare"
)

// removeTimeout bounds the removal of a run's files from the node: it runs after a run was stopped, so it
// has a context of its own.
const removeTimeout = 30 * time.Second

// WorkspaceTransfer puts a check run's files on a node, at the paths they have on this host, and takes them
// off again.
type WorkspaceTransfer struct {
	Node sshcmd.Remote
	// GitTimeout is how long the git that makes a workspace self-contained may make no progress; zero leaves only ctx.
	GitTimeout time.Duration
}

// run runs argv on the node and returns its stdout.
func (w WorkspaceTransfer) run(ctx context.Context, argv ...string) ([]byte, error) {
	return output(w.Node.Command(ctx, argv...))
}

// Require finds every read-only source of job's launch on the node, which Faro never creates: one it lacks
// ends the run toolchain_missing before anything is moved there.
func (w WorkspaceTransfer) Require(ctx context.Context, job contract.Job) error {
	for _, source := range sources(job, true) {
		_, err := w.run(ctx, "test", "-e", source)
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
			return fmt.Errorf("adapters/podman: read-only source %s is missing on the node: %w", source, prepare.ErrToolchainMissing)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// Push leaves job's workspace on the node as an exact copy of this host's, at the same path, its checkouts first
// made self-contained, as the node has no clone to borrow from, and makes the
// directories the container mounts read-write: its caches and its scratch. The copy is sent whole and compressed,
// with nothing on the node as its basis, and the bytes it sent are logged. Directory times are the node's
// own, so a sweep reads the time of the push, not of the checkout.
func (w WorkspaceTransfer) Push(ctx context.Context, job contract.Job) error {
	if err := prepare.SelfContain(ctx, w.GitTimeout, job); err != nil {
		return err
	}
	workspace := string(job.Paths.Workspace)
	dirs := append([]string{workspace}, sources(job, false)...)
	if dev := job.Dev; dev != nil && dev.Launch != nil && dev.Launch.ScratchDir != nil {
		dirs = append(dirs, string(*dev.Launch.ScratchDir))
	}
	if _, err := w.run(ctx, append([]string{"mkdir", "-p", "-m", "0700", "--"}, dirs...)...); err != nil {
		return err
	}
	// A trailing slash copies the contents into the destination directory made above.
	// --no-human-readable keeps the totals --stats prints plain numbers.
	stats, err := output(exec.CommandContext(ctx, "rsync", "-a", "-z", "--delete", "--omit-dir-times",
		"--stats", "--no-human-readable", "-e", rsh(), "--", workspace+"/", w.Node.Alias()+":"+workspace+"/"))
	if err != nil {
		return err
	}
	run := []any{"stage_run_id", string(job.StageRunID), "node", w.Node.Alias()}
	// The workspace arrived: a total that cannot be read costs the measurement, never the check.
	if sent, err := bytesSent(stats); err != nil {
		slog.Warn("node_workspace_bytes_unknown", append(run, "error", err.Error())...)
	} else {
		slog.Info("node_workspace_pushed", append(run, "bytes_sent", sent)...)
	}
	return nil
}

// bytesSent is what rsync's --stats totals say crossed the wire to the node.
func bytesSent(stats []byte) (int64, error) {
	for line := range strings.Lines(string(stats)) {
		if total, ok := strings.CutPrefix(line, "Total bytes sent: "); ok {
			return strconv.ParseInt(strings.TrimSpace(total), 10, 64)
		}
	}
	return 0, errors.New("adapters/podman: rsync printed no total of bytes sent")
}

// rsh is the remote shell rsync reaches the node with: ssh with the options every call of Faro's has.
func rsh() string {
	words := append([]string{"ssh"}, sshcmd.Options()...)
	for i, w := range words {
		words[i] = sshcmd.Quote(w)
	}
	return strings.Join(words, " ")
}

// Remove takes job's workspace and scratch off the node, with a context of its own. A path already gone is
// no failure.
func (w WorkspaceTransfer) Remove(job contract.Job) error {
	ctx, cancel := context.WithTimeout(context.Background(), removeTimeout)
	defer cancel()
	paths := []string{string(job.Paths.Workspace)}
	if dev := job.Dev; dev != nil && dev.Launch != nil && dev.Launch.ScratchDir != nil {
		paths = append(paths, string(*dev.Launch.ScratchDir))
	}
	_, err := w.run(ctx, append([]string{"sh", "-c", removeScript, "sh"}, paths...)...)
	return err
}

// removeScript removes the paths it is given, directories a failed run left unwritable among them.
const removeScript = `for p; do
chmod -R u+rwx -- "$p" 2>/dev/null
rm -rf -- "$p"
done
`

// removeEach is removeScript as the command find runs on every directory it matches.
const removeEach = "-exec sh -c '" + removeScript + "' sh {} +"

// sweepScript removes what a run that died without its cleanup left on the node, older than $3 minutes: its
// workspace (a directory of a run id's 32 characters in the workspace root, $1), its scratch (two levels
// under the temp root, $2) and the run's temp directories that hold nothing now. A root the node lacks has
// nothing to sweep.
const sweepScript = `if [ -d "$1" ]; then
find "$1" -mindepth 1 -maxdepth 1 -type d -name '????????????????????????????????' -mmin "+$3" ` + removeEach + `
fi
if [ -d "$2" ]; then
find "$2" -mindepth 2 -maxdepth 2 -type d -name scratch -mmin "+$3" ` + removeEach + `
find "$2" -mindepth 1 -maxdepth 1 -type d -empty -mmin "+$3" -exec rmdir -- {} +
fi
`

// Sweep removes the leftovers of earlier runs older than age from the roots job's own paths sit in: other
// runs' workspaces and scratch. The job's own temp root is the one its scratch lies in, which a repo may
// have moved from the configured one.
func (w WorkspaceTransfer) Sweep(ctx context.Context, job contract.Job, age time.Duration) error {
	tempRoot := string(job.Paths.TempRoot)
	if dev := job.Dev; dev != nil && dev.Launch != nil && dev.Launch.ScratchDir != nil {
		tempRoot = filepath.Dir(filepath.Dir(string(*dev.Launch.ScratchDir)))
	}
	_, err := w.run(ctx, "sh", "-c", sweepScript, "sh", filepath.Dir(string(job.Paths.Workspace)), tempRoot, sweepMinutes(age))
	return err
}

// sweepMinutes is age in whole minutes, rounded up so a directory younger than age is never swept.
func sweepMinutes(age time.Duration) string {
	return strconv.Itoa(int((age + time.Minute - 1) / time.Minute))
}

// sources are the host paths job's launch mounts: the read-only ones, or the read-write ones.
func sources(job contract.Job, readOnly bool) []string {
	if job.Dev == nil || job.Dev.Launch == nil {
		return nil
	}
	var out []string
	for _, m := range job.Dev.Launch.Mounts {
		if m.ReadOnly == readOnly {
			out = append(out, string(m.Source))
		}
	}
	return out
}
