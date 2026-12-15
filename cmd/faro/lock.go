package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"github.com/BurntSushi/toml"
	"github.com/Shiftuia/faro/config"
	"github.com/Shiftuia/faro/contract"
)

// serverPaths are the settings of the config file that are read before, or
// without, its semantic validation.
type serverPaths struct{ lock, socket, runRoot, transcripts string }

// readServerPaths reads only server.state_dir, server.lock_file, server.unix_socket, server.run_root
// and server.transcripts_dir from bytes the caller read once, so a second process with a faulty
// config still loses on the lock and changes nothing, and a client finds the socket, and the files
// a transcript read needs, without loading the daemon's whole configuration. An omitted one
// defaults under state_dir, as config.Load also fills them (config.DefaultStatePath). Malformed TOML and a missing, mistyped or relative
// path are schema_invalid.
func readServerPaths(configFile string, data []byte) (serverPaths, error) {
	var partial struct {
		Server map[string]any `toml:"server"`
	}
	if _, err := toml.Decode(string(data), &partial); err != nil {
		return serverPaths{}, &codedError{codeSchemaInvalid, fmt.Errorf("read server paths of %s: %w", configFile, err)}
	}
	stateDir, ok := partial.Server["state_dir"].(string)
	if !ok || !filepath.IsAbs(stateDir) {
		return serverPaths{}, &codedError{codeSchemaInvalid,
			fmt.Errorf("server.state_dir in %s is not an absolute path string", configFile)}
	}
	var paths serverPaths
	for _, field := range []struct {
		key  string
		leaf string
		to   *string
	}{
		{"lock_file", "faro.lock", &paths.lock}, {"unix_socket", "faro.sock", &paths.socket},
		{"run_root", config.RunRootLeaf, &paths.runRoot}, {"transcripts_dir", config.TranscriptsLeaf, &paths.transcripts},
	} {
		value, present := partial.Server[field.key]
		if !present {
			*field.to = string(config.DefaultStatePath(contract.AbsPath(stateDir), field.leaf))
			continue
		}
		str, ok := value.(string)
		if !ok || !filepath.IsAbs(str) {
			return serverPaths{}, &codedError{codeSchemaInvalid,
				fmt.Errorf("server.%s in %s is not an absolute path string", field.key, configFile)}
		}
		*field.to = str
	}
	return paths, nil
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

// lockedResources are the holds that keep a second process off the data
// directory and the socket pathname of this one, whatever lock file it names.
type lockedResources []*processLock

func (l lockedResources) release() {
	for _, held := range l {
		held.release()
	}
}

// lockResources takes, without waiting, the exclusive hold on the data directory
// itself and on a lock file beside the socket path.
func lockResources(cfg contract.Config) (lockedResources, error) {
	data := string(cfg.Server.DataDir)
	if err := os.MkdirAll(data, 0o700); err != nil {
		return nil, fmt.Errorf("create data directory: %w", err)
	}
	dir, err := os.Open(data)
	if err != nil {
		return nil, fmt.Errorf("open data directory %s: %w", data, err)
	}
	held := lockedResources{}
	if err := flockNB(dir); err != nil {
		_ = dir.Close()
		return nil, fmt.Errorf("data directory %s is locked by another faro process: %w", data, err)
	}
	held = append(held, &processLock{file: dir})
	socket := string(cfg.Server.UnixSocket)
	if err := requirePrivateDir(filepath.Dir(socket)); err != nil {
		held.release()
		return nil, err
	}
	file, err := os.OpenFile(socket+".lock", os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		held.release()
		return nil, fmt.Errorf("open socket lock %s.lock: %w", socket, err)
	}
	if err := flockNB(file); err != nil {
		_ = file.Close()
		held.release()
		return nil, fmt.Errorf("socket %s is locked by another faro process: %w", socket, err)
	}
	return append(held, &processLock{file: file}), nil
}

func flockNB(file *os.File) error {
	return syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
}

// requirePrivateDir creates dir when it is missing and refuses one that another
// user could change: a socket pathname there could be swapped under the check.
func requirePrivateDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create socket directory: %w", err)
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return fmt.Errorf("socket directory %s: %w", dir, err)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !info.IsDir() || !ok || stat.Uid != uint32(os.Geteuid()) || info.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("socket directory %s must be a directory owned by the daemon's user "+
			"and writable by no one else", dir)
	}
	return nil
}
