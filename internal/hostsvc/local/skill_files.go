package local

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/ocman/ocman/internal/git"
	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/platforms"
)

func (h *Host) BrowseSkillFiles(ctx context.Context, skillPath, path string) (*hostsvc.SkillFilesResult, error) {
	if !filepath.IsAbs(skillPath) || filepath.Base(skillPath) != "SKILL.md" || filepath.Dir(filepath.Clean(skillPath)) == string(filepath.Separator) {
		return nil, platforms.ErrNotFound
	}
	root, err := os.OpenRoot(filepath.Dir(skillPath))
	if err != nil {
		return nil, skillFileError(err)
	}
	defer func() { _ = root.Close() }()
	if info, err := root.Lstat("SKILL.md"); err != nil || !info.Mode().IsRegular() {
		return nil, platforms.ErrNotFound
	}
	if path == "" {
		list, err := listSkillFiles(ctx, root)
		return &hostsvc.SkillFilesResult{List: list}, err
	}
	if !fs.ValidPath(path) || path == "." || strings.Contains("/"+strings.ToLower(path)+"/", "/.git/") {
		return nil, platforms.ErrNotFound
	}
	// Refuse links (including ones pointing inside the skill). os.Root also
	// prevents an escaping symlink swapped in between the check and open.
	parts := strings.Split(path, "/")
	for i := range parts {
		prefix := strings.Join(parts[:i+1], "/")
		info, err := root.Lstat(prefix)
		if err != nil {
			return nil, skillFileError(err)
		}
		if (prefix == path && !info.Mode().IsRegular()) || (prefix != path && !info.IsDir()) {
			return nil, platforms.ErrNotFound
		}
	}
	f, err := root.OpenFile(path, os.O_RDONLY|unix.O_NONBLOCK, 0)
	if err != nil {
		// Don't expose owner-local paths in a failed preview.
		return nil, platforms.ErrNotFound
	}
	defer func() { _ = f.Close() }()
	file, err := git.ReadPreview(f, path)
	if errors.Is(err, git.ErrFileNotFound) {
		err = platforms.ErrNotFound
	}
	return &hostsvc.SkillFilesResult{File: file}, err
}

func skillFileError(err error) error {
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, unix.ENOTDIR) {
		return platforms.ErrNotFound
	}
	return err
}

func listSkillFiles(ctx context.Context, root *os.Root) (*git.FileList, error) {
	out := &git.FileList{Files: []string{"SKILL.md"}}
	visited, size := 0, 0
	var walk func(string, int) error
	walk = func(dir string, depth int) error {
		f, err := root.OpenFile(dir, os.O_RDONLY|unix.O_DIRECTORY|unix.O_NONBLOCK, 0)
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()
		for !out.Truncated {
			if err := ctx.Err(); err != nil {
				return err
			}
			entries, err := f.ReadDir(64)
			for _, entry := range entries {
				path := filepath.Join(dir, entry.Name())
				visited++
				size += len(path)
				if visited > 2000 || size > 256<<10 {
					out.Truncated = true
					return nil
				}
				if path == "SKILL.md" || strings.EqualFold(entry.Name(), ".git") {
					continue
				}
				if entry.IsDir() {
					if depth >= 32 {
						out.Truncated = true
						return nil
					}
					if err := walk(path, depth+1); err != nil || out.Truncated {
						return err
					}
				} else if entry.Type().IsRegular() {
					out.Files = append(out.Files, path)
				}
			}
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return err
			}
		}
		return nil
	}
	return out, walk(".", 0)
}
