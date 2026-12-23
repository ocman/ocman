package local

import (
	"context"
	"os"
)

// DirectoryExists reports whether directory is an existing directory, following symlinks.
func (h *Host) DirectoryExists(ctx context.Context, directory string) bool {
	if ctx.Err() != nil {
		return false
	}
	info, err := os.Stat(directory)
	return err == nil && info.IsDir()
}
