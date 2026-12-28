package maintenance

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/ownedfs"
	"github.com/Shiftuia/faro/store"
)

// trimRunDir removes every directory in an ended run's dir, such as its CLI's config dir, and keeps its files and
// links. It reports whether any went, the bytes they held and how many would not go. A run dir that is not a real
// directory below <run_root>/runs is left alone, so a damaged record never reaches inputs or deliveries, and so is
// that of an agent run whose transcript is not in the store: it may hold the only copy (ADR 0035).
func (m *Maintenance) trimRunDir(ctx context.Context, row store.TerminalRunsEndedBeforeRow) (trimmed bool, freed, failed int) {
	if row.ResolvedCli.Valid && !m.transcriptStored(row.TranscriptPath.String, contract.SHA256(row.TranscriptSha256.String)) {
		return false, 0, 0
	}
	dir := filepath.Join(m.runRoot, row.RunDir.String)
	if !ownedfs.UnderRoot(filepath.Join(m.runRoot, "runs"), dir) {
		return false, 0, 0
	}
	fail := func(path string, err error) {
		failed++
		slog.WarnContext(ctx, "maintenance_gc_removal_failed", "path", path, "error", err.Error())
	}
	// Lstat first: reading a link would list, and then remove, what it points at.
	info, err := os.Lstat(dir)
	if errors.Is(err, fs.ErrNotExist) || (err == nil && !info.IsDir()) {
		return false, 0, 0
	}
	if err != nil {
		fail(dir, err)
		return false, 0, failed
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		fail(dir, err)
		return false, 0, failed
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		path := filepath.Join(dir, e.Name())
		size := ownedfs.TreeBytes(path)
		if err := ownedfs.RemoveTree(path); err != nil {
			fail(path, err)
			continue
		}
		trimmed = true
		freed += size
	}
	return trimmed, freed, failed
}
