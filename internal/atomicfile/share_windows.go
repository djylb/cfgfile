//go:build windows

package atomicfile

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/djylb/lifecycle/backoff"
	"github.com/djylb/lifecycle/rt"
)

// OpenShared opens a file for reading with FILE_SHARE_DELETE besides read
// and write sharing. Readers can keep reading the old file after replacement.
func OpenShared(path string) (*os.File, error) {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: path, Err: err}
	}
	h, err := syscall.CreateFile(p, syscall.GENERIC_READ,
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE,
		nil, syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL|syscall.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: path, Err: err}
	}
	return os.NewFile(uintptr(h), path), nil
}

const errSharingViolation syscall.Errno = 32

var kernel32 = syscall.NewLazyDLL("kernel32.dll")

// ReplaceRetry bounds the accumulated windows between replacement attempts.
const ReplaceRetry = time.Second

// replaceFile follows the already resolved parent of a custom file write.
func replaceFile(from, to string) error {
	root, err := rt.OpenOSFS(filepath.Dir(to))
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	return retryReplace(to, func() error { return root.Replace(filepath.Base(from), filepath.Base(to)) }, time.Sleep)
}

func replaceRoot(root *rt.OSFS, from, to string) error {
	return retryReplace(to, func() error { return root.Replace(from, to) }, time.Sleep)
}

func retryReplace(name string, replace func() error, sleep func(time.Duration)) error {
	wait := backoff.New(backoff.Config{Initial: 5 * time.Millisecond, Max: 200 * time.Millisecond, Factor: 2}, nil)
	var waited time.Duration
	for {
		err := replace()
		if !errors.Is(err, syscall.ERROR_ACCESS_DENIED) && !errors.Is(err, errSharingViolation) {
			return err
		}
		if waited >= ReplaceRetry {
			return fmt.Errorf("cfgfile: cannot replace %s, another program holds it open: %w", name, err)
		}
		d := wait.Next()
		sleep(d)
		waited += d
	}
}
