package maintenance

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/ownedfs"
	"github.com/Shiftuia/faro/store"
)

// backupPrefix and backupSuffix mark a file as one of Faro's own backups: the
// exact form faro-<UTC nanosecond digits>.db, which sorts by time even for two
// made a second apart.
const (
	backupPrefix     = "faro-"
	backupSuffix     = ".db"
	backupTimeLayout = "20060102150405.000000000"
)

// backup creates backup_dir (0700) if missing, writes a VACUUM INTO copy, verifies it restores
// before it is kept, and trims to backup_keep. A failed copy leaves nothing behind.
func (m *Maintenance) backup(ctx context.Context) (contract.MaintenanceResultBackup, error) {
	dir := string(m.cfg.BackupDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return contract.MaintenanceResultBackup{}, unavailable("backup_dir")
	}
	tmp := filepath.Join(dir, ".faro-backup.tmp-"+strconv.FormatInt(m.now().UnixNano(), 10))
	copyEvents, err := store.BackupInto(ctx, m.db, tmp)
	if errors.Is(err, store.ErrRestoreCheckFailed) {
		return contract.MaintenanceResultBackup{}, internalFailure("restore_check_failed")
	}
	if err != nil {
		return contract.MaintenanceResultBackup{}, unavailable("backup_dir")
	}
	if err := ownedfs.ChmodNoFollow(tmp, 0o600); err != nil {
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
