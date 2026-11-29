// Package atomicfile implements the module's shared file replacement.
package atomicfile

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"strings"

	"github.com/djylb/lifecycle/rt"
)

// WriteFileFunc streams data into an atomic publication.
func WriteFileFunc(fsys rt.FS, name string, perm fs.FileMode, write func(io.Writer) error) error {
	if native, ok := fsys.(NativeFS); ok {
		fsys = nativePublisher{native}
	}
	err := rt.Publish(fsys, name, stream(write), perm)
	if errors.Is(err, rt.ErrNotDurable) {
		return fmt.Errorf("cfgfile: %w", err)
	}
	return err
}

type stream func(io.Writer) error

// Publish uses io.Copy, which invokes WriteTo directly with the temporary file.
func (stream) Read([]byte) (int, error) { return 0, io.EOF }

func (s stream) WriteTo(w io.Writer) (int64, error) {
	completed := false
	defer func() {
		if !completed {
			// On panic Publish removes the temporary file, but does not close it.
			if c, ok := w.(io.Closer); ok {
				_ = c.Close()
			}
		}
	}()
	dst := &countWriter{dst: w}
	err := s(dst)
	completed = true
	return dst.n, err
}

type countWriter struct {
	dst io.Writer
	n   int64
}

func (w *countWriter) Write(p []byte) (int, error) {
	n, err := w.dst.Write(p)
	w.n += int64(n)
	return n, err
}

// CreateFile creates and syncs an entry exclusively.
func CreateFile(fsys rt.FS, name string, data []byte, mode fs.FileMode) error {
	file, err := fsys.Create(name, mode)
	if err != nil {
		return err
	}
	_, err = file.Write(data)
	if err == nil {
		err = file.Sync()
	}
	if err = errors.Join(err, file.Close()); err != nil {
		return errors.Join(err, fsys.Remove(name))
	}
	return fsys.SyncDir(path.Dir(name))
}

// IsTempName recognizes reserved temporary names, including older names.
func IsTempName(base string) bool {
	if suffix, ok := strings.CutPrefix(base, ".publish-"); ok {
		return len(suffix) == 26 && strings.Trim(suffix, "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567") == ""
	}
	i := strings.LastIndex(base, ".tmp")
	if i <= 1 || !strings.HasPrefix(base, ".") {
		return false
	}
	suffix := strings.TrimPrefix(base[i+len(".tmp"):], "-")
	return suffix != "" && strings.Trim(suffix, "0123456789") == ""
}
