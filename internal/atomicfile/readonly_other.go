//go:build !darwin && !dragonfly && !freebsd && !linux && !netbsd && !openbsd

package atomicfile

// ReadOnlyFS reports whether the filesystem rejected a write as read-only.
func ReadOnlyFS(error) bool { return false }
