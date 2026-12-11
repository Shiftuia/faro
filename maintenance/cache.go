package maintenance

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/Shiftuia/faro/ownedfs"
)

// gcToolchainCaches empties every declared toolchain cache (an [images.<key>] row naming
// cache_env) whose regular files, counted without following a link, exceed
// maintenance.toolchain_cache_max_mib, inside the one exclusive window m.gate bounds: no stage run
// is active when the window opens, and the scheduler admits no waiting execute or check run for as
// long as it stays open (run-isolation: "GC bounds the module caches"). A run already active holds
// the window closed; the sweep is skipped that pass, not failed. Per-entry age is not used, since a
// toolchain records no reliable access time of its own: GC owns the whole directory, so a cache
// over its bound is emptied whole, by the same fd-based removal a workspace's is, never following
// a link anywhere in the tree.
func (m *Maintenance) gcToolchainCaches(ctx context.Context) (trimmed, bytesFreed, failed int, err error) {
	if len(m.cacheDirs) == 0 {
		return 0, 0, 0, nil
	}
	exclusive, err := m.gate.BeginCacheTrim(ctx)
	if err != nil {
		return 0, 0, 0, unavailable("active_stage_runs")
	}
	if !exclusive {
		slog.InfoContext(ctx, "maintenance_gc_cache_trim_skipped", "reason", "dev runs active")
		return 0, 0, 0, nil
	}
	defer m.gate.EndCacheTrim()
	bound := int64(m.toolchainCacheMaxMiB) << 20
	for _, key := range slices.Sorted(maps.Keys(m.cacheDirs)) {
		dir := m.cacheDirs[key]
		before, serr := regularFileBytes(dir)
		if serr != nil {
			failed++
			slog.WarnContext(ctx, "maintenance_gc_removal_failed", "path", dir, "error", serr.Error())
			continue
		}
		if before <= bound {
			continue
		}
		emptyFailed := emptyToolchainCache(ctx, dir)
		after, _ := regularFileBytes(dir)
		bytesFreed += int(before - after)
		failed += emptyFailed
		if emptyFailed == 0 {
			trimmed++
		}
	}
	return trimmed, bytesFreed, failed, nil
}

// regularFileBytes sums the size of every regular file under dir, without following a link; 0
// for a dir that does not exist, the same as an empty, never-filled cache.
func regularFileBytes(dir string) (int64, error) {
	var total int64
	err := filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		total += info.Size()
		return nil
	})
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	return total, err
}

// emptyToolchainCache removes every entry directly under dir (a file, a directory such as a
// read-only Go module cache, or a link, never followed), counting each entry GC could not remove,
// logged by its own path. dir itself is kept, so the next run finds it ready to use again. An
// unwritable dir refuses every one of its entries alike, so GC checks it once and reports dir
// itself failed, rather than adding the owner's write bit to each entry only to find none can be
// unlinked from it.
func emptyToolchainCache(ctx context.Context, dir string) (failed int) {
	info, err := os.Lstat(dir)
	if err != nil {
		slog.WarnContext(ctx, "maintenance_gc_removal_failed", "path", dir, "error", err.Error())
		return 1
	}
	if info.Mode().Perm()&0o200 == 0 {
		slog.WarnContext(ctx, "maintenance_gc_removal_failed", "path", dir, "error", "cache directory is not writable")
		return 1
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		slog.WarnContext(ctx, "maintenance_gc_removal_failed", "path", dir, "error", err.Error())
		return 1
	}
	for _, e := range entries {
		path := filepath.Join(dir, e.Name())
		if err := ownedfs.RemoveTree(path); err != nil {
			failed++
			slog.WarnContext(ctx, "maintenance_gc_removal_failed", "path", path, "error", err.Error())
		}
	}
	return failed
}
