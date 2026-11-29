package atomicfile

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"runtime"

	"github.com/djylb/lifecycle/rt"
)

// WriteRootFile atomically publishes state within root. Config edits use
// WriteFileFunc because preserving the target can follow an external link.
func WriteRootFile(root *rt.OSFS, name string, data []byte, mode fs.FileMode) error {
	return rt.Publish(rootPublisher{root}, name, bytes.NewReader(data), mode)
}

type rootPublisher struct{ *rt.OSFS }

//nolint:ireturn // The filesystem interface requires this result type.
func (p rootPublisher) Create(name string, mode fs.FileMode) (rt.WriteFileHandle, error) {
	handle, err := p.OSFS.Create(name, mode)
	if err != nil {
		return nil, err
	}
	// The mode of a state replacement is explicitly requested, including
	// bits the process umask would remove during Create.
	f, ok := handle.(*os.File)
	if !ok {
		return nil, errors.Join(fmt.Errorf("cfgfile: cannot set mode of temporary file %s", name), handle.Close(), p.Remove(name))
	}
	if err := f.Chmod(mode); err != nil && runtime.GOOS != goosWindows && runtime.GOOS != goosPlan9 {
		return nil, errors.Join(err, f.Close(), p.Remove(name))
	}
	return handle, nil
}

func (p rootPublisher) Replace(from, to string) error {
	return replaceRoot(p.OSFS, from, to)
}

func (p rootPublisher) SyncDir(name string) error { return SyncRootDir(p.OSFS, name) }

// SyncRootDir syncs name through an open root where supported.
func SyncRootDir(root *rt.OSFS, name string) error {
	switch runtime.GOOS {
	case goosPlan9, "js", "wasip1":
		return nil
	default:
		return root.SyncDir(name)
	}
}
