package cfgfile_test

import (
	"os/exec"
	"runtime"
	"strings"
	"testing"
)

// TestStandardLibraryOnly checks that every package, tests included,
// depends on the standard library, this module and the clock, filesystem and retry primitives.
func TestStandardLibraryOnly(t *testing.T) {
	if runtime.GOOS == "js" || runtime.GOOS == "wasip1" {
		t.Skip("cannot run the go command")
	}
	goCmd, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go command")
	}
	const backoff = "github.com/djylb/lifecycle/backoff"
	const rt = "github.com/djylb/lifecycle/rt"
	const module = "github.com/djylb/cfgfile"
	const timeshim = "github.com/djylb/timeshim" // the injectable clock, standard library only
	out, err := exec.CommandContext(t.Context(), goCmd, "list", "-deps", "-test", "-f", "{{.ImportPath}} {{.Standard}}", module+"/...").Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	for line := range strings.Lines(string(out)) {
		path, std, _ := strings.Cut(strings.TrimSpace(line), " ")
		if std != "true" && path != module && path != timeshim && path != backoff && path != rt && !strings.HasPrefix(path, module+"/") && !strings.HasPrefix(path, module+".") && !strings.HasPrefix(path, module+"_") {
			t.Errorf("dependency outside the standard library: %s", path)
		}
	}
}
