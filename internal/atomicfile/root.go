package atomicfile

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"

	"github.com/djylb/lifecycle/rt"
)

// Path holds a name and its filesystem for one operation.
type Path struct {
	rt.FS
	close func()
	Name  string
}

// Close releases the native directory handle, if any.
func (p Path) Close() { p.close() }

// OpenPath binds a native path to its directory, or uses an injected root.
func OpenPath(fsys rt.FS, name string, follow bool) (Path, error) {
	if fsys != nil {
		return Path{FS: fsys, Name: name, close: func() {}}, nil
	}
	if follow {
		if info, err := os.Lstat(name); err == nil && info.Mode()&fs.ModeSymlink != 0 {
			target, err := filepath.EvalSymlinks(name)
			if err != nil {
				return Path{}, err
			}
			name = target
		}
	}
	root, err := rt.OpenOSFS(filepath.Dir(name))
	if err != nil {
		return Path{}, err
	}
	return Path{FS: NativeFS{root}, Name: filepath.Base(name), close: func() { _ = root.Close() }}, nil
}

// NativeFS adapts platform-specific write semantics around an OS root.
type NativeFS struct{ *rt.OSFS }

type nativePublisher struct{ NativeFS }

//nolint:ireturn // The filesystem interface requires this result type.
func (f nativePublisher) Create(name string, mode fs.FileMode) (rt.WriteFileHandle, error) {
	handle, err := f.NativeFS.Create(name, 0o600)
	if err != nil {
		return nil, err
	}
	file, ok := handle.(*os.File)
	if !ok {
		return nil, errors.Join(fmt.Errorf("cfgfile: cannot set mode of temporary file %s", name), handle.Close(), f.Remove(name))
	}
	return publishFile{File: file, mode: mode}, nil
}

type publishFile struct {
	*os.File
	mode fs.FileMode
}

func (f publishFile) Sync() error {
	if err := f.Chmod(f.mode); err != nil && runtime.GOOS != "windows" && runtime.GOOS != "plan9" {
		return err
	}
	return f.File.Sync()
}

// SyncDir requests persistence of the directory entries on supported ports.
func (f NativeFS) SyncDir(name string) error {
	switch runtime.GOOS {
	case "plan9", "js", "wasip1":
		return nil // Directory handles on these targets cannot be synced.
	default:
		return f.OSFS.SyncDir(name)
	}
}
