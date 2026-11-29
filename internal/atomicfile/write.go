// Package atomicfile implements the module's shared file replacement.
package atomicfile

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/djylb/lifecycle/rt"
)

// ErrNotDurable indicates the rename committed but the parent sync failed.
var ErrNotDurable = rt.ErrNotDurable

// WritePolicy selects how to handle an existing entry.
type WritePolicy int

const (
	// Preserve keeps the destination permissions and follows its final link.
	Preserve WritePolicy = iota
	// Replace uses the supplied permissions and replaces the final entry.
	Replace
)

const (
	goosWindows = "windows"
	goosPlan9   = "plan9"
)

// WriteFile atomically replaces path and syncs its parent. Preserve follows
// the final symlink and keeps the existing permissions for config edits.
// Replace uses the requested permissions and renames over the final entry.
func WriteFile(path string, data []byte, perm fs.FileMode, policy WritePolicy) error {
	return WriteFileFunc(path, perm, policy, func(w io.Writer) error {
		_, err := w.Write(data)
		return err
	})
}

// WriteFileFunc fills the temporary file before replacing path.
func WriteFileFunc(path string, perm fs.FileMode, policy WritePolicy, write func(io.Writer) error) (err error) {
	if policy == Preserve {
		path, perm, err = preserveTarget(path, perm)
		if err != nil {
			return err
		}
	}
	dir, base := filepath.Split(path)
	if dir == "" {
		dir = "."
	}
	f, err := os.CreateTemp(dir, "."+base+".tmp-*")
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			err = errors.Join(err, discard(f))
		}
	}()
	if err = write(struct{ io.Writer }{f}); err != nil {
		return err
	}
	if err = f.Chmod(perm); err != nil && runtime.GOOS != goosWindows && runtime.GOOS != goosPlan9 {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = replaceFile(f.Name(), path); err != nil {
		return err
	}
	committed = true
	if serr := SyncDir(dir); serr != nil {
		return fmt.Errorf("cfgfile: %w: %w", ErrNotDurable, serr)
	}
	return nil
}

func preserveTarget(path string, perm fs.FileMode) (string, fs.FileMode, error) {
	if fi, lerr := os.Lstat(path); lerr == nil && fi.Mode()&fs.ModeSymlink != 0 {
		target, rerr := filepath.EvalSymlinks(path)
		if rerr != nil {
			return "", 0, rerr
		}
		path = target
	}
	if st, serr := os.Stat(path); serr == nil {
		perm = st.Mode().Perm()
	}
	return path, perm, nil
}

// SyncDir syncs directory entries where the OS supports it.
func SyncDir(dir string) (err error) {
	switch runtime.GOOS {
	case goosWindows, goosPlan9, "js", "wasip1":
		return nil // directories cannot be synced; rename is durable or best effort
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := d.Close(); err == nil {
			err = closeErr
		}
	}()
	info, err := d.Stat()
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return &fs.PathError{Op: "sync", Path: dir, Err: fs.ErrInvalid}
	}
	return d.Sync()
}

// discard closes and removes a temporary file after a failure; problems
// doing so are reported alongside the failure.
func discard(f *os.File) error {
	var errs []error
	if err := f.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
		errs = append(errs, err)
	}
	if err := os.Remove(f.Name()); err != nil && !errors.Is(err, fs.ErrNotExist) {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// IsTempName recognizes reserved temporary names, including older names
// written without the hyphen before the random suffix.
func IsTempName(base string) bool {
	if suffix, ok := strings.CutPrefix(base, ".publish-"); ok {
		return len(suffix) == 26 && strings.Trim(suffix, "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567") == ""
	}
	i := strings.LastIndex(base, ".tmp")
	if i <= 1 || !strings.HasPrefix(base, ".") {
		return false
	}
	// A destination name may itself contain ".tmp".
	suffix := strings.TrimPrefix(base[i+len(".tmp"):], "-")
	return suffix != "" && strings.Trim(suffix, "0123456789") == ""
}
