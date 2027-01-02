package sqliteutil

import (
	"errors"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

// cloneFileOS uses clonefile(2), which takes paths, so no descriptor of src is
// ever opened or closed in this process.
func cloneFileOS(src, dst string) error {
	info, err := os.Lstat(src)
	if err != nil {
		return err
	}
	// The clone is created with the mode of its source.
	if info.Mode().Perm()&0o077 != 0 {
		return errors.New("source is not owner-only")
	}
	// clonefile creates its target. Keep the reserved file until that worked.
	staged := dst + "-clone"
	if err := unix.Clonefile(src, staged, unix.CLONE_NOFOLLOW|unix.CLONE_NOOWNERCOPY); err != nil {
		return err
	}
	// A clone also inherits timestamps, and rotation orders backups by them.
	now := time.Now()
	err = os.Chmod(staged, 0o600)
	if err == nil {
		err = os.Chtimes(staged, now, now)
	}
	if err == nil {
		err = os.Rename(staged, dst)
	}
	if err != nil {
		_ = os.Remove(staged)
	}
	return err
}
