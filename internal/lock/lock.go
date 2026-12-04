// Package lock holds an exclusive, process-lifetime lock on a file so that
// only one process uses the index and mirror at a time.
package lock

import "errors"

// ErrLocked means another process holds the lock.
var ErrLocked = errors.New("lock: held by another process")
