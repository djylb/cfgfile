package cfgfile

import (
	"errors"
	"io/fs"
	"time"

	"github.com/djylb/cfgfile/internal/atomicfile"
)

func lockWrites(path string, o *Options) (func(), error) {
	if !o.LockWrites {
		return func() {}, nil
	}
	target, err := atomicfile.OpenPath(o.FS, path, true)
	if err != nil {
		return nil, err
	}
	defer target.Close()
	for {
		lock, err := target.Lock(target.Name + ".lock")
		switch {
		case err == nil:
			return func() { _ = lock.Close() }, nil
		case errors.Is(err, errors.ErrUnsupported):
			return func() {}, nil
		case errors.Is(err, fs.ErrExist):
			time.Sleep(10 * time.Millisecond)
		default:
			return nil, err
		}
	}
}
