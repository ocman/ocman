//go:build !darwin && !linux

package sqliteutil

import "errors"

func cloneFileOS(_, _ string) error { return errors.ErrUnsupported }
