package cfgfile_test

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/djylb/cfgfile"
)

func TestWriteFileFunc(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	if err := cfgfile.WriteFileFunc(path, 0o600, nil); !errors.Is(err, cfgfile.ErrInvalid) {
		t.Fatalf("nil callback: %v", err)
	}
	if err := cfgfile.WriteFile(path, []byte("old"), 0o640); err != nil {
		t.Fatal(err)
	}
	stopped := errors.New("stop stream")
	writeErr := cfgfile.WriteFileFunc(path, 0o600, func(w io.Writer) error {
		if _, err := io.WriteString(w, "partial"); err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil || string(data) != "old" {
			t.Fatalf("during write: %q, %v", data, err)
		}
		return stopped
	})
	if !errors.Is(writeErr, stopped) {
		t.Fatal(writeErr)
	}
	data, readErr := os.ReadFile(path)
	if readErr != nil || string(data) != "old" {
		t.Fatalf("after failure: %q, %v", data, readErr)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
		t.Fatalf("temporary file cleanup: %v, %v", entries, err)
	}
	if err := cfgfile.WriteFileFunc(path, 0o600, func(w io.Writer) error {
		for _, part := range []string{"new", " config"} {
			if _, writeErr := io.WriteString(w, part); writeErr != nil {
				return writeErr
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	data, readErr = os.ReadFile(path)
	if readErr != nil || string(data) != "new config" {
		t.Fatalf("after success: %q, %v", data, readErr)
	}
	if runtime.GOOS != "windows" && runtime.GOOS != "plan9" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != 0o640 {
			t.Fatalf("preserved permissions = %o", got)
		}
	}
}

func TestWriteFileReplacePermissions(t *testing.T) {
	if runtime.GOOS == "windows" || runtime.GOOS == "plan9" {
		t.Skip("POSIX permission bits are not supported")
	}
	path := filepath.Join(t.TempDir(), "private")
	opts := cfgfile.WriteOptions{ReplacePermissions: true}
	for _, stream := range []bool{false, true} {
		if err := cfgfile.WriteFileWithOptions(path, []byte("public"), 0o644, opts); err != nil {
			t.Fatal(err)
		}
		var err error
		if stream {
			err = cfgfile.WriteFileFuncWithOptions(path, 0o600, opts, func(w io.Writer) error {
				_, writeErr := io.WriteString(w, "private")
				return writeErr
			})
		} else {
			err = cfgfile.WriteFileWithOptions(path, []byte("private"), 0o600, opts)
		}
		if err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != 0o600 {
			t.Fatalf("stream=%t: permissions = %o", stream, got)
		}
	}
}

func ExampleWriteFileFunc() {
	dir, err := os.MkdirTemp("", "config-example")
	if err != nil {
		return
	}
	defer func() { _ = os.RemoveAll(dir) }()
	path := filepath.Join(dir, "config.txt")
	err = cfgfile.WriteFileFunc(path, 0o600, func(w io.Writer) error {
		_, writeErr := fmt.Fprintln(w, "enabled=true")
		return writeErr
	})
	if err != nil {
		fmt.Println(err)
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		fmt.Println(err)
		return
	}
	fmt.Print(string(data))
	// Output: enabled=true
}
