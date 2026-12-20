package uishots

import (
	"context"
	"errors"
	"fmt"
	"image/png"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"github.com/Shiftuia/faro/internal/fakebin"
)

// Viewport is a browser window size in CSS pixels.
type Viewport struct{ Width, Height int }

// Viewports are the sizes the script photographs: a laptop, the HQ iframe (the HQ sidebar takes about 300 of
// 1920 px), a large screen and the owner's phone (an iPhone, 390 x 844).
var Viewports = []Viewport{{1280, 800}, {1600, 900}, {2560, 1400}, {390, 844}}

// Page is one screen the script photographs, by the name its PNG carries.
type Page struct{ Name, Path string }

// Pages are the owner screen, the running task's page and the work types.
func Pages(fx Fixture) []Page {
	return []Page{
		{"screen", "/ui/"},
		{"task", "/ui/tasks/" + string(fx.Running)},
		{"work-types", "/ui/work-types"},
	}
}

// shotTimeout bounds one browser run: a page that never finishes loading must fail the script, not hang it.
const shotTimeout = 20 * time.Second

// Serve starts faro serve (the binary at faro) on the fixture's configuration in its own process group and returns
// a loopback address that reaches the owner socket, which is the only listener that serves /ui/ without a bearer,
// and a stop function that ends the server and the proxy. logs receives faro's own output.
func Serve(ctx context.Context, faro string, fx Fixture, socket string, logs *os.File) (addr string, stop func(), err error) {
	bin, err := stubAgy(filepath.Dir(fx.Config))
	if err != nil {
		return "", nil, err
	}
	cmd := exec.CommandContext(ctx, faro, "serve")
	// faro serve probes agy accounts' usage by running agy from PATH: the stub fails, so no real CLI runs and the
	// seeded windows stand (a failed probe records nothing).
	cmd.Env = append(os.Environ(), "FARO_CONFIG="+fx.Config, "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	cmd.Stdout, cmd.Stderr = logs, logs
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Start(); err != nil {
		return "", nil, fmt.Errorf("uishots: start faro serve: %w", err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		return "", nil, err
	}
	proxy := httputil.NewSingleHostReverseProxy(&url.URL{Scheme: "http", Host: "faro"})
	// Until faro binds its socket every poll fails; WaitReady reports that, the proxy need not.
	proxy.ErrorLog = log.New(io.Discard, "", 0)
	proxy.Transport = &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}
	server := &http.Server{Handler: proxy, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = server.Serve(listener) }()
	stop = func() {
		_ = server.Close()
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
		done := make(chan struct{})
		go func() { _ = cmd.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			<-done
		}
	}
	return listener.Addr().String(), stop, nil
}

// stubAgy writes an agy that only fails into a bin directory under dir and returns the directory.
func stubAgy(dir string) (string, error) {
	bin := filepath.Join(dir, "bin")
	if err := os.MkdirAll(bin, 0o700); err != nil {
		return "", err
	}
	return bin, fakebin.Write(filepath.Join(bin, "agy"), []byte("#!/bin/sh\nexit 1\n"), 0o700)
}

// WaitReady polls the owner screen until faro answers it or the deadline passes.
func WaitReady(ctx context.Context, addr string, limit time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/ui/", nil)
		if err != nil {
			return err
		}
		resp, err := http.DefaultClient.Do(req)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return errors.New("uishots: faro serve did not answer /ui/ in time")
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// Shoot writes one PNG of url at the viewport with a headless browser (chromium by name, or CHROMIUM) whose profile
// and temporary files live under scratch, and checks that the PNG has exactly the viewport's size.
func Shoot(ctx context.Context, scratch, url string, vp Viewport, out string) error {
	browser := os.Getenv("CHROMIUM")
	if browser == "" {
		browser = "chromium"
	}
	ctx, cancel := context.WithTimeout(ctx, shotTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, browser,
		"--headless", "--no-sandbox", "--disable-gpu", "--disable-dev-shm-usage", "--hide-scrollbars",
		"--no-first-run", "--disable-extensions", "--disable-background-networking", "--disable-sync",
		"--disable-crash-reporter", "--no-proxy-server", "--force-device-scale-factor=1",
		"--user-data-dir="+filepath.Join(scratch, "profile"),
		"--window-size="+strconv.Itoa(vp.Width)+","+strconv.Itoa(vp.Height),
		"--screenshot="+out, url)
	cmd.Env = append(os.Environ(), "HOME="+scratch, "TMPDIR="+scratch)
	// The browser forks helpers: one group, so the whole tree ends with the run.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 2 * time.Second
	output, err := cmd.CombinedOutput()
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	if err != nil {
		return fmt.Errorf("uishots: %s %s: %w\n%s", browser, url, err, output)
	}
	return checkSize(out, vp)
}

// checkSize reads the PNG's header and refuses a screenshot of another size than the viewport.
func checkSize(path string, vp Viewport) error {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("uishots: the browser wrote no screenshot: %w", err)
	}
	defer func() { _ = f.Close() }()
	cfg, err := png.DecodeConfig(f)
	if err != nil {
		return fmt.Errorf("uishots: %s is not a PNG: %w", path, err)
	}
	if cfg.Width != vp.Width || cfg.Height != vp.Height {
		return fmt.Errorf("uishots: %s is %dx%d, want %dx%d", path, cfg.Width, cfg.Height, vp.Width, vp.Height)
	}
	return nil
}
