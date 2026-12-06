// Command uishots photographs faro's UI: it seeds a throwaway state, runs a built faro serve over it and writes
// one PNG per page and viewport. scripts/ui-shots.sh builds it and faro and runs it; it prints the PNG paths.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"github.com/Shiftuia/faro/internal/uishots"
)

// readyWithin bounds faro serve's start on the seeded state.
const readyWithin = 30 * time.Second

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	faro := flag.String("faro", "", "the built faro binary")
	work := flag.String("work", "", "an existing, empty, short scratch directory")
	out := flag.String("out", "", "the directory the PNGs go to")
	token := flag.String("token-line", "", "the line the runner adapter requires in an account's token file")
	flag.Parse()
	if *faro == "" || *work == "" || *out == "" || *token == "" {
		return fmt.Errorf("usage: uishots -faro BIN -work DIR -out DIR -token-line LINE")
	}
	state := filepath.Join(*work, "s")
	if err := os.Mkdir(state, 0o700); err != nil {
		return err
	}
	fx, err := uishots.Seed(ctx, state)
	if err != nil {
		return err
	}
	if err := uishots.WriteTokens(fx, *token); err != nil {
		return err
	}
	addr, stopServe, err := uishots.Serve(ctx, *faro, fx, filepath.Join(state, "api", "faro.sock"), os.Stderr)
	if err != nil {
		return err
	}
	defer stopServe()
	if err := uishots.WaitReady(ctx, addr, readyWithin); err != nil {
		return err
	}
	// A fresh directory: a PNG of an earlier run must not pass for this one's.
	if err := os.RemoveAll(*out); err != nil {
		return err
	}
	if err := os.MkdirAll(*out, 0o755); err != nil {
		return err
	}
	var written []string
	for _, vp := range uishots.Viewports {
		for _, page := range uishots.Pages(fx) {
			path := filepath.Join(*out, page.Name+"-"+strconv.Itoa(vp.Width)+"x"+strconv.Itoa(vp.Height)+".png")
			if err := uishots.Shoot(ctx, *work, "http://"+addr+page.Path, vp, path); err != nil {
				return err
			}
			written = append(written, path)
		}
	}
	for _, path := range written {
		_, _ = fmt.Fprintln(os.Stdout, path)
	}
	return nil
}
