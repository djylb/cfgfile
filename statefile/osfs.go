package statefile

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"

	"github.com/djylb/cfgfile/internal/atomicfile"
	"github.com/djylb/lifecycle/rt"
)

// OSFS implements FS under a trusted directory. Symbolic links may refer to
// entries within Root. Use an absolute Root if the working directory can
// change. An empty Root disables storage. Do not change fields during use.
type OSFS struct {
	Root     string
	ReadOnly bool
}

func (f OSFS) check(op, name string, write bool) error {
	if !validName(name) {
		return &fs.PathError{Op: op, Path: name, Err: fs.ErrInvalid}
	}
	if _, err := filepath.Localize(name); err != nil {
		return &fs.PathError{Op: op, Path: name, Err: fs.ErrInvalid}
	}
	if f.Root == "" {
		return &fs.PathError{Op: op, Path: name, Err: fs.ErrNotExist}
	}
	if write && f.ReadOnly {
		return &fs.PathError{Op: op, Path: name, Err: fs.ErrPermission}
	}
	return nil
}

func (f OSFS) open(op, name string, write bool) (*rt.OSFS, error) {
	if err := f.check(op, name, write); err != nil {
		return nil, err
	}
	if f.ReadOnly {
		return rt.OpenOSFSReadOnly(f.Root)
	}
	return rt.OpenOSFS(f.Root)
}

// ReadFile reads name, sharing it with atomic replacements on Windows.
func (f OSFS) ReadFile(name string) ([]byte, error) {
	root, err := f.open("read", name, false)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	return root.ReadFile(name)
}

// WriteFile atomically replaces name, including a symlink at name, using
// mode for the new entry. It creates missing parents with mode 0700.
// Call SyncDir on the parent to sync any newly created ancestor entries.
func (f OSFS) WriteFile(name string, data []byte, mode fs.FileMode) error {
	root, err := f.prepare("write", name)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	return atomicfile.WriteFileFunc(atomicfile.NativeFS{OSFS: root}, name, mode, func(w io.Writer) error {
		_, err := w.Write(data)
		return err
	})
}

// SyncDir syncs name and its ancestors through Root where supported.
func (f OSFS) SyncDir(name string) error {
	root, err := f.open("sync", name, true)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	for {
		if err := (atomicfile.NativeFS{OSFS: root}).SyncDir(name); err != nil {
			return err
		}
		if name == "." {
			return nil
		}
		name = path.Dir(name)
	}
}

// Remove removes name. Use SyncDir on the parent if a durability barrier
// for the removal is needed.
func (f OSFS) Remove(name string) error {
	if name == "." {
		return &fs.PathError{Op: "remove", Path: name, Err: fs.ErrInvalid}
	}
	root, err := f.open("remove", name, true)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	return root.Remove(name)
}

// Glob lists names relative to Root that match a slash-separated pattern.
func (f OSFS) Glob(pattern string) ([]string, error) {
	root, err := f.open("glob", pattern, false)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	return root.Glob(pattern)
}

// Lock takes an exclusive, nonblocking advisory lock on name. Close the
// handle to release it and keep the lock file in place. On systems without
// advisory locks the error matches errors.ErrUnsupported.
func (f OSFS) Lock(name string) (io.Closer, error) {
	root, err := f.prepare("lock", name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	return root.Lock(name)
}

func (f OSFS) prepare(op, name string) (*rt.OSFS, error) {
	if name == "." {
		return nil, &fs.PathError{Op: op, Path: name, Err: fs.ErrInvalid}
	}
	if err := f.check(op, name, true); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(f.Root, 0o700); err != nil {
		return nil, err
	}
	root, err := rt.OpenOSFS(f.Root)
	if err != nil {
		return nil, err
	}
	if err := root.MkdirAll(path.Dir(name), 0o700); err != nil {
		return nil, errors.Join(err, root.Close())
	}
	return root, nil
}
