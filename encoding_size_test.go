package cfgfile_test

import (
	"bytes"
	"math"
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

func TestLoadMaxSize(t *testing.T) {
	o := opts()
	o.Limits = &jwcc.Limits{MaxSize: math.MaxInt}
	if _, err := cfgfile.Load[Config](write(t, v2), o); err != nil {
		t.Fatal(err)
	}
}
