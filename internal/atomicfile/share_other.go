//go:build !windows

package atomicfile

import "os"

// OpenShared opens a file for reading. Elsewhere than Windows an open file
// never stops a rename over it.
func OpenShared(path string) (*os.File, error) { return os.Open(path) }

// replaceFile renames from over to.
func replaceFile(from, to string, _ WritePolicy) error { return os.Rename(from, to) }
