//go:build windows

package atomicfile

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/djylb/lifecycle/rt"
)

func TestReplaceRetry(t *testing.T) {
	for _, tc := range []struct {
		name      string
		intervals []int
		release   bool
	}{
		{name: "release", release: true, intervals: []int{5, 10}},
		{name: "budget", intervals: []int{5, 10, 20, 40, 80, 160, 200, 200, 200, 200}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			from, to := filepath.Join(dir, "source"), filepath.Join(dir, "destination")
			for _, path := range []string{from, to} {
				if err := os.WriteFile(path, []byte(path), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			h, err := os.Open(from)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = h.Close() })

			root, err := rt.OpenOSFS(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = root.Close() }()
			var intervals []int
			err = retryReplace(to, func() error { return root.Replace(filepath.Base(from), filepath.Base(to)) }, func(d time.Duration) {
				intervals = append(intervals, int(d/time.Millisecond))
				if tc.release && len(intervals) == len(tc.intervals) {
					if closeErr := h.Close(); closeErr != nil {
						t.Fatal(closeErr)
					}
				}
			})
			if !slices.Equal(intervals, tc.intervals) {
				t.Fatalf("intervals (ms) = %v, want %v", intervals, tc.intervals)
			}
			if tc.release {
				if err != nil {
					t.Fatal(err)
				}
				if got, readErr := os.ReadFile(to); readErr != nil || string(got) != from {
					t.Fatalf("replacement = %q, %v", got, readErr)
				}
				return
			}
			if err == nil || !strings.HasPrefix(err.Error(), "cfgfile: ") ||
				(!errors.Is(err, errSharingViolation) && !errors.Is(err, syscall.ERROR_ACCESS_DENIED)) {
				t.Fatalf("unexpected retry error: %v", err)
			}
		})
	}
}

func TestRootReplaceLongPath(t *testing.T) {
	part := strings.Repeat("d", 100)
	dir := filepath.Join(t.TempDir(), part, part, part)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	root, err := rt.OpenOSFS(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	const path = "state"
	if writeErr := WriteFileFunc(NativeFS{root}, path, 0o600, put("old")); writeErr != nil {
		t.Fatal(writeErr)
	}
	t.Run("closed", func(t *testing.T) {
		if writeErr := WriteFileFunc(NativeFS{root}, path, 0o600, put("old")); writeErr != nil {
			t.Fatal(writeErr)
		}
	})
	t.Run("shared", func(t *testing.T) {
		ro, err := rt.OpenOSFSReadOnly(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = ro.Close() }()
		old, err := ro.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = old.Close() }()
		if writeErr := WriteFileFunc(NativeFS{root}, path, 0o600, put("new")); writeErr != nil {
			t.Fatal(writeErr)
		}
		if got, readErr := io.ReadAll(old); readErr != nil || string(got) != "old" {
			t.Fatalf("shared handle: %q, %v", got, readErr)
		}
		if got, readErr := ro.ReadFile(path); readErr != nil || string(got) != "new" {
			t.Fatalf("current file: %q, %v", got, readErr)
		}
	})
}

func put(s string) func(io.Writer) error {
	return func(w io.Writer) error {
		_, err := io.WriteString(w, s)
		return err
	}
}

func TestReplaceDenied(t *testing.T) {
	err := retryReplace("config", func() error {
		return &os.PathError{Op: "rename", Path: "config", Err: syscall.ERROR_ACCESS_DENIED}
	}, func(time.Duration) {})
	if !errors.Is(err, syscall.ERROR_ACCESS_DENIED) || !strings.Contains(err.Error(), "permissions") {
		t.Fatalf("access denial reported as a sharing violation: %v", err)
	}
}
