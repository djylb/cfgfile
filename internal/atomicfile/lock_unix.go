//go:build darwin || dragonfly || freebsd || linux || netbsd || openbsd

package atomicfile

import (
	"errors"
	"io"
	"os"
	"syscall"
)

// Lock acquires an exclusive advisory lock on f, waiting for its holder.
func Lock(f *os.File) error { return flock(f, syscall.LOCK_EX) }

func flock(f *os.File, how int) error {
	for {
		err := syscall.Flock(int(f.Fd()), how)
		if !errors.Is(err, syscall.EINTR) {
			return err
		}
	}
}

// Unlock releases the advisory lock on f.
func Unlock(f *os.File) error { return syscall.Flock(int(f.Fd()), syscall.LOCK_UN) }

// ReadOnlyFS reports whether the filesystem rejected a write as read-only.
func ReadOnlyFS(err error) bool { return errors.Is(err, syscall.EROFS) }

// TryLock returns a handle that releases the advisory lock when closed.
func TryLock(path string) (io.Closer, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if err := flock(f, syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return nil, &os.PathError{Op: "lock", Path: path, Err: errors.Join(err, f.Close())}
	}
	return f, nil
}
