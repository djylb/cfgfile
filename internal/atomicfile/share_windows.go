//go:build windows

package atomicfile

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"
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
const renameOp = "rename"

// ReplaceRetry bounds how long replacement waits for other programs.
const ReplaceRetry = time.Second

// replaceFile retries when an external handle briefly blocks replacement.
func replaceFile(from, to string, policy WritePolicy) error {
	wait, waited := 5*time.Millisecond, time.Duration(0)
	for {
		err := renameWindows(from, to, policy)
		if !renameBlocked(err) {
			return err
		}
		if waited >= ReplaceRetry {
			return fmt.Errorf("cfgfile: cannot replace %s, another program holds it open: %w", to, err)
		}
		time.Sleep(wait)
		waited += wait
		wait = min(2*wait, 200*time.Millisecond)
	}
}

func renameBlocked(err error) bool {
	return errors.Is(err, syscall.ERROR_ACCESS_DENIED) || errors.Is(err, errSharingViolation)
}

func renameWindows(from, to string, policy WritePolicy) error {
	if policy == Replace {
		// Prefer a write-through rename for state. POSIX semantics can
		// still replace a destination kept open by delete-sharing readers.
		err := moveFileThrough(from, to)
		if !renameBlocked(err) {
			return err
		}
		if posixErr := posixRename(from, to); !errors.Is(posixErr, errNoPosixRename) {
			return posixErr
		}
		return err
	}
	err := posixRename(from, to)
	if errors.Is(err, errNoPosixRename) {
		return moveFileThrough(from, to)
	}
	return err
}

var (
	kernel32                       = syscall.NewLazyDLL("kernel32.dll")
	procSetFileInformationByHandle = kernel32.NewProc("SetFileInformationByHandle")
	procMoveFileEx                 = kernel32.NewProc("MoveFileExW")
	errNoPosixRename               = errors.New("POSIX rename not supported")
)

const (
	fileRenameInfoEx              = 22 // FILE_INFO_BY_HANDLE_CLASS
	fileRenameFlagReplaceIfExists = 0x1
	fileRenameFlagPosixSemantics  = 0x2
	accessDelete                  = 0x00010000 // DELETE
	errInvalidParameter           = syscall.Errno(87)
	errNotSupported               = syscall.Errno(50)
	errInvalidFunction            = syscall.Errno(1)
)

// fileRenameInfo is FILE_RENAME_INFO; FileName continues past the struct.
type fileRenameInfo struct {
	Flags          uint32 // union with ReplaceIfExists
	RootDirectory  syscall.Handle
	FileNameLength uint32 // in bytes, without the terminating NUL
	FileName       [1]uint16
}

// posixRename renames from over to through a handle to from. It returns
// an error wrapping errNoPosixRename where the system or file system
// cannot do it.
func posixRename(from, to string) error {
	abs, err := filepath.Abs(to)
	if err != nil {
		return err
	}
	name, err := syscall.UTF16FromString(abs)
	if err != nil {
		return err
	}
	nameLen := len(name) - 1 // exclude the terminating NUL
	const maxPathUTF16 = 32767
	if nameLen < 0 || nameLen > maxPathUTF16 {
		return &os.LinkError{Op: renameOp, Old: from, New: to, Err: syscall.ENAMETOOLONG}
	}
	if procSetFileInformationByHandle.Find() != nil {
		return errNoPosixRename
	}
	p, err := syscall.UTF16PtrFromString(from)
	if err != nil {
		return err
	}
	h, err := syscall.CreateFile(p, accessDelete|syscall.SYNCHRONIZE,
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE,
		nil, syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return &os.LinkError{Op: renameOp, Old: from, New: to, Err: err}
	}
	defer func() { _ = syscall.CloseHandle(h) }() // a rename error is what matters
	size := unsafe.Offsetof(fileRenameInfo{}.FileName) + uintptr(len(name))*2
	buf := make([]uint64, (size+7)/8) // 8-byte aligned
	info := (*fileRenameInfo)(unsafe.Pointer(&buf[0]))
	info.Flags = fileRenameFlagReplaceIfExists | fileRenameFlagPosixSemantics
	info.FileNameLength = uint32(nameLen) * 2
	copy(unsafe.Slice(&info.FileName[0], len(name)), name)
	r, _, e := procSetFileInformationByHandle.Call(uintptr(h), fileRenameInfoEx, uintptr(unsafe.Pointer(info)), size)
	if r != 0 {
		return nil
	}
	if errors.Is(e, errInvalidParameter) || errors.Is(e, errNotSupported) || errors.Is(e, errInvalidFunction) {
		return errors.Join(errNoPosixRename, e)
	}
	return &os.LinkError{Op: renameOp, Old: from, New: to, Err: e}
}

func moveFileThrough(from, to string) error {
	src, err := longPath(from)
	if err != nil {
		return err
	}
	dst, err := longPath(to)
	if err != nil {
		return err
	}
	const replaceExisting, writeThrough = 0x1, 0x8 // MOVEFILE_REPLACE_EXISTING, MOVEFILE_WRITE_THROUGH
	ok, _, err := procMoveFileEx.Call(uintptr(unsafe.Pointer(src)), uintptr(unsafe.Pointer(dst)), replaceExisting|writeThrough)
	if ok == 0 {
		return &os.LinkError{Op: renameOp, Old: from, New: to, Err: err}
	}
	return nil
}

func longPath(name string) (*uint16, error) {
	p, err := filepath.Abs(name)
	if err != nil {
		return nil, err
	}
	switch {
	case strings.HasPrefix(p, `\\?\`), strings.HasPrefix(p, `\\.\`):
	case strings.HasPrefix(p, `\\`):
		p = `\\?\UNC\` + p[2:]
	default:
		p = `\\?\` + p
	}
	return syscall.UTF16PtrFromString(p)
}
