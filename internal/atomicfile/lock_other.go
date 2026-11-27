//go:build !(darwin || dragonfly || freebsd || linux || netbsd || openbsd || windows)

package atomicfile

import (
	"errors"
	"io"
	"os"
)

// No advisory locks here (for example Solaris, AIX, Plan 9, js/wasm):
// LockWrites does nothing.

// Lock acquires an exclusive advisory lock on f, waiting for its holder.
func Lock(*os.File) error { return errors.ErrUnsupported }

// Unlock releases the advisory lock on f.
func Unlock(*os.File) error { return nil }

// ReadOnlyFS reports whether the filesystem rejected a write as read-only.
func ReadOnlyFS(error) bool { return false }

// TryLock tries to open an advisory lock; closes release successful locks.
func TryLock(path string) (io.Closer, error) {
	return nil, &os.PathError{Op: "lock", Path: path, Err: errors.ErrUnsupported}
}
