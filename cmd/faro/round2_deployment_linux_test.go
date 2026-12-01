//go:build linux

package main

import (
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"golang.org/x/sys/unix"
)

func TestStep10bDeploymentIDPublication(t *testing.T) {
	t.Run("locked-atomic-and-stable", func(t *testing.T) {
		f := newServeFixture(t)
		t.Setenv("FARO_CONFIG", f.configPath)
		t.Setenv(agentImageEnv, testImage)
		t.Setenv(modelProxySocketEnv, f.path("model.sock"))
		dir := f.path("data")
		cfg := contract.Config{}
		cfg.Server.DataDir, cfg.Server.UnixSocket = contract.AbsPath(dir), contract.AbsPath(f.path("api/faro.sock"))
		held, err := lockResources(cfg)
		round2Must(t, err)
		defer held.release()
		fd, err := unix.InotifyInit1(unix.IN_CLOEXEC | unix.IN_NONBLOCK)
		round2Must(t, err)
		t.Cleanup(func() { round2Must(t, unix.Close(fd)) })
		_, err = unix.InotifyAddWatch(fd, dir, unix.IN_CREATE|unix.IN_MOVED_TO|unix.IN_MODIFY)
		round2Must(t, err)

		if err := serve(t.Context()); err == nil || !strings.Contains(err.Error(), "data directory") || !strings.Contains(err.Error(), "locked") {
			t.Fatalf("contending production serve did not refuse the locked data directory: %v", err)
		}
		if _, err := os.Stat(filepath.Join(dir, deploymentFile)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("contending serve touched the deployment ID under someone else's lock: %v", err)
		}
		first, err := readOrCreateDeploymentID(dir)
		round2Must(t, err)
		again, err := readOrCreateDeploymentID(dir)
		round2Must(t, err)
		if !isUUID(string(first)) || string(first)[14] != '7' || first != again ||
			strings.TrimSpace(string(round2Read(t, filepath.Join(dir, deploymentFile)))) != string(first) {
			t.Fatalf("first use did not persist a stable UUIDv7: generated=%q reread=%q", first, again)
		}
		var events [4096]byte
		n, err := unix.Read(fd, events[:])
		round2Must(t, err)
		published := false
		for rest := events[:n]; len(rest) >= unix.SizeofInotifyEvent; {
			mask := binary.NativeEndian.Uint32(rest[4:8])
			length := int(binary.NativeEndian.Uint32(rest[12:16]))
			name := strings.TrimRight(string(rest[unix.SizeofInotifyEvent:unix.SizeofInotifyEvent+length]), "\x00")
			rest = rest[unix.SizeofInotifyEvent+length:]
			if name != deploymentFile {
				continue
			}
			published = published || mask&(unix.IN_CREATE|unix.IN_MOVED_TO) != 0
			if mask&unix.IN_MODIFY != 0 {
				t.Errorf("final deployment ID was written after publication (inotify mask %#x)", mask)
			}
		}
		if !published {
			t.Error("did not observe deployment ID publication")
		}
	})
	t.Run("malformed-existing-file", func(t *testing.T) {
		for _, invalid := range []string{"", "not-a-uuid", "0193a5d0-0001-4000-8000-00000000fa22", "0193a5d0-0001-7000-0000-00000000fa22"} {
			dir := t.TempDir()
			path := filepath.Join(dir, deploymentFile)
			round2Write(t, path, []byte(invalid))
			id, err := readOrCreateDeploymentID(dir)
			if err == nil || id != "" {
				t.Errorf("invalid persisted deployment ID %q was accepted: %q %v", invalid, id, err)
			}
			if raw := string(round2Read(t, path)); raw != invalid {
				t.Errorf("invalid deployment file was silently replaced: %q", raw)
			}
		}
	})
}
