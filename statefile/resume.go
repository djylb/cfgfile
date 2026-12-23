package statefile

import (
	"errors"
	"io/fs"
	"sync"
)

var errResumeEnded = errors.New("statefile: Resume has ended")

// resumption is one running Resume.
type resumption struct {
	mu    sync.Mutex // serializes its mutations
	err   error      // the first one that failed
	ended bool
}

// Resume makes a directory that lost persistence through a failed write or
// Degrade persistent again. The files may be older than the values their
// owner holds in memory, and writes refused or discarded meanwhile are not
// repeated, so write must write every value again that the owner wants
// kept, reading the current one: whatever it leaves out stays on disk as
// it was. The order counts if the process ends before write returns; each
// file is then the old or the new one.
//
// Writes go through the view given to write, which is usable until write
// returns and on which Put writes at once. If write returns nil and none of
// its critical writes failed, all views are persistent again. Otherwise the
// directory stays memory-only with the new cause, which is returned along
// with ErrMemOnly.
//
// Other synchronous mutations wait meanwhile and then see the outcome, so a
// value changed after write read it is written by its own write. For the
// same reason write must neither use other views of the directory for
// mutations nor wait for a goroutine that does, by taking a lock held
// across a write, for example.
//
// A persistent directory returns nil without a call of write. So does the
// second of two concurrent calls when the first one succeeded. Without
// backing storage, and with Options.ReadOnly, Resume returns ErrMemOnly.
// It is safe to call concurrently.
//
// Values that are only correct if they were on disk before their use, such
// as generations or one-time numbers, are not repaired by writing them
// afterwards: a restart in between has already read the older one. Reserve
// a range beyond every number used without persistence instead.
func (d Dir) Resume(write func(Dir) error) error {
	if d.s == nil {
		return ErrMemOnly
	}
	if d.resume != nil {
		return errors.New("statefile: Resume within Resume")
	}
	s := d.s
	resumed, err := s.runResume(d, write)
	if resumed && s.opts.Logger != nil {
		s.opts.Logger.Info("statefile: state is persistent again")
	}
	return err
}

// runResume releases writeMu even when write panics or exits its goroutine.
func (s *shared) runResume(d Dir, write func(Dir) error) (resumed bool, err error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.mu.Lock()
	cause := s.reason
	if cause == nil {
		s.mu.Unlock()
		return false, nil
	}
	if s.fs == nil || s.opts.ReadOnly != nil {
		s.mu.Unlock()
		return false, memoryError(cause)
	}
	r := &resumption{}
	s.resume = r
	s.mu.Unlock()

	err = errors.New("statefile: the Resume callback did not return")
	defer func() { // also after a panic or runtime.Goexit in write
		r.mu.Lock()
		r.ended = true
		if r.err != nil {
			err = r.err
		}
		r.mu.Unlock()
		s.mu.Lock()
		s.resume, s.reason = nil, err
		if err != nil {
			s.discardPending() // queued meanwhile
		}
		s.mu.Unlock()
		if err != nil && !errors.Is(err, ErrMemOnly) {
			err = memoryError(err)
		}
		resumed = err == nil
	}()
	d.resume = r
	err = write(d)
	return resumed, err
}

// mutate is Dir.mutate for a view of r, whose Resume holds writeMu.
func (r *resumption) mutate(s *shared, cache, allowMissing bool, op func(FS) error) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.ended {
		return errResumeEnded
	}
	err := op(s.fs)
	if err == nil || allowMissing && errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if cache {
		s.mu.Lock()
		s.failed++
		s.mu.Unlock()
		return err
	}
	if r.err == nil {
		r.err = err
	}
	return memoryError(err)
}

func (r *resumption) fail(cause error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.err == nil {
		r.err = cause
	}
}
