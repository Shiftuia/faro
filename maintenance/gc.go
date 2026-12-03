package maintenance

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/store"
)

// ownerFile names the run a workspace or temp directory belongs to (worker's
// own marker, read here only).
const ownerFile = ".faro-owner"

// gc removes the raw CLI logs of runs ended before cli_log_retention_days,
// and the workspace and temp dir of runs ended before
// workspace_retention_days whose .faro-owner still names them. run_dirs_trimmed
// stays 0: trimming a run dir itself is later work.
func (m *Maintenance) gc(ctx context.Context) (contract.MaintenanceResultGC, error) {
	now := m.now().UTC()
	cliCutoff := now.AddDate(0, 0, -m.cfg.CLILogRetentionDays)
	wsCutoff := now.AddDate(0, 0, -m.cfg.WorkspaceRetentionDays)
	// The broader of the two cutoffs selects every candidate; each row is then
	// judged against its own retention.
	broad := cliCutoff
	if wsCutoff.After(broad) {
		broad = wsCutoff
	}
	rows, err := store.New(m.db).TerminalRunsEndedBefore(ctx, broad.Format(canonicalUTCLayout))
	if err != nil {
		return contract.MaintenanceResultGC{}, unavailable("terminal_runs")
	}
	var result contract.MaintenanceResultGC
	for _, row := range rows {
		if !row.EndedAt.Valid {
			continue
		}
		endedAt, err := time.Parse(canonicalUTCLayout, row.EndedAt.String)
		if err != nil {
			return contract.MaintenanceResultGC{}, unavailable("terminal_runs")
		}
		if endedAt.Before(cliCutoff) && row.RunDir.Valid {
			n, freed, err := removeRawLogs(filepath.Join(m.runRoot, row.RunDir.String))
			if err != nil {
				return contract.MaintenanceResultGC{}, unavailable("run_dir")
			}
			result.CLILogsRemoved += n
			result.BytesFreed += freed
		}
		if !endedAt.Before(wsCutoff) {
			continue
		}
		if row.WorkspacePath.Valid {
			removed, err := removeOwnedDir(row.WorkspacePath.String, m.workspaceRoot, row.ID)
			if err != nil {
				return contract.MaintenanceResultGC{}, unavailable("workspace")
			}
			if removed {
				result.WorkspacesRemoved++
			}
		}
		if row.TempDir.Valid {
			removed, err := removeOwnedDir(row.TempDir.String, m.tempRoot, row.ID)
			if err != nil {
				return contract.MaintenanceResultGC{}, unavailable("temp_dir")
			}
			if removed {
				result.TempDirsRemoved++
			}
		}
	}
	return result, nil
}

// removeRawLogs deletes the regular files inv-<digits>.stdout and
// inv-<digits>.stderr directly in dir, counting each removed file and its
// bytes; a missing dir is skipped. Nothing else in dir, the manifest and exit
// code included, is touched.
func removeRawLogs(dir string) (count, bytesFreed int, err error) {
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return 0, 0, nil
	}
	if err != nil {
		return 0, 0, err
	}
	for _, e := range entries {
		if !e.Type().IsRegular() || !isRawLogName(e.Name()) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			return count, bytesFreed, err
		}
		if err := os.Remove(filepath.Join(dir, e.Name())); err != nil {
			return count, bytesFreed, err
		}
		count++
		bytesFreed += int(info.Size())
	}
	return count, bytesFreed, nil
}

// isRawLogName reports the exact form inv-<digits>.stdout or
// inv-<digits>.stderr: a run's raw CLI log, never its manifest or exit code.
func isRawLogName(name string) bool {
	rest, ok := strings.CutPrefix(name, "inv-")
	if !ok {
		return false
	}
	digits, ok := strings.CutSuffix(rest, ".stdout")
	if !ok {
		digits, ok = strings.CutSuffix(rest, ".stderr")
	}
	return ok && digits != "" && isDigits(digits)
}

// removeOwnedDir removes path when it is a real directory inside root whose
// .faro-owner holds exactly runID, and reports whether it did. A path outside
// root, not a directory, or owned by another run (or unclaimed) is left alone.
func removeOwnedDir(path, root, runID string) (bool, error) {
	if !insideRoot(path, root) {
		return false, nil
	}
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.IsDir() {
		return false, nil
	}
	owner, err := readOwner(path)
	if err != nil {
		return false, err
	}
	if owner != runID {
		return false, nil
	}
	if err := os.RemoveAll(path); err != nil {
		return false, err
	}
	return true, nil
}

// insideRoot reports a cleaned path that lies inside root.
func insideRoot(path, root string) bool {
	path, root = filepath.Clean(path), filepath.Clean(root)
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == ".." {
		return false
	}
	return !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// readOwner returns the run a directory's .faro-owner names, empty when it
// holds none.
func readOwner(dir string) (string, error) {
	data, err := os.ReadFile(filepath.Join(dir, ownerFile))
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(data)), nil
}
