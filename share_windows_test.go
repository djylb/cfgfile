//go:build windows

package cfgfile

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReplaceWhileOpen(t *testing.T) {
	p := filepath.Join(t.TempDir(), "app.jsonc")
	if err := os.WriteFile(p, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Our own reader shares delete: replacing succeeds, and the reader
	// still sees the old content.
	r, err := openRead(p, &Options{})
	if err != nil {
		t.Fatal(err)
	}
	if writeErr := WriteFile(p, []byte(`{"a": 1}`), 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}
	old, err := io.ReadAll(r)
	if err != nil || string(old) != "{}" {
		t.Fatal(string(old), err)
	}
	if closeErr := r.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if got, _ := os.ReadFile(p); string(got) != `{"a": 1}` {
		t.Fatalf("%q", got)
	}

	// Another program's default open blocks replacement: bounded retries,
	// then a clear error, and the temporary file is removed.
	h, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	err = WriteFile(p, []byte(`{"a": 2}`), 0o600)
	if err == nil || !strings.Contains(err.Error(), "another program holds it open") {
		t.Fatal(err)
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(p), ".publish-*")); len(left) != 0 {
		t.Fatal("temporary file left:", left)
	}
	// Once it is closed, writing works again.
	if closeErr := h.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if writeErr := WriteFile(p, []byte(`{"a": 3}`), 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}
}
