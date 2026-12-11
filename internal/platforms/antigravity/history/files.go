package antigravityhistory

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// resolveRoot canonicalizes existing ancestors but does not create missing
// directories. A dangling symlink is an error, not an expected directory.
func resolveRoot(path string) (string, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if err == nil {
		info, err := os.Stat(resolved)
		if err != nil {
			return "", err
		}
		if !info.IsDir() {
			return "", errors.New("native data path is not a directory")
		}
		return resolved, nil
	}
	if !errors.Is(err, os.ErrNotExist) || filepath.Dir(path) == path {
		return "", err
	}
	if _, check := os.Lstat(path); !errors.Is(check, os.ErrNotExist) {
		return "", err
	}
	parent, err := resolveRoot(filepath.Dir(path))
	if err != nil {
		return "", err
	}
	return filepath.Join(parent, filepath.Base(path)), nil
}

// openRoot refuses symlinks introduced after the source path was resolved.
// Use the checked directory handles rather than re-opening the absolute path.
func (i *Index) openRoot() (*os.Root, error) {
	root, err := os.OpenRoot(string(filepath.Separator))
	if err != nil {
		return nil, err
	}
	for part := range strings.SplitSeq(strings.TrimPrefix(i.root, string(filepath.Separator)), string(filepath.Separator)) {
		if part == "" {
			continue
		}
		next, err := openDirectory(root, part)
		_ = root.Close()
		if err != nil {
			return nil, err
		}
		root = next
	}
	return root, nil
}

func openDirectory(root *os.Root, part string) (*os.Root, error) {
	before, err := root.Lstat(part)
	if err != nil {
		return nil, err
	}
	if !before.IsDir() {
		return nil, errors.New("native store path component is not a directory")
	}
	next, err := root.OpenRoot(part)
	if err != nil {
		return nil, err
	}
	after, err := next.Stat(".")
	if err != nil || !os.SameFile(before, after) {
		_ = next.Close()
		return nil, errors.New("native store directory changed during open")
	}
	return next, nil
}

type fingerprint struct {
	present     bool
	dev, inode  uint64
	size, mtime int64
	ctime       int64
}

// Device numbers are signed on Darwin and unsigned on Linux.
func deviceNumber[T ~int32 | ~uint32 | ~uint64](dev T) uint64 {
	return uint64(dev)
}

func statFile(file *os.File) (fingerprint, error) {
	var st unix.Stat_t
	if err := unix.Fstat(int(file.Fd()), &st); err != nil {
		return fingerprint{}, err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG {
		return fingerprint{}, errors.New("native history path is not a regular file")
	}
	return fingerprint{true, deviceNumber(st.Dev), st.Ino, st.Size, st.Mtim.Nano(), st.Ctim.Nano()}, nil
}

func openRegular(root *os.Root, path string) (*os.File, fingerprint, error) {
	info, err := root.Lstat(path)
	if err != nil {
		return nil, fingerprint{}, err
	}
	if !info.Mode().IsRegular() {
		return nil, fingerprint{}, errors.New("native history path is not a regular file")
	}
	// Nonblocking open prevents a FIFO substituted after Lstat from stalling
	// ingestion. os.Root confines symlinks substituted in that interval.
	file, err := root.OpenFile(path, os.O_RDONLY|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, fingerprint{}, err
	}
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) {
		_ = file.Close()
		return nil, fingerprint{}, errors.New("native history path changed during open")
	}
	fp, err := statFile(file)
	if err != nil {
		_ = file.Close()
		return nil, fingerprint{}, err
	}
	return file, fp, nil
}

func fileFingerprint(root *os.Root, path string) (fingerprint, error) {
	file, fp, err := openRegular(root, path)
	if errors.Is(err, os.ErrNotExist) {
		return fingerprint{}, nil
	}
	if err != nil {
		return fingerprint{}, err
	}
	_ = file.Close()
	return fp, nil
}

func historyVersion(modified string, fp fingerprint) string {
	if !fp.present {
		return fmt.Sprintf("%q:missing", modified)
	}
	return fmt.Sprintf("v2:%q:%d:%d:%d:%d:%d", modified, fp.dev, fp.inode, fp.size, fp.mtime, fp.ctime)
}
