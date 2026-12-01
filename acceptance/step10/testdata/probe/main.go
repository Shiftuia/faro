// The image's runner is a local probe with no model credentials or API calls.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"
)

type input struct {
	Mode      string
	HostPort  string `json:"host_port"`
	Forbidden []string
}

func main() {
	if slices.Contains(os.Args, "--step10-version") {
		fmt.Println("faro-step10-synthetic-probe")
		return
	}
	if err := probe(); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func probe() error {
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGTERM)
	defer signal.Stop(signals)
	raw, err := os.ReadFile("probe.json")
	if err != nil {
		return err
	}
	var cfg input
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return err
	}
	report, err := inspect(cfg)
	if err != nil {
		return err
	}
	if _, err := io.Copy(io.Discard, os.Stdin); err != nil {
		return err
	}
	if err := json.NewEncoder(os.Stdout).Encode(report); err != nil {
		return err
	}
	if cfg.Mode == "oom" {
		return allocateWhenArmed(signals)
	}
	<-signals
	return nil
}

func inspect(cfg input) (map[string]any, error) {
	pid1, err := os.ReadFile("/proc/1/comm")
	if err != nil {
		return nil, err
	}
	status, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return nil, err
	}
	interfaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(interfaces))
	for _, nic := range interfaces {
		names = append(names, nic.Name)
	}
	visible := []string{}
	for _, path := range cfg.Forbidden {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			visible = append(visible, path)
		}
	}
	network := false
	if conn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", cfg.HostPort), 500*time.Millisecond); err == nil {
		network = true
		_ = conn.Close()
	}
	var fs syscall.Statfs_t
	if err := syscall.Statfs("/tmp", &fs); err != nil {
		return nil, err
	}
	tmp, err := os.CreateTemp("/tmp", "faro-probe-")
	if err != nil {
		return nil, err
	}
	if err := tmp.Close(); err != nil {
		return nil, err
	}
	if err := os.Remove(tmp.Name()); err != nil {
		return nil, err
	}
	mounts, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return nil, err
	}
	work, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"type": "system", "subtype": "step10_probe", "uid": os.Getuid(), "pid1": strings.TrimSpace(string(pid1)),
		"cap_eff": field(string(status), "CapEff"), "no_new_privileges": field(string(status), "NoNewPrivs"),
		"visible": visible, "interfaces": names, "host_network": network, "tmpfs": fs.Type == 0x01021994,
		"workspace_ro": readOnlyMount(string(mounts), work) && !canCreate("refused-write"),
		"rootfs_ro":    readOnlyMount(string(mounts), "/"),
		"tmpdir":       os.Getenv("TMPDIR"), "gotmpdir": os.Getenv("GOTMPDIR"),
	}, nil
}

func readOnlyMount(mounts, path string) bool {
	var selected string
	var ro bool
	for line := range strings.SplitSeq(mounts, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 6 {
			continue
		}
		mount := fields[4]
		if len(mount) >= len(selected) && (path == mount || strings.HasPrefix(path, strings.TrimSuffix(mount, "/")+"/")) {
			selected, ro = mount, slices.Contains(strings.Split(fields[5], ","), "ro")
		}
	}
	return ro
}

func canCreate(path string) bool {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return false
	}
	_ = f.Close()
	_ = os.Remove(path)
	return true
}

func field(body, name string) string {
	for line := range strings.SplitSeq(body, "\n") {
		if value, ok := strings.CutPrefix(line, name+":"); ok {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func allocateWhenArmed(signals <-chan os.Signal) error {
	home := os.Getenv("CLAUDE_CONFIG_DIR")
	if home == "" {
		return errors.New("probe missing its dedicated account mount")
	}
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-signals:
			return nil
		case <-tick.C:
			_, err := os.Stat(filepath.Join(home, "start-oom"))
			switch {
			case err == nil:
				// An armed probe consumes its trigger so a later retry stays idle.
				if err := os.Remove(filepath.Join(home, "start-oom")); err != nil {
					return err
				}
				return pressure()
			case !errors.Is(err, os.ErrNotExist):
				return err
			}
		}
	}
}

func pressure() error {
	const mib = 1 << 20
	// The lease is verified by the test before arming this bounded allocation.
	var held [][]byte
	for range 56 {
		block := make([]byte, 16*mib)
		for page := 0; page < len(block); page += os.Getpagesize() {
			block[page] = 1
		}
		held = append(held, block)
	}
	runtime.KeepAlive(held)
	return errors.New("probe survived 896 MiB inside the 768 MiB lease")
}
