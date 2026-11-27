package statefile

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/djylb/cfgfile/internal/atomicfile"
)

// OSFS implements FS under a trusted directory. Methods follow parent
// symlinks, so control who can modify the tree. Set Root to an absolute
// path if the process changes its working directory. An empty Root disables
// storage. Do not change fields while the value is in use.
type OSFS struct {
	Root     string
	ReadOnly bool
}

func (f OSFS) path(op, name string, write bool) (string, error) {
	if !validName(name) {
		return "", &fs.PathError{Op: op, Path: name, Err: fs.ErrInvalid}
	}
	local, err := filepath.Localize(name)
	if err != nil {
		return "", &fs.PathError{Op: op, Path: name, Err: fs.ErrInvalid}
	}
	if f.Root == "" {
		return "", &fs.PathError{Op: op, Path: name, Err: fs.ErrNotExist}
	}
	if write && f.ReadOnly {
		return "", &fs.PathError{Op: op, Path: name, Err: fs.ErrPermission}
	}
	return filepath.Join(f.Root, local), nil
}

// ReadFile reads name, sharing it with atomic replacements on Windows.
func (f OSFS) ReadFile(name string) ([]byte, error) {
	p, err := f.path("read", name, false)
	if err != nil {
		return nil, err
	}
	file, err := atomicfile.OpenShared(p)
	if err != nil {
		return nil, err
	}
	b, err := io.ReadAll(file)
	return b, errors.Join(err, file.Close())
}

// WriteFile atomically replaces name, including a symlink at name, using
// mode for the new entry. It creates missing parents with mode 0700.
// Call SyncDir on the parent to sync any newly created ancestor entries.
func (f OSFS) WriteFile(name string, data []byte, mode fs.FileMode) error {
	p, err := f.prepare("write", name)
	if err != nil {
		return err
	}
	return atomicfile.WriteFile(p, data, mode, atomicfile.Replace)
}

// SyncDir syncs name and its ancestors through Root where supported.
func (f OSFS) SyncDir(name string) error {
	p, err := f.path("sync", name, true)
	if err != nil {
		return err
	}
	root := filepath.Clean(f.Root)
	for {
		if err := atomicfile.SyncDir(p); err != nil {
			return err
		}
		if p == root {
			return nil
		}
		p = filepath.Dir(p)
	}
}

// Remove removes name. Use SyncDir on the parent if a durability barrier
// for the removal is needed.
func (f OSFS) Remove(name string) error {
	if name == "." {
		return &fs.PathError{Op: "remove", Path: name, Err: fs.ErrInvalid}
	}
	p, err := f.path("remove", name, true)
	if err != nil {
		return err
	}
	return os.Remove(p)
}

// Glob lists names relative to Root that match a slash-separated pattern.
func (f OSFS) Glob(pattern string) ([]string, error) {
	if !validName(pattern) {
		return nil, &fs.PathError{Op: "glob", Path: pattern, Err: fs.ErrInvalid}
	}
	if f.Root == "" {
		return nil, nil
	}
	return fs.Glob(os.DirFS(f.Root), pattern)
}

// Lock takes an exclusive, nonblocking advisory lock on name. Close the
// handle to release it and keep the lock file in place. On systems without
// advisory locks the error matches errors.ErrUnsupported.
func (f OSFS) Lock(name string) (io.Closer, error) {
	p, err := f.prepare("lock", name)
	if err != nil {
		return nil, err
	}
	return atomicfile.TryLock(p)
}

func (f OSFS) prepare(op, name string) (string, error) {
	if name == "." {
		return "", &fs.PathError{Op: op, Path: name, Err: fs.ErrInvalid}
	}
	p, err := f.path(op, name, true)
	if err != nil {
		return "", err
	}
	return p, os.MkdirAll(filepath.Dir(p), 0o700)
}
