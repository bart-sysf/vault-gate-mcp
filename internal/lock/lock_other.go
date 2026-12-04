//go:build !unix || solaris || aix

package lock

import (
	"errors"
	"runtime"
)

// Lock is a held lock.
type Lock struct{}

// Acquire is not supported on this platform.
func Acquire(string) (*Lock, error) {
	return nil, errors.New("lock: unsupported platform " + runtime.GOOS)
}

// Release does nothing.
func (l *Lock) Release() error { return nil }
