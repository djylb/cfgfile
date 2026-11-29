//go:build darwin || dragonfly || freebsd || linux || netbsd || openbsd

package atomicfile

import (
	"errors"
	"syscall"
)

// ReadOnlyFS reports whether the filesystem rejected a write as read-only.
func ReadOnlyFS(err error) bool { return errors.Is(err, syscall.EROFS) }
