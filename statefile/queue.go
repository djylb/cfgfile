package statefile

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"slices"
	"time"
)

// Put encodes v now and queues it for Run or Flush. Only the latest queued
// value per name is kept. It returns encoding and name errors, ErrMemOnly
// if persistence is disabled, or ErrClosed after Run starts shutting down.
// While a Resume runs the value is queued and written if it succeeds.
func (d Dir) Put(name string, v any, mode fs.FileMode) error {
	p, err := d.name("put", name, false)
	if err != nil {
		return err
	}
	if d.s == nil {
		return ErrMemOnly
	}
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	s := d.s
	if d.resume != nil {
		return d.WriteFile(name, data, mode)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrClosed
	}
	if s.reason != nil && s.resume == nil { // else decided when the Resume ends
		return memoryError(s.reason)
	}
	if s.pending == nil {
		s.pending = make(map[string]*putReq)
	}
	if _, exists := s.pending[p]; !exists {
		s.order = append(s.order, p)
	}
	s.pending[p] = &putReq{data: data, mode: mode, cache: d.cache}
	select {
	case s.kick <- struct{}{}:
	default:
	}
	return nil
}

// Run processes the queue on the calling goroutine. Use it once per Open,
// across all views. On cancellation Run closes the queue to new Put calls,
// drains within DrainTimeout, and returns nil. ErrWriterStarted indicates
// a second invocation. Write failures are reported through Failed, Logger
// and Degraded. Synchronous file operations are still available after Run.
func (d Dir) Run(ctx context.Context) error {
	if d.resume != nil {
		return errors.New("statefile: Run within Resume")
	}
	if d.s == nil {
		return nil
	}
	s := d.s
	s.mu.Lock()
	if s.started {
		s.mu.Unlock()
		return ErrWriterStarted
	}
	s.started = true
	s.mu.Unlock()
	for ctx.Err() == nil {
		if ok, _ := s.writeNext(); ok {
			continue
		}
		select {
		case <-s.kick:
		case <-ctx.Done():
		}
	}
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	s.drain(s.opts.Now().Add(s.opts.DrainTimeout))
	return nil
}

func (s *shared) drain(deadline time.Time) {
	for s.opts.DrainTimeout >= 0 && s.opts.Now().Before(deadline) {
		if ok, _ := s.writeNext(); !ok {
			return
		}
	}
	s.writeMu.Lock()
	s.mu.Lock()
	s.discardPending()
	s.mu.Unlock()
	s.writeMu.Unlock()
}

// Flush processes pending writes on the calling goroutine and returns the
// first error encountered. It can run concurrently with Run. Concurrent
// producers can extend the flush; stop them first to drain a fixed queue.
func (d Dir) Flush() error {
	if d.resume != nil {
		return errors.New("statefile: Flush within Resume")
	}
	if d.s == nil {
		return nil
	}
	var first error
	for {
		ok, err := d.s.writeNext()
		if !ok {
			return first
		}
		if first == nil {
			first = err
		}
	}
}

// Failed counts queued writes that failed or were discarded on shutdown
// or degradation, as well as failed synchronous cache mutations.
func (d Dir) Failed() int64 {
	if d.s == nil {
		return 0
	}
	d.s.mu.Lock()
	defer d.s.mu.Unlock()
	return d.s.failed
}

// discardPending requires mu.
func (s *shared) discardPending() {
	s.failed += int64(len(s.pending))
	s.pending, s.order = nil, nil
}

// deletePending requires mu.
func (s *shared) deletePending(name string) {
	if _, exists := s.pending[name]; exists {
		delete(s.pending, name)
		i := slices.Index(s.order, name)
		s.order = slices.Delete(s.order, i, i+1)
	}
}

func (s *shared) writeNext() (bool, error) {
	s.writeMu.Lock()
	s.mu.Lock()
	if len(s.order) == 0 {
		s.mu.Unlock()
		s.writeMu.Unlock()
		return false, nil
	}
	name := s.order[0]
	s.order[0] = ""
	s.order = s.order[1:]
	r := s.pending[name]
	delete(s.pending, name)
	s.mu.Unlock()
	err := s.fs.WriteFile(name, r.data, r.mode)
	warn, result := s.finish(name, err, r.cache, true)
	s.writeMu.Unlock()
	if warn != nil {
		s.warn(name, warn, r.cache)
	}
	return true, result
}
