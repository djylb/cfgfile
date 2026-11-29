package statefile

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/djylb/lifecycle/rt"
)

type unsyncedFS struct{ *rt.MemoryFS }

func (unsyncedFS) SyncDir(string) error { return errors.New("sync failed") }

func (m unsyncedFS) WriteFile(name string, data []byte, mode fs.FileMode) error {
	return rt.Publish(m, name, bytes.NewReader(data), mode)
}

func TestCommittedStateWithoutDirectorySync(t *testing.T) {
	var memory rt.MemoryFS
	requireOK(t, memory.WriteFile("state", []byte("original"), 0o600))
	d := Open(unsyncedFS{&memory}, Options{})
	err := d.WriteFile("state", []byte("replacement"), 0o600)
	assertError(t, err, ErrNotDurable)
	assertError(t, err, rt.ErrNotDurable)
	data, err := memory.ReadFile("state")
	requireOK(t, err)
	if string(data) != "replacement" {
		t.Fatalf("live state = %q", data)
	}
	memory.Crash()
	data, err = memory.ReadFile("state")
	requireOK(t, err)
	if string(data) != "original" {
		t.Fatalf("state after crash = %q", data)
	}
}

func TestOSFSModeAndContainment(t *testing.T) {
	root := t.TempDir()
	f := OSFS{Root: root}
	requireOK(t, f.WriteFile("state", []byte("data"), 0o662))
	info, err := os.Stat(filepath.Join(root, "state"))
	requireOK(t, err)
	if runtime.GOOS != "windows" && runtime.GOOS != "plan9" && info.Mode().Perm() != 0o662 {
		t.Fatalf("requested mode: %o", info.Mode().Perm())
	}
	outside := t.TempDir()
	if linkErr := os.Symlink(outside, filepath.Join(root, "escape")); linkErr != nil {
		t.Skip(linkErr)
	}
	if writeErr := f.WriteFile("escape/state", []byte("new"), 0o600); writeErr == nil {
		t.Fatal("state write crossed the root")
	}
	_, err = os.Stat(filepath.Join(outside, "state"))
	assertError(t, err, fs.ErrNotExist)
}
