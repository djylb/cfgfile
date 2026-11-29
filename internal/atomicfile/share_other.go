//go:build !windows

package atomicfile

import (
	"os"

	"github.com/djylb/lifecycle/rt"
)

// OpenShared opens a file for reading. Elsewhere than Windows an open file
// never stops a rename over it.
func OpenShared(path string) (*os.File, error) { return os.Open(path) }

// replaceFile renames from over to.
func replaceFile(from, to string) error { return os.Rename(from, to) }

func replaceRoot(root *rt.OSFS, from, to string) error { return root.Replace(from, to) }
