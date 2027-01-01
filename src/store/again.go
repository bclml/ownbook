package store

import (
	"errors"
	"runtime"
	"syscall"
	"time"
)

// Again repeats moving or removing a file for about a second while Windows says
// that another program has it open. Virus scanners open every new file for a
// moment.
func Again(do func() error) error {
	err := do()
	for wait := 10 * time.Millisecond; err != nil && runtime.GOOS == "windows" && wait < time.Second; wait *= 2 {
		const denied, shared = syscall.Errno(5), syscall.Errno(32)
		if !errors.Is(err, denied) && !errors.Is(err, shared) {
			return err
		}
		time.Sleep(wait)
		err = do()
	}
	return err
}
