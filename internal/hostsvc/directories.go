package hostsvc

import "context"

// DirectoryChecker is optional for hosts that can cheaply tell whether an
// owner-local directory still exists.
type DirectoryChecker interface {
	DirectoryExists(ctx context.Context, directory string) bool
}
