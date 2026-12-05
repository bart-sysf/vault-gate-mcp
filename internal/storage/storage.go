// Package storage reads and writes vault objects in S3-compatible object
// storage. The syncer reads with List, Get and Head; the writer creates notes
// with conditional Puts.
package storage

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// Object is one listed object.
type Object struct {
	Key          string
	Size         int64
	ETag         string    // as returned, quotes included; opaque
	LastModified time.Time // UTC
}

// ObjectInfo is an object with its HEAD or GET metadata.
type ObjectInfo struct {
	Object
	ContentType string
	Metadata    map[string]string // lowercase keys, no x-amz-meta- prefix
}

// PutOptions are the optional attributes of a Put.
type PutOptions struct {
	ContentType string
	Metadata    map[string]string
	IfNoneMatch bool   // send If-None-Match: *
	IfMatch     string // send If-Match: <value> when non-empty
}

var (
	// ErrPreconditionFailed means a conditional Put failed its condition
	// (HTTP 412).
	ErrPreconditionFailed = errors.New("storage: precondition failed")
	// ErrConditionalConflict means a concurrent operation conflicted with a
	// conditional Put (HTTP 409).
	ErrConditionalConflict = errors.New("storage: conditional request conflict")

	// ErrNotFound means the object does not exist.
	ErrNotFound = errors.New("storage: object not found")
	// ErrTooLarge means the object body exceeds the requested maximum.
	ErrTooLarge = errors.New("storage: object too large")
)

// StatusError is a request that got an HTTP error response not mapped to a
// sentinel error.
type StatusError struct {
	Code int
	Err  error
}

func (e *StatusError) Error() string { return fmt.Sprintf("status %d: %v", e.Code, e.Err) }
func (e *StatusError) Unwrap() error { return e.Err }

// Storage is the object storage the server mirrors.
type Storage interface {
	// List calls fn for every object under prefix, page by page. A returned
	// error means the listing is incomplete and must not be used for
	// deletions.
	List(ctx context.Context, prefix string, fn func(Object) error) error
	// Get returns the body of key, or ErrTooLarge when it exceeds maxBytes.
	Get(ctx context.Context, key string, maxBytes int64) ([]byte, ObjectInfo, error)
	// Head returns the attributes of key, or ErrNotFound.
	Head(ctx context.Context, key string) (ObjectInfo, error)
	// Put stores data at key with exactly one request (no retries) and returns
	// the ETag.
	Put(ctx context.Context, key string, data []byte, opts PutOptions) (etag string, err error)
}
