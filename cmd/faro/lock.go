package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"github.com/BurntSushi/toml"
)

// serverPaths are the settings of the config file that are read before, or
// without, its semantic validation.
type serverPaths struct{ lock, socket string }

// readServerPaths reads only server.lock_file and server.unix_socket, so a second
// process with a faulty config still loses on the lock and changes nothing, and a
// client finds the socket without loading the daemon's whole configuration.
func readServerPaths(config string) (serverPaths, error) {
	var partial struct {
		Server struct {
			LockFile   string `toml:"lock_file"`
			UnixSocket string `toml:"unix_socket"`
		} `toml:"server"`
	}
	if _, err := toml.DecodeFile(config, &partial); err != nil {
		return serverPaths{}, fmt.Errorf("read server paths of %s: %w", config, err)
	}
	return serverPaths{lock: partial.Server.LockFile, socket: partial.Server.UnixSocket}, nil
}

// processLock is the exclusive hold on the configured lock file that makes this
// process the only writer. The kernel drops it when the process ends, however it
// ends.
type processLock struct{ file *os.File }

// acquireLock takes the lock without waiting. A file that is already there is
// opened as it is, never truncated or replaced.
func acquireLock(path string) (*processLock, error) {
	if !filepath.IsAbs(path) {
		return nil, errors.New("server.lock_file is not an absolute path")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("create lock directory: %w", err)
	}
	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open lock file %s: %w", path, err)
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = file.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, fmt.Errorf("lock file %s is held by another faro process", path)
		}
		return nil, fmt.Errorf("lock file %s: %w", path, err)
	}
	return &processLock{file: file}, nil
}

func (l *processLock) release() { _ = l.file.Close() }
