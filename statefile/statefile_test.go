package statefile

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

type document struct {
	Version int `json:"version"`
	Value   int `json:"value"`
}

type recordingFS struct {
	beforeWrite func(string) error
	writes      map[string][]string
	OSFS
	mu sync.Mutex
}

func newRecordingFS(t *testing.T) *recordingFS {
	t.Helper()
	return &recordingFS{OSFS: OSFS{Root: t.TempDir()}, writes: make(map[string][]string)}
}

func (f *recordingFS) WriteFile(name string, b []byte, mode fs.FileMode) error {
	f.mu.Lock()
	f.writes[name] = append(f.writes[name], string(b))
	f.mu.Unlock()
	if f.beforeWrite != nil {
		if err := f.beforeWrite(name); err != nil {
			return err
		}
	}
	return f.OSFS.WriteFile(name, b, mode)
}

func (f *recordingFS) written(name string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.writes[name])
}

func TestPutCoalescing(t *testing.T) {
	f := newRecordingFS(t)
	d := Open(f, Options{})
	sub := subdir(t, d, "records/a")
	for i := 1; i <= 3; i++ {
		requireOK(t, sub.Put("first", document{1, i}, 0o600))
	}
	requireOK(t, sub.Put("second", document{1, 9}, 0o600))
	requireOK(t, d.Flush())
	assertWrites(t, f, "records/a/first", `{"version":1,"value":3}`)
	assertWrites(t, f, "records/a/second", `{"version":1,"value":9}`)

	requireOK(t, sub.Put("first", document{1, 4}, 0o600))
	requireOK(t, d.PutSync("records/a/first", document{1, 5}, 0o600))
	requireOK(t, d.Flush())
	assertWrites(t, f, "records/a/first", `{"version":1,"value":3}`, `{"version":1,"value":5}`)
	var got document
	requireOK(t, sub.Load("first", 1, &got))
	if got.Value != 5 {
		t.Errorf("loaded %+v, want value 5", got)
	}
}

func TestRunAndDrain(t *testing.T) {
	f := newRecordingFS(t)
	d := Open(f, Options{})
	reached := make(chan struct{})
	unblock := make(chan struct{})
	f.beforeWrite = func(name string) error {
		if name == "first" {
			close(reached)
			<-unblock
		}
		return nil
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- d.Run(ctx) }()
	requireOK(t, d.Put("first", document{1, 1}, 0o600))
	<-reached
	duplicate := d.Cache().Run(ctx)
	put := d.Put("second", document{1, 2}, 0o600)
	cancel()
	close(unblock)
	requireOK(t, <-done)
	requireOK(t, put)
	assertError(t, duplicate, ErrWriterStarted)
	assertError(t, d.Put("late", document{1, 3}, 0o600), ErrClosed)
	assertWrites(t, f, "second", `{"version":1,"value":2}`)
	assertWrites(t, f, "late")
	requireOK(t, d.PutSync("late", document{1, 4}, 0o600))
}

func TestCleanup(t *testing.T) {
	f := newRecordingFS(t)
	d := Open(f, Options{})
	names := []string{
		".state.tmp12", ".statefile-probe-X", "state.tmp1",
		"records/[one]/.cache.tmp-9", "records/[one]/.keep.tmp-x",
		"records/[one]/state", "records/[one]/nested/.item.tmp-8",
	}
	for _, name := range names {
		requireOK(t, f.OSFS.WriteFile(name, []byte("data"), 0o600))
	}
	requireOK(t, d.Cleanup())
	sub := subdir(t, d, "records/[one]")
	requireOK(t, sub.Cleanup())
	requireOK(t, subdir(t, sub, "nested").Cleanup())
	for i, name := range names {
		_, err := d.ReadFile(name)
		switch i {
		case 0, 1, 3, 6:
			assertError(t, err, fs.ErrNotExist)
		default:
			requireOK(t, err)
		}
	}
}

func TestLoadVersion(t *testing.T) {
	d := Open(newRecordingFS(t), Options{})
	var v document
	assertError(t, d.Load("x", 1, &v), fs.ErrNotExist)
	requireOK(t, d.WriteFile("x", []byte(`{"version":2}`), 0o600))
	err := d.Load("x", 1, &v)
	var newer *TooNewError
	if !errors.As(err, &newer) || newer.Have != 2 || newer.Max != 1 {
		t.Errorf("newer version: %v", err)
	}
	for _, data := range []string{`{`, `{"value":1}`, `{"version":1,"value":"x"}`, `{"version":-1}`} {
		requireOK(t, d.WriteFile("x", []byte(data), 0o600))
		var corrupt *CorruptError
		if err := d.Load("x", 1, &v); !errors.As(err, &corrupt) || corrupt.Unwrap() == nil {
			t.Errorf("load %q: %v", data, err)
		}
	}
	var zero Dir
	assertError(t, zero.Load("x", 1, &v), fs.ErrNotExist)
}

func TestDegraded(t *testing.T) {
	f := newRecordingFS(t)
	var log bytes.Buffer
	d := Open(f, Options{Logger: slog.New(slog.NewTextHandler(&log, nil))})
	requireOK(t, d.Probe())
	if names, err := f.Glob("*"); err != nil || len(names) != 0 {
		t.Fatalf("probe files left: %v, %v", names, err)
	}
	f.beforeWrite = func(string) error { return fs.ErrPermission }
	requireOK(t, d.Put("pending-a", document{1, 1}, 0o600))
	requireOK(t, d.Put("pending-b", document{1, 2}, 0o600))
	err := d.PutSync("first", document{1, 3}, 0o600)
	assertError(t, err, ErrMemOnly)
	assertError(t, err, fs.ErrPermission)
	if d.Persistent() || d.Failed() != 2 || strings.Count(log.String(), "state_readonly") != 1 {
		t.Fatalf("status %s, failed %d, log %s", d.Label(), d.Failed(), &log)
	}
	assertError(t, d.Probe(), ErrMemOnly)
	assertError(t, d.Put("later", document{1, 4}, 0o600), ErrMemOnly)
	requireOK(t, d.Flush())
	assertWrites(t, f, "pending-a")
	assertWrites(t, f, "pending-b")
	assertWrites(t, f, "later")

	log.Reset()
	memory := Open(nil, Options{Logger: slog.New(slog.NewTextHandler(&log, nil))})
	if memory.Persistent() || memory.HasDir() || memory.Label() != "memory(no state directory)" || log.Len() != 0 {
		t.Fatalf("no directory: %s, log %s", memory.Label(), &log)
	}
	assertError(t, memory.Probe(), ErrMemOnly)

	ro := Open(f, Options{Logger: slog.New(slog.NewTextHandler(&log, nil)), ReadOnly: fs.ErrPermission})
	requireOK(t, f.OSFS.WriteFile("durable", []byte("saved"), 0o600))
	want := Label(fs.ErrPermission.Error())
	if !ro.HasDir() || ro.Label() != want || strings.Count(log.String(), "state_readonly") != 1 {
		t.Fatalf("read-only: %s, log %s", ro.Label(), &log)
	}
	b, err := ro.FS(false).ReadFile("durable")
	if err != nil || string(b) != "saved" {
		t.Fatalf("read-only data: %q %v", b, err)
	}
	assertError(t, ro.FS(false).WriteFile("durable", []byte("new"), 0o600), ErrMemOnly)
	requireOK(t, ro.FS(true).WriteFile("durable", []byte("new"), 0o600))
	assertWrites(t, f, "durable")
}

func TestDrainDeadline(t *testing.T) {
	f := newRecordingFS(t)
	now := time.Unix(0, 0)
	d := Open(f, Options{Now: func() time.Time { return now }, DrainTimeout: time.Second})
	f.beforeWrite = func(string) error {
		now = now.Add(time.Second)
		return nil
	}
	requireOK(t, d.Put("first", document{1, 1}, 0o600))
	requireOK(t, d.Put("second", document{1, 2}, 0o600))
	requireOK(t, d.Put("third", document{1, 3}, 0o600))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	requireOK(t, d.Run(ctx))
	assertWrites(t, f, "first", `{"version":1,"value":1}`)
	assertWrites(t, f, "second")
	assertWrites(t, f, "third")
	if got := d.Failed(); got != 2 {
		t.Errorf("failed = %d, want 2", got)
	}
}

func TestSyncBeatsPending(t *testing.T) {
	t.Run("write", func(t *testing.T) {
		f := newRecordingFS(t)
		d := Open(f, Options{})
		requireOK(t, d.Put("item", document{1, 1}, 0o600))
		requireOK(t, d.PutSync("item", document{1, 2}, 0o600))
		requireOK(t, d.Flush())
		assertWrites(t, f, "item", `{"version":1,"value":2}`)
	})
	t.Run("remove", func(t *testing.T) {
		f := newRecordingFS(t)
		d := Open(f, Options{})
		requireOK(t, d.Put("item", document{1, 1}, 0o600))
		assertError(t, d.Remove("item"), fs.ErrNotExist)
		requireOK(t, d.Flush())
		assertWrites(t, f, "item")
	})
}

func TestConcurrentPutDuringSync(t *testing.T) {
	f := newRecordingFS(t)
	d := Open(f, Options{})
	started, proceed := make(chan struct{}), make(chan struct{})
	f.beforeWrite = func(string) error {
		if len(f.written("item")) == 1 {
			close(started)
			<-proceed
		}
		return nil
	}
	requireOK(t, d.Put("item", document{1, 1}, 0o600))
	done := make(chan error, 1)
	go func() { done <- d.PutSync("item", document{1, 2}, 0o600) }()
	<-started
	err := d.Put("item", document{1, 3}, 0o600)
	close(proceed)
	requireOK(t, err)
	requireOK(t, <-done)
	requireOK(t, d.Flush())
	assertWrites(t, f, "item", `{"version":1,"value":2}`, `{"version":1,"value":3}`)
}

func TestCacheFailure(t *testing.T) {
	f := newRecordingFS(t)
	f.beforeWrite = func(name string) error {
		if name == "items/cache" {
			return fs.ErrPermission
		}
		return nil
	}
	var log bytes.Buffer
	d := Open(f, Options{Logger: slog.New(slog.NewTextHandler(&log, nil))})
	sub := subdir(t, d, "items")
	cache := sub.Cache()
	requireOK(t, cache.Put("cache", document{1, 1}, 0o600))
	requireOK(t, cache.Put("cache", document{1, 2}, 0o600))
	assertError(t, d.Flush(), fs.ErrPermission)
	assertError(t, cache.PutSync("cache", document{1, 3}, 0o600), fs.ErrPermission)
	if !d.Persistent() || d.Failed() != 2 || strings.Count(log.String(), "cache mutation failed") != 1 {
		t.Fatalf("status %s, failed %d, log %s", d.Label(), d.Failed(), &log)
	}
	requireOK(t, sub.PutSync("primary", document{1, 4}, 0o600))
	assertError(t, cache.FS(true).WriteFile("cache", []byte("data"), 0o600), fs.ErrPermission)
	assertError(t, sub.PutSync("cache", document{1, 5}, 0o600), ErrMemOnly)
}

func TestDurabilityFailure(t *testing.T) {
	f := newRecordingFS(t)
	f.beforeWrite = func(string) error { return ErrNotDurable }
	d := Open(f, Options{})
	err := d.WriteFile("state", []byte("data"), 0o600)
	assertError(t, err, ErrMemOnly)
	assertError(t, err, ErrNotDurable)
}

func TestOSFS(t *testing.T) {
	root := filepath.Join(t.TempDir(), "state")
	local := OSFS{Root: root}
	d := Open(local, Options{})
	requireOK(t, d.Probe())
	requireOK(t, d.WriteFile("one/two/raw", []byte("data"), 0o600))
	requireOK(t, d.SyncDir("one/two"))
	for _, bad := range []string{"", "../outside", "/outside", "one/../outside", "one\\outside"} {
		assertError(t, d.WriteFile(bad, nil, 0o600), fs.ErrInvalid)
	}
	assertError(t, d.WriteFile(".", nil, 0o600), fs.ErrInvalid)
	_, err := d.Sub("../outside")
	assertError(t, err, fs.ErrInvalid)
	if !d.Persistent() {
		t.Fatal("invalid input disabled the directory")
	}
	ro := OSFS{Root: root, ReadOnly: true}
	b, err := ro.ReadFile("one/two/raw")
	if err != nil || string(b) != "data" {
		t.Fatalf("read raw: %q, %v", b, err)
	}
	assertError(t, ro.WriteFile("one/two/raw", nil, 0o600), fs.ErrPermission)
	var zero OSFS
	_, err = zero.ReadFile("raw")
	assertError(t, err, fs.ErrNotExist)

	lock, err := d.Lock("lock")
	if errors.Is(err, errors.ErrUnsupported) {
		t.Skip("advisory locks unavailable")
	}
	requireOK(t, err)
	if again, lockErr := local.Lock("lock"); lockErr == nil {
		_ = again.Close()
		t.Error("second lock succeeded")
	}
	if _, statErr := os.Stat(filepath.Join(root, "lock")); statErr != nil {
		t.Error(statErr)
	}
	requireOK(t, lock.Close())
	lock, err = local.Lock("lock")
	requireOK(t, err)
	requireOK(t, lock.Close())
}

func subdir(t *testing.T, dir *Dir, name string) *Dir {
	t.Helper()
	sub, err := dir.Sub(name)
	requireOK(t, err)
	return sub
}

func requireOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func assertError(t *testing.T, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Errorf("error %v, want %v", err, want)
	}
}

func assertWrites(t *testing.T, f *recordingFS, name string, want ...string) {
	t.Helper()
	if got := f.written(name); !slices.Equal(got, want) {
		t.Errorf("%s writes %q, want %q", name, got, want)
	}
}
