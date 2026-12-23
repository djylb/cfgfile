// Package statefile stores versioned JSON and raw state in a directory.
// Directory views share the same queue and persistence policy.
package statefile

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/djylb/lifecycle/rt"
)

// Errors that may be matched with [errors.Is].
var (
	ErrMemOnly       = errors.New("statefile: state in memory only")
	ErrClosed        = errors.New("statefile: queue is closed")
	ErrWriterStarted = errors.New("statefile: writer already started")
	ErrNotDurable    = rt.ErrNotDurable
	errNoDir         = errors.New("no state directory")
)

// CorruptError reports an invalid JSON document, version, or payload.
type CorruptError struct {
	Name string
	Err  error
}

func (e *CorruptError) Error() string {
	if e.Err == nil {
		return "state_corrupt: " + e.Name
	}
	return "state_corrupt: " + e.Name + ": " + e.Err.Error()
}
func (e *CorruptError) Unwrap() error { return e.Err }

// TooNewError reports a file version above the caller's supported version.
type TooNewError struct {
	Name      string
	Have, Max int
}

func (e *TooNewError) Error() string {
	return fmt.Sprintf("state_too_new: %s has version %d, this program reads up to %d", e.Name, e.Have, e.Max)
}

// Options controls directory behavior. Its zero value enables writes,
// suppresses logs, and uses the system clock and DefaultDrainTimeout.
type Options struct {
	// ReadOnly skips state mutations from the start, keeping files readable.
	// To prevent Lock from creating a file as well, use a read-only FS.
	ReadOnly error
	// Logger reports loss of persistence and the first failure per cache path.
	Logger *slog.Logger
	// Now is called to check the shutdown drain budget. Nil uses time.Now.
	Now func() time.Time
	// DrainTimeout is the shutdown budget checked before each queued write.
	// Zero uses DefaultDrainTimeout; negative skips the shutdown drain.
	DrainTimeout time.Duration
}

// DefaultDrainTimeout is the time allowed to start queued writes after
// cancellation. An I/O operation already in progress runs to completion.
const DefaultDrainTimeout = 5 * time.Second

type shared struct {
	fs      FS
	reason  error
	kick    chan struct{}
	pending map[string]*putReq
	warned  map[string]bool
	opts    Options
	order   []string

	failed  int64
	writeMu sync.Mutex // serializes backend mutations and queue consumption
	mu      sync.Mutex // protects state and the queue
	resume  *resumption
	started bool
	closed  bool
}

type putReq struct {
	data  []byte
	mode  fs.FileMode
	cache bool
}

// Dir is a directory or a view of one. The zero value represents memory-only
// operation with no backing storage. The caller owns its in-memory values.
// Views may be copied and methods called concurrently. Operations on separate
// Opens are independent; use Lock for exclusive access across processes.
type Dir struct {
	s      *shared
	resume *resumption // the Resume this view may write in
	prefix string      // "." or a valid relative slash-separated path
	cache  bool
}

// Open creates a view of fsys. A nil fsys selects memory-only operation.
// Open does no filesystem I/O and starts no goroutines.
func Open(fsys FS, opts Options) *Dir {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.DrainTimeout == 0 {
		opts.DrainTimeout = DefaultDrainTimeout
	}
	s := &shared{fs: fsys, opts: opts, reason: opts.ReadOnly, kick: make(chan struct{}, 1)}
	if opts.ReadOnly != nil {
		s.warn(".", opts.ReadOnly, false)
	} else if fsys == nil {
		s.reason = errNoDir
	}
	return &Dir{s: s, prefix: "."}
}

// Sub returns a view of a relative directory. The name "." means this
// directory. Bad names return an error wrapping fs.ErrInvalid.
func (d Dir) Sub(name string) (*Dir, error) {
	p, err := d.name("sub", name, true)
	if err != nil {
		return nil, err
	}
	d.prefix = p
	return &d, nil
}

// Cache returns a view whose mutation errors leave the directory writable.
// The errors are counted and the first failure per path is logged.
func (d Dir) Cache() *Dir {
	d.cache = true
	return &d
}

func (d Dir) name(op, name string, allowDot bool) (string, error) {
	if !validName(name) || (!allowDot && name == ".") || !localName(name) {
		return "", &fs.PathError{Op: op, Path: name, Err: fs.ErrInvalid}
	}
	return path.Join(d.prefix, name), nil
}

func localName(name string) bool {
	_, err := filepath.Localize(name)
	return err == nil
}

func validName(name string) bool {
	return fs.ValidPath(name) && !strings.ContainsAny(name, "\\\x00")
}

// HasDir reports whether there is a backing filesystem, including read-only.
func (d Dir) HasDir() bool { return d.s != nil && d.s.fs != nil }

// Degraded reports why writes are unavailable. Reads can still proceed.
func (d Dir) Degraded() (reason string, memory bool) {
	cause := d.cause()
	if cause != nil {
		return cause.Error(), true
	}
	return "", false
}

func (d Dir) cause() error {
	if d.s == nil {
		return errNoDir
	}
	d.s.mu.Lock()
	defer d.s.mu.Unlock()
	return d.s.reason
}

// Persistent reports whether writes are enabled.
func (d Dir) Persistent() bool { return d.cause() == nil }

// Label formats a storage status. An empty reason denotes persistence.
func Label(reason string) string {
	if reason == "" {
		return "persistent"
	}
	return "memory(" + reason + ")"
}

// Label formats this directory's storage status.
func (d Dir) Label() string {
	r, _ := d.Degraded()
	return Label(r)
}

// Degrade disables writes on all views until Resume brings them back,
// discards pending writes and counts them as failed. The first cause wins.
// A nil cause has no effect. On the view of a Resume it makes that fail.
func (d Dir) Degrade(cause error) {
	if d.s == nil || cause == nil {
		return
	}
	s := d.s
	if d.resume != nil {
		d.resume.fail(cause)
		return
	}
	s.writeMu.Lock()
	first := s.degrade(cause)
	s.writeMu.Unlock()
	if first {
		s.warn(".", cause, false)
	}
}

func (s *shared) degrade(cause error) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.reason != nil {
		return false
	}
	s.reason = cause
	s.discardPending()
	return true
}

func (s *shared) warn(name string, err error, cache bool) {
	if s.opts.Logger == nil {
		return
	}
	if cache {
		s.opts.Logger.Warn("statefile: cache mutation failed", "file", name, "err", err)
		return
	}
	s.opts.Logger.Warn("statefile: state_readonly", "file", name, "storage", Label(err.Error()), "err", err)
}

func memoryError(cause error) error {
	if errors.Is(cause, errNoDir) {
		return ErrMemOnly
	}
	return errors.Join(ErrMemOnly, cause)
}

// Load reads name as JSON after checking its positive integer "version".
// Missing files match fs.ErrNotExist. A bad document or target returns
// *CorruptError; an unsupported newer version returns *TooNewError.
// As with json.Unmarshal, a decode error may leave v partially updated.
func (d Dir) Load(name string, maxVersion int, v any) error {
	data, err := d.ReadFile(name)
	if err != nil {
		return err
	}
	var version struct {
		Version int `json:"version"`
	}
	if err := json.Unmarshal(data, &version); err != nil {
		return &CorruptError{Name: name, Err: err}
	}
	if version.Version < 1 {
		return &CorruptError{Name: name, Err: errors.New("missing or invalid version")}
	}
	if version.Version > maxVersion {
		return &TooNewError{Name: name, Have: version.Version, Max: maxVersion}
	}
	if err := json.Unmarshal(data, v); err != nil {
		return &CorruptError{Name: name, Err: err}
	}
	return nil
}

// PutSync encodes v as JSON and writes it immediately. Include a positive
// integer "version" in v to read it with Load. A successful synchronous
// mutation supersedes any older queued write for the same path.
func (d Dir) PutSync(name string, v any, mode fs.FileMode) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return d.WriteFile(name, data, mode)
}
