package step8_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"unsafe"

	"github.com/Shiftuia/faro/contract"
	"golang.org/x/sys/unix"
)

// AC-6. When the normal temp root is out of inodes, a fallback belonging
// to another run must remain untouched and must never be used for launch.
func TestPrepareDoesNotTakeForeignTempFallback(t *testing.T) {
	scenario(t, "none", func(b *lab) {
		t := b.t
		run := b.admitted(b.intake("foreign-temp-fallback"), "execute")
		j := *b.capacity(contract.Job{StageRunID: run}).Job
		fallback := b.file(j, "tmp")
		must(t, os.MkdirAll(fallback, 0700))
		owner := filepath.Join(fallback, ".faro-owner")
		foreign := string(id(918))
		must(t, os.WriteFile(owner, []byte(foreign), 0600))
		must(t, os.MkdirAll(string(j.Paths.Workspace), 0700))
		must(t, os.WriteFile(filepath.Join(string(j.Paths.Workspace), ".faro-owner"), []byte(j.StageRunID), 0600))
		sender := b.sender
		b.sender = mkdirPressure{sender.Send}
		b.redispatch(run)
		b.until("fallback refused or unexpectedly used", func() bool {
			return b.state(j) == "failed" || b.units.callCounts().starts > 0
		})
		want(t, string(read(t, owner)), foreign)
		want(t, b.units.callCounts().starts, 0)
		b.terminal(j, "failed", "spawn_error")
		b.noPayload(j)
	})
}

// Check the fault injection independently of worker behavior and verify that
// unrelated threads can still create directories.
func TestMkdirPressureFixture(t *testing.T) {
	root := t.TempDir()
	result := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		if err := denyMkdirWithENOSPC(); err != nil {
			result <- err
			return
		}
		err := os.Mkdir(filepath.Join(root, "restricted"), 0700)
		if writeErr := os.WriteFile(filepath.Join(root, "allowed-file"), nil, 0600); writeErr != nil {
			err = writeErr
		}
		result <- err
	}()
	if err := <-result; !errors.Is(err, unix.ENOSPC) {
		t.Fatalf("mkdir under inode pressure returned %v, want ENOSPC", err)
	}
	must(t, os.Mkdir(filepath.Join(root, "unrestricted"), 0700))
}

type mkdirPressure struct {
	send func(context.Context, contract.CommandRecord, int64) error
}

func (p mkdirPressure) Send(ctx context.Context, cmd contract.CommandRecord, attempt int64) error {
	// An exiting locked goroutine retires its thread and the filter with it.
	runtime.LockOSThread()
	if err := denyMkdirWithENOSPC(); err != nil {
		return err
	}
	return p.send(ctx, cmd, attempt)
}

func denyMkdirWithENOSPC() error {
	filter := []unix.SockFilter{
		{Code: unix.BPF_LD | unix.BPF_W | unix.BPF_ABS, K: 0}, // seccomp_data.nr
		{Code: unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K, K: unix.SYS_MKDIRAT, Jf: 1},
		{Code: unix.BPF_RET | unix.BPF_K, K: unix.SECCOMP_RET_ERRNO | uint32(unix.ENOSPC)},
		{Code: unix.BPF_RET | unix.BPF_K, K: unix.SECCOMP_RET_ALLOW},
	}
	program := unix.SockFprog{Len: uint16(len(filter)), Filter: &filter[0]}
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return err
	}
	_, _, errno := unix.Syscall6(unix.SYS_PRCTL, unix.PR_SET_SECCOMP, unix.SECCOMP_MODE_FILTER,
		uintptr(unsafe.Pointer(&program)), 0, 0, 0)
	if errno != 0 {
		return errno
	}
	return nil
}
