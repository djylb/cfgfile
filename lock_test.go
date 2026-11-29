package cfgfile

import (
	"errors"
	"io"
	"io/fs"
	"testing"

	"github.com/djylb/lifecycle/rt"
)

type contendedFS struct {
	*rt.MemoryFS
	contended chan struct{}
}

func (f contendedFS) Lock(name string) (io.Closer, error) {
	lock, err := f.MemoryFS.Lock(name)
	if errors.Is(err, fs.ErrExist) {
		select {
		case f.contended <- struct{}{}:
		default:
		}
	}
	return lock, err
}

func TestLockWrites(t *testing.T) {
	f := contendedFS{MemoryFS: new(rt.MemoryFS), contended: make(chan struct{}, 1)}
	const path = "config.jsonc"
	first, err := f.MemoryFS.Lock(path + ".lock")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		unlock, err := lockWrites(path, &Options{FS: f, LockWrites: true})
		if err == nil {
			unlock()
		}
		done <- err
	}()
	select {
	case <-f.contended:
	case err := <-done:
		t.Fatalf("writer skipped contention: %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
