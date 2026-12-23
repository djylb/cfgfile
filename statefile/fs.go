package statefile

import (
	"crypto/rand"
	"errors"
	"io"
	"io/fs"
	"path"
	"strings"

	"github.com/djylb/cfgfile/internal/atomicfile"
)

// FS is a writable filesystem rooted at the state directory. Names use
// forward slashes and follow fs.ValidPath, with "." denoting the root.
// Implementations must support concurrent reads and mutations, must not
// reenter the Dir that called them, and must not retain write buffers.
// Glob returns root-relative names using path.Match syntax.
type FS interface {
	ReadFile(name string) ([]byte, error)
	// WriteFile atomically replaces name and syncs its data. If the
	// replacement succeeded but the durability barrier failed, return
	// an error matching ErrNotDurable; for other errors leave name intact.
	WriteFile(name string, data []byte, mode fs.FileMode) error
	SyncDir(name string) error
	Remove(name string) error
	Glob(pattern string) ([]string, error)
	// Lock tries an exclusive lock; the caller closes the returned handle.
	Lock(name string) (io.Closer, error)
}

// ReadFile reads raw state. Absent files and a directory without backing
// storage report fs.ErrNotExist.
func (d Dir) ReadFile(name string) ([]byte, error) {
	p, err := d.name("read", name, false)
	if err != nil {
		return nil, err
	}
	if !d.HasDir() {
		return nil, &fs.PathError{Op: "read", Path: name, Err: fs.ErrNotExist}
	}
	return d.s.fs.ReadFile(p)
}

// WriteFile replaces a raw state file and supersedes its queued write on
// success. Critical failures disable writes and wrap ErrMemOnly and the
// cause. A cache failure returns the underlying error and leaves writes
// enabled. Data is used only for the duration of this call.
func (d Dir) WriteFile(name string, data []byte, mode fs.FileMode) error {
	p, err := d.name("write", name, false)
	if err != nil {
		return err
	}
	return d.mutate(p, true, false, func(b FS) error { return b.WriteFile(p, data, mode) })
}

// Remove removes name and supersedes its queued write, even if the file
// was already missing (fs.ErrNotExist). Other errors follow WriteFile.
func (d Dir) Remove(name string) error {
	p, err := d.name("remove", name, false)
	if err != nil {
		return err
	}
	return d.mutate(p, true, true, func(b FS) error { return b.Remove(p) })
}

// SyncDir makes directory entry changes durable where the filesystem
// supports it. Use "." for this view's directory. Errors follow WriteFile.
func (d Dir) SyncDir(name string) error {
	p, err := d.name("sync", name, true)
	if err != nil {
		return err
	}
	return d.mutate(p, false, false, func(b FS) error { return b.SyncDir(p) })
}

func (d Dir) mutate(name string, supersede, allowMissing bool, op func(FS) error) error {
	if d.s == nil {
		return ErrMemOnly
	}
	s := d.s
	if d.resume != nil {
		return d.resume.mutate(s, d.cache, allowMissing, op)
	}
	s.writeMu.Lock()
	if cause := d.cause(); cause != nil {
		s.writeMu.Unlock()
		return memoryError(cause)
	}
	// Puts that happen during the I/O are newer than this mutation.
	var old *putReq
	if supersede {
		s.mu.Lock()
		old = s.pending[name]
		s.mu.Unlock()
	}
	err := op(s.fs)
	missing := allowMissing && errors.Is(err, fs.ErrNotExist)
	if supersede && (err == nil || missing || errors.Is(err, ErrNotDurable)) {
		s.mu.Lock()
		if old != nil && old == s.pending[name] {
			s.deletePending(name)
		}
		s.mu.Unlock()
	}
	var warn error
	result := err
	if !missing {
		warn, result = s.finish(name, err, d.cache, false)
	}
	s.writeMu.Unlock()
	if warn != nil {
		s.warn(name, warn, d.cache)
	}
	return result
}

// finish accounts for a mutation while writeMu is held. It returns the
// error to log, nil when no warning is due, and the error for the caller.
// Logging is done separately, after release of the lock.
func (s *shared) finish(name string, err error, cache, queued bool) (warn, result error) {
	if err == nil {
		return nil, nil
	}
	s.mu.Lock()
	if cache || queued {
		s.failed++
	}
	if cache {
		if s.warned == nil {
			s.warned = make(map[string]bool)
		}
		first := !s.warned[name]
		s.warned[name] = true
		s.mu.Unlock()
		if !first {
			return nil, err
		}
		return err, err
	}
	s.mu.Unlock()
	if !s.degrade(err) {
		return nil, memoryError(err)
	}
	return err, memoryError(err)
}

// Glob lists names relative to this view. A memory-only directory without
// backing storage has no matches.
func (d Dir) Glob(pattern string) ([]string, error) {
	if !validName(pattern) {
		return nil, &fs.PathError{Op: "glob", Path: pattern, Err: fs.ErrInvalid}
	}
	if _, err := path.Match(pattern, ""); err != nil {
		return nil, err
	}
	if !d.HasDir() {
		return nil, nil
	}
	if d.prefix != "" && d.prefix != "." {
		// A literal subdirectory may itself contain glob metacharacters.
		escaped := strings.NewReplacer("[", "[[]", "*", "[*]", "?", "[?]").Replace(d.prefix)
		pattern = path.Join(escaped, pattern)
	}
	names, err := d.s.fs.Glob(pattern)
	if err != nil {
		return nil, err
	}
	if d.prefix == "" || d.prefix == "." {
		return names, nil
	}
	prefix := d.prefix + "/"
	out := make([]string, 0, len(names))
	for _, name := range names {
		if name == d.prefix {
			out = append(out, ".")
		} else if relative, ok := strings.CutPrefix(name, prefix); ok {
			out = append(out, relative)
		}
	}
	return out, nil
}

// Lock tries to take an exclusive advisory lock. Close the returned
// handle to release it. A directory without backing storage, or a
// read-only directory whose backend refuses writes, returns a no-op
// closer. Contention on a real lock is still reported.
func (d Dir) Lock(name string) (io.Closer, error) {
	p, err := d.name("lock", name, false)
	if err != nil {
		return nil, err
	}
	if !d.HasDir() {
		return nopCloser{}, nil
	}
	lock, err := d.s.fs.Lock(p)
	if err != nil && !d.Persistent() && (errors.Is(err, fs.ErrPermission) || errors.Is(err, fs.ErrNotExist) || atomicfile.ReadOnlyFS(err)) {
		return nopCloser{}, nil
	}
	return lock, err
}

type nopCloser struct{}

func (nopCloser) Close() error { return nil }

// FS returns a filesystem view of d. When soft is true, mutations that
// match ErrMemOnly are treated as successful. Cache errors are returned.
func (d Dir) FS(soft bool) FS {
	if soft {
		return softFS{Dir: d}
	}
	return d
}

type softFS struct{ Dir }

func (f softFS) WriteFile(name string, data []byte, mode fs.FileMode) error {
	return softError(f.Dir.WriteFile(name, data, mode))
}

func (f softFS) SyncDir(name string) error { return softError(f.Dir.SyncDir(name)) }
func (f softFS) Remove(name string) error  { return softError(f.Dir.Remove(name)) }

func softError(err error) error {
	if errors.Is(err, ErrMemOnly) {
		return nil
	}
	return err
}

// Probe creates and removes a unique test file to check whether the
// directory accepts writes. Failure disables persistence, even on a Cache
// view. Probe returns the cause alongside ErrMemOnly.
func (d Dir) Probe() error {
	d.cache = false
	name := path.Join(d.prefix, ".statefile-probe-"+rand.Text())
	return d.mutate(name, false, false, func(b FS) error {
		err := b.WriteFile(name, []byte{0}, 0o600)
		if err != nil && !errors.Is(err, ErrNotDurable) {
			return err
		}
		removeErr := b.Remove(name)
		if errors.Is(removeErr, fs.ErrNotExist) {
			removeErr = nil
		}
		return errors.Join(err, removeErr)
	})
}

// Cleanup removes entries with reserved temporary names in this directory,
// including those left by interrupted probes. Call only while other
// processes and independently opened views are excluded from writing.
// Cleanup is a no-op in memory-only mode; errors leave persistence enabled.
func (d Dir) Cleanup() error {
	if d.resume != nil {
		return errors.New("statefile: Cleanup within Resume")
	}
	if d.s == nil {
		return nil
	}
	s := d.s
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if !d.Persistent() {
		return nil
	}
	names, err := d.Glob(".*")
	if err != nil {
		return err
	}
	var first error
	for _, name := range names {
		if path.Base(name) != name || (!atomicfile.IsTempName(name) && !strings.HasPrefix(name, ".statefile-probe-")) {
			continue
		}
		if err := s.fs.Remove(path.Join(d.prefix, name)); err != nil && first == nil && !errors.Is(err, fs.ErrNotExist) {
			first = err
		}
	}
	return first
}
