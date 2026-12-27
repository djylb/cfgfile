package atomicfile

import (
	"errors"
	"fmt"
	"syscall"
	"time"

	"github.com/djylb/lifecycle/backoff"
)

const errSharingViolation syscall.Errno = 32

// ReplaceRetry bounds the accumulated windows between replacement attempts.
const ReplaceRetry = time.Second

// Replace replaces to with from, retrying while another program holds the file open.
func (f NativeFS) Replace(from, to string) error {
	return retryReplace(to, func() error { return f.OSFS.Replace(from, to) }, time.Sleep)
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
			if errors.Is(err, syscall.ERROR_ACCESS_DENIED) {
				return fmt.Errorf("cfgfile: cannot replace %s, check permissions or whether another program holds it open: %w", name, err)
			}
			return fmt.Errorf("cfgfile: cannot replace %s, another program holds it open: %w", name, err)
		}
		d := min(wait.Next(), ReplaceRetry-waited)
		sleep(d)
		waited += d
	}
}
