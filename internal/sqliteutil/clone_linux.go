package sqliteutil

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// cloneFileOS uses the FICLONE ioctl (btrfs, XFS and others).
func cloneFileOS(src, dst string) error {
	target, err := os.OpenFile(dst, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	// Deliberately never closed. Closing any descriptor of src drops every
	// POSIX lock this process holds on it, including SQLite's shared lock, and
	// another process could then take exclusive access to a file in use. This
	// costs one descriptor per backup until the process exits.
	source, err := unix.Open(src, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return errors.Join(err, target.Close())
	}
	return errors.Join(unix.IoctlFileClone(int(target.Fd()), source), target.Close())
}
