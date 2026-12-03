package maintenance

import (
	"context"
	"database/sql"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/store"

	// The only package besides store that opens a sqlite file directly: a
	// backup's own restore check, on a connection of its own.
	_ "modernc.org/sqlite"
)

// backupPrefix and backupSuffix mark a file as one of Faro's own backups: the
// exact form faro-<UTC nanosecond digits>.db, which sorts by time even for two
// made a second apart.
const (
	backupPrefix     = "faro-"
	backupSuffix     = ".db"
	backupTimeLayout = "20060102150405.000000000"
)

// backup writes a VACUUM INTO copy, verifies it restores before it is kept,
// and trims to backup_keep. A failed copy leaves nothing behind: backup_dir
// is never created, so an unusable one fails the write itself.
func (m *Maintenance) backup(ctx context.Context) (contract.MaintenanceResultBackup, error) {
	dir := string(m.cfg.BackupDir)
	tmp := filepath.Join(dir, ".faro-backup.tmp-"+strconv.FormatInt(m.now().UnixNano(), 10))
	if _, err := m.db.ExecContext(ctx, "VACUUM INTO ?", tmp); err != nil {
		_ = os.Remove(tmp)
		return contract.MaintenanceResultBackup{}, unavailable("backup_dir")
	}
	verdict, copyEvents, maxSeq, err := inspectCopy(ctx, tmp)
	if err != nil {
		_ = os.Remove(tmp)
		return contract.MaintenanceResultBackup{}, unavailable("backup_dir")
	}
	liveEvents, err := store.New(m.db).EventCountUpTo(ctx, maxSeq)
	if err != nil {
		_ = os.Remove(tmp)
		return contract.MaintenanceResultBackup{}, unavailable("backup_dir")
	}
	if verdict != "ok" || int64(copyEvents) != liveEvents {
		_ = os.Remove(tmp)
		return contract.MaintenanceResultBackup{}, internalFailure("restore_check_failed")
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		_ = os.Remove(tmp)
		return contract.MaintenanceResultBackup{}, unavailable("backup_dir")
	}
	name := backupPrefix + strings.ReplaceAll(m.now().UTC().Format(backupTimeLayout), ".", "") + backupSuffix
	final := filepath.Join(dir, name)
	if err := os.Rename(tmp, final); err != nil {
		_ = os.Remove(tmp)
		return contract.MaintenanceResultBackup{}, unavailable("backup_dir")
	}
	info, err := os.Stat(final)
	if err != nil {
		return contract.MaintenanceResultBackup{}, unavailable("backup_dir")
	}
	if err := trimBackups(dir, m.cfg.BackupKeep); err != nil {
		return contract.MaintenanceResultBackup{}, unavailable("backup_dir")
	}
	return contract.MaintenanceResultBackup{
		Path: contract.AbsPath(final), Bytes: int(info.Size()), EventCount: copyEvents, IntegrityOk: true,
	}, nil
}

// inspectCopy opens path as a database of its own, writing nothing beside it,
// and returns its integrity verdict, its own event count and the maximum seq
// those events reach.
func inspectCopy(ctx context.Context, path string) (verdict string, eventCount int, maxSeq int64, err error) {
	uri := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&immutable=1"}
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return "", 0, 0, err
	}
	defer func() { _ = db.Close() }()
	if err := db.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&verdict); err != nil {
		return "", 0, 0, err
	}
	if err := db.QueryRowContext(ctx, "SELECT count(*), coalesce(max(seq),0) FROM events").Scan(&eventCount, &maxSeq); err != nil {
		return "", 0, 0, err
	}
	return verdict, eventCount, maxSeq, nil
}

// trimBackups deletes the oldest of Faro's own faro-*.db regular files in dir
// beyond keep; a foreign file beside them is never touched.
func trimBackups(dir string, keep int) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var names []string
	for _, e := range entries {
		if e.Type().IsRegular() && isBackupName(e.Name()) {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	if keep < 0 {
		keep = 0
	}
	if len(names) <= keep {
		return nil
	}
	for _, name := range names[:len(names)-keep] {
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			return err
		}
	}
	return nil
}

// isBackupName reports the exact form faro-<digits>.db: one of Faro's own
// backups, never a foreign file beside them.
func isBackupName(name string) bool {
	rest, ok := strings.CutPrefix(name, backupPrefix)
	if !ok {
		return false
	}
	digits, ok := strings.CutSuffix(rest, backupSuffix)
	if !ok || digits == "" {
		return false
	}
	return isDigits(digits)
}

func isDigits(s string) bool {
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
