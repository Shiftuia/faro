package podman

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/Shiftuia/faro/internal/sshcmd"

	"golang.org/x/sys/unix"
)

// lockPoll is how often a run waiting for another's transfer of the same image looks at the lock again.
const lockPoll = 200 * time.Millisecond

// ImageTransfer moves a toolchain image from this host's podman to a node's, by its identity: the image ID,
// which a save and load keep while the ref does not. There is no registry.
type ImageTransfer struct {
	// Host is this host's podman, which holds the image by its ref.
	Host Transport
	// Node is the node, whose podman is reached by its alias.
	Node sshcmd.Remote
	// LockDir holds one lock file per node and image, so two runs of one image never transfer it twice. It must
	// be shared by every run: a unit's own TMPDIR is private to it.
	LockDir string
}

// nodePodman is the node's podman.
func (i ImageTransfer) nodePodman() Transport { return nodeTransport{remote: i.Node} }

// Ensure leaves the image ref names on the node and returns the ID it is created by there. A node that
// already holds the ID gets nothing moved.
func (i ImageTransfer) Ensure(ctx context.Context, ref string) (string, error) {
	out, err := output(i.Host.Podman(ctx, "image", "inspect", "--format", "{{.Id}}", ref))
	if err != nil {
		return "", err
	}
	id := strings.TrimPrefix(strings.TrimSpace(string(out)), "sha256:")
	if id == "" || strings.ContainsAny(id, " \t\r\n") {
		return "", fmt.Errorf("adapters/podman: image %s has no usable ID", ref)
	}
	if err := os.MkdirAll(i.LockDir, 0o700); err != nil {
		return "", fmt.Errorf("adapters/podman: image lock: %w", err)
	}
	unlock, err := lock(ctx, filepath.Join(i.LockDir, "faro-image-"+url.PathEscape(i.Node.Alias())+"-"+id+".lock"))
	if err != nil {
		return "", err
	}
	defer unlock()
	present, err := i.onNode(ctx, id)
	if err != nil || present {
		return id, err
	}
	return id, i.transfer(ctx, ref)
}

// onNode reports whether the node's podman holds the image: exit 0 is present, 1 absent, anything else, ssh's
// own failure among it, confirms nothing.
func (i ImageTransfer) onNode(ctx context.Context, id string) (bool, error) {
	_, err := output(i.nodePodman().Podman(ctx, "image", "exists", id))
	var exitErr *exec.ExitError
	switch {
	case err == nil:
		return true, nil
	case errors.As(err, &exitErr) && exitErr.ExitCode() == 1:
		return false, nil
	default:
		return false, err
	}
}

// transfer streams the image from this host's podman save into the node's podman load.
func (i ImageTransfer) transfer(ctx context.Context, ref string) error {
	read, write, err := os.Pipe()
	if err != nil {
		return err
	}
	var saveErr, loadErr bytes.Buffer
	save, load := i.Host.Podman(ctx, "save", ref), i.nodePodman().Podman(ctx, "load")
	save.Stdout, save.Stderr = write, &saveErr
	load.Stdin, load.Stderr = read, &loadErr
	if err := save.Start(); err != nil {
		_ = write.Close()
		_ = read.Close()
		return err
	}
	loadStarted := load.Start()
	// The children hold their ends now. This process's own would keep the load from ever seeing the end, and
	// its read end would keep a save whose load died from getting EPIPE, blocking it on a full pipe.
	_ = write.Close()
	_ = read.Close()
	if loadStarted != nil {
		_ = save.Process.Kill()
		_ = save.Wait()
		return loadStarted
	}
	saved, loaded := save.Wait(), load.Wait()
	// The load's own failure is the cause: a save that lost its reader only reports the broken pipe.
	if loaded != nil {
		return fmt.Errorf("adapters/podman: load %s: %w: %s", ref, loaded, strings.TrimSpace(loadErr.String()))
	}
	if saved != nil {
		return fmt.Errorf("adapters/podman: save %s: %w: %s", ref, saved, strings.TrimSpace(saveErr.String()))
	}
	return nil
}

// lock takes an exclusive lock on the file at path, made if need be, polling while another holds it so ctx
// ends the wait; the returned func releases it.
func lock(ctx context.Context, path string) (func(), error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("adapters/podman: image lock: %w", err)
	}
	for {
		err := unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if err == nil {
			return func() { _ = file.Close() }, nil
		}
		if !errors.Is(err, unix.EWOULDBLOCK) {
			_ = file.Close()
			return nil, fmt.Errorf("adapters/podman: image lock: %w", err)
		}
		select {
		case <-ctx.Done():
			_ = file.Close()
			return nil, ctx.Err()
		case <-time.After(lockPoll):
		}
	}
}
