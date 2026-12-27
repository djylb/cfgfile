package cfgfile_test

import (
	"bytes"
	"testing"

	"github.com/djylb/cfgfile"
	"github.com/djylb/cfgfile/jwcc"
)

// Content already in memory is not held to the read limit of a file.
func TestToJSONLargeContent(t *testing.T) {
	raw := append([]byte(`{"a":"`), bytes.Repeat([]byte("x"), jwcc.DefaultMaxSize)...)
	raw = append(raw, `"} // end`...)
	out, err := cfgfile.ToJSON(raw, "")
	if err != nil || len(out) <= jwcc.DefaultMaxSize {
		t.Fatal(len(out), err)
	}
	if _, err := cfgfile.Format(raw, nil); err != nil {
		t.Fatal(err)
	}
}
