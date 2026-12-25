package statefile

import (
	"context"
	"errors"
	"io/fs"
	"runtime"
	"testing"
)

var errDisk = errors.New("no space left")

// degradedDir is a directory that lost persistence through a write of "id".
func degradedDir(t *testing.T) (*recordingFS, *Dir) {
	t.Helper()
	f := newRecordingFS(t)
	d := Open(f, Options{})
	requireOK(t, d.PutSync("id", document{1, 1}, 0o600))
	f.beforeWrite = func(string) error { return errDisk }
	assertError(t, d.PutSync("id", document{1, 2}, 0o600), errDisk)
	f.beforeWrite = nil
	assertError(t, d.PutSync("id", document{1, 3}, 0o600), ErrMemOnly)
	return f, d
}

func TestResume(t *testing.T) {
	f, d := degradedDir(t)
	sub := subdir(t, d, "links/a")
	var kept Dir
	requireOK(t, sub.Resume(func(w Dir) error {
		kept = w
		if d.Persistent() {
			t.Error("persistent before everything is written")
		}
		if err := w.PutSync("lkg", document{1, 4}, 0o600); err != nil {
			return err
		}
		return w.Put("late", document{1, 5}, 0o600)
	}))
	if !d.Persistent() || !sub.Persistent() || !d.Cache().Persistent() {
		t.Fatalf("after Resume: %s", d.Label())
	}
	assertWrites(t, f, "links/a/lkg", `{"version":1,"value":4}`)
	assertWrites(t, f, "links/a/late", `{"version":1,"value":5}`)
	assertWrites(t, f, "id", `{"version":1,"value":1}`, `{"version":1,"value":2}`) // includes the failed attempt
	var original document
	requireOK(t, d.Load("id", 1, &original))
	if original.Value != 1 {
		t.Fatal("omitted file changed")
	}
	requireOK(t, d.PutSync("id", document{1, 6}, 0o600))
	assertError(t, kept.PutSync("lkg", document{1, 7}, 0o600), errResumeEnded)
	requireOK(t, d.Resume(func(Dir) error {
		t.Error("called on a persistent directory")
		return errDisk
	}))
}

func TestResumeFails(t *testing.T) {
	assertGivenUp := func(t *testing.T, d *Dir, err, cause error) {
		t.Helper()
		assertError(t, err, ErrMemOnly)
		assertError(t, err, cause)
		if why, memory := d.Degraded(); !memory || why != cause.Error() {
			t.Fatalf("degraded %v: %q, want %v", memory, why, cause)
		}
	}
	t.Run("halfway", func(t *testing.T) {
		f, d := degradedDir(t)
		again := errors.New("full again")
		f.beforeWrite = func(name string) error {
			if name == "lkg" {
				return again
			}
			return nil
		}
		err := d.Resume(func(w Dir) error {
			requireOK(t, w.PutSync("id", document{1, 3}, 0o600))
			assertError(t, w.PutSync("lkg", document{1, 3}, 0o600), again)
			return nil // a critical write that failed counts all the same
		})
		assertGivenUp(t, d, err, again)
		assertWrites(t, f, "id", `{"version":1,"value":1}`, `{"version":1,"value":2}`, `{"version":1,"value":3}`)
		f.beforeWrite = nil
		requireOK(t, d.Resume(func(w Dir) error { return w.PutSync("lkg", document{1, 3}, 0o600) }))
	})
	t.Run("cache", func(t *testing.T) {
		f, d := degradedDir(t)
		f.beforeWrite = func(string) error { return errDisk }
		requireOK(t, d.Resume(func(w Dir) error {
			assertError(t, w.Cache().PutSync("cache", document{1, 3}, 0o600), errDisk)
			return nil
		}))
		if d.Failed() != 1 {
			t.Fatalf("%d failed", d.Failed())
		}
	})
	t.Run("callback", func(t *testing.T) {
		_, d := degradedDir(t)
		why := errors.New("nothing to write yet")
		assertGivenUp(t, d, d.Resume(func(Dir) error { return why }), why)
		assertGivenUp(t, d, d.Resume(func(w Dir) error { w.Degrade(why); return nil }), why)
	})
	t.Run("panic", func(t *testing.T) {
		_, d := degradedDir(t)
		func() {
			defer func() {
				if recover() == nil {
					t.Error("panic lost")
				}
			}()
			_ = d.Resume(func(Dir) error { panic("write") })
		}()
		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = d.Resume(func(Dir) error { runtime.Goexit(); return nil })
		}()
		<-done
		if d.Persistent() {
			t.Fatal("persistent after a callback that did not return")
		}
		requireOK(t, d.Resume(func(Dir) error { return nil }))
	})
	t.Run("no write possible", func(t *testing.T) {
		never := func(Dir) error { t.Error("called"); return fs.ErrInvalid }
		assertError(t, Dir{}.Resume(never), ErrMemOnly)
		assertError(t, Open(nil, Options{}).Resume(never), ErrMemOnly)
		ro := Open(newRecordingFS(t), Options{ReadOnly: fs.ErrPermission})
		assertError(t, ro.Resume(never), ErrMemOnly)
		_, d := degradedDir(t)
		requireOK(t, d.Resume(func(w Dir) error {
			if w.Resume(never) == nil {
				t.Error("Resume within Resume")
			}
			return nil
		}))
	})
}

// Writes made beside a Resume are newer than what it writes: they come
// after it, or fail with it. A second Resume finds the work done.
func TestResumeConcurrent(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run("concurrent", func(t *testing.T) {
			f, d := degradedDir(t)
			ctx, cancel := context.WithCancel(t.Context())
			stopped := make(chan error, 1)
			go func() { stopped <- d.Run(ctx) }()
			second := subdir(t, d, "links")
			resumed, again, written := make(chan error, 1), make(chan error, 1), make(chan error, 1)
			entered, release := make(chan struct{}), make(chan struct{})
			calls := 0
			var outcome error
			if fail {
				outcome = errDisk
			}
			write := func(w Dir) error {
				calls++
				if calls > 1 {
					return outcome
				}
				requireOK(t, w.PutSync("id", document{1, 3}, 0o600))
				close(entered)
				<-release
				return outcome
			}
			go func() { resumed <- d.Resume(write) }()
			<-entered
			go func() { written <- d.PutSync("id", document{1, 4}, 0o600) }()

			go func() { again <- second.Resume(write) }()
			requireOK(t, d.Put("queued", document{1, 5}, 0o600))

			if len(written) != 0 || len(again) != 0 {
				t.Fatal("a mutation did not wait for the Resume")
			}
			assertWrites(t, f, "queued")
			close(release)
			firstErr, secondErr, writeErr := <-resumed, <-again, <-written
			requireOK(t, d.Flush())

			if fail {
				assertError(t, firstErr, errDisk)
				assertError(t, secondErr, errDisk)
				assertError(t, writeErr, ErrMemOnly)
				assertWrites(t, f, "queued")
				if calls != 2 || d.Persistent() || d.Failed() != 1 {
					t.Fatalf("%d calls, %s, %d failed", calls, d.Label(), d.Failed())
				}
			} else {
				requireOK(t, firstErr)
				requireOK(t, secondErr)
				requireOK(t, writeErr)
				assertWrites(t, f, "id", `{"version":1,"value":1}`, `{"version":1,"value":2}`, `{"version":1,"value":3}`, `{"version":1,"value":4}`)
				assertWrites(t, f, "queued", `{"version":1,"value":5}`)
				if calls != 1 {
					t.Fatalf("%d calls", calls)
				}
			}
			cancel()
			requireOK(t, <-stopped)
		})
	}
}

// If the process ends in the middle, every file is the old or the new one.
func TestResumeCutShort(t *testing.T) {
	f, d := degradedDir(t)
	func() {
		defer func() { _ = recover() }()
		_ = d.Resume(func(w Dir) error {
			requireOK(t, w.PutSync("id", document{1, 3}, 0o600))
			f.beforeWrite = func(string) error { panic("killed") }
			return w.PutSync("lkg", document{1, 3}, 0o600)
		})
	}()
	next := Open(f, Options{})
	var v document
	requireOK(t, next.Load("id", 1, &v))
	if v.Value != 3 {
		t.Fatalf("id %+v", v)
	}
	assertError(t, next.Load("lkg", 1, &v), fs.ErrNotExist)
}

func TestResumeDiscarded(t *testing.T) {
	f := newRecordingFS(t)
	d := Open(f, Options{})
	requireOK(t, d.Put("old", document{1, 1}, 0600))
	d.Degrade(errDisk)
	requireOK(t, d.Resume(func(w Dir) error { return w.Put("new", document{1, 2}, 0600) }))
	requireOK(t, d.Flush())
	assertWrites(t, f, "old")
	assertWrites(t, f, "new", `{"version":1,"value":2}`)
}
