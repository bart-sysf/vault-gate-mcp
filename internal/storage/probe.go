package storage

import (
	"context"
	"errors"
	"fmt"
	"net/http"
)

// Capability is the conditional-write support of a backend.
type Capability string

const (
	// CapNone means the backend ignores or rejects write conditions.
	CapNone Capability = "none"
	// CapCreate means If-None-Match: * works, If-Match does not.
	CapCreate Capability = "create"
	// CapFull means both If-None-Match: * and If-Match work.
	CapFull Capability = "full"
)

// ProbeKeySuffix is appended to the storage prefix to form the probe marker
// key. Its hidden segment keeps it out of the mirror.
const ProbeKeySuffix = ".vault-gate-mcp/conditional-probe"

var probeBody = []byte("vault-gate-mcp conditional-write probe\n")

const probeMismatch = `"vault-gate-mcp-probe-mismatch"`

// unsupported reports whether err means the backend rejected the condition
// itself (400 or 501).
func unsupported(err error) bool {
	var se *StatusError
	return errors.As(err, &se) && (se.Code == http.StatusBadRequest || se.Code == http.StatusNotImplemented)
}

// Probe detects the conditional-write support of st with a marker object at
// key, which it never deletes. It returns an error when the probe could not
// finish.
func Probe(ctx context.Context, st Storage, key string) (Capability, error) {
	put := func(opts PutOptions) error {
		opts.ContentType = "text/plain; charset=utf-8"
		_, err := st.Put(ctx, key, probeBody, opts)
		return err
	}
	// 1. Create the marker if it is missing.
	switch err := put(PutOptions{IfNoneMatch: true}); {
	case err == nil, errors.Is(err, ErrPreconditionFailed):
	case unsupported(err):
		return CapNone, nil
	default:
		return "", fmt.Errorf("probe: create marker: %w", err)
	}
	// 2. The marker exists now, so the same create must fail.
	switch err := put(PutOptions{IfNoneMatch: true}); {
	case errors.Is(err, ErrPreconditionFailed):
	case err == nil, unsupported(err):
		return CapNone, nil
	default:
		return "", fmt.Errorf("probe: repeat create: %w", err)
	}
	// 3. Read the marker's ETag.
	info, err := st.Head(ctx, key)
	if err != nil {
		return "", fmt.Errorf("probe: head marker: %w", err)
	}
	// 4. A mismatching If-Match must fail.
	switch err := put(PutOptions{IfMatch: probeMismatch}); {
	case errors.Is(err, ErrPreconditionFailed):
	case err == nil, unsupported(err):
		return CapCreate, nil
	default:
		return "", fmt.Errorf("probe: mismatching if-match: %w", err)
	}
	// 5. A matching If-Match must succeed.
	switch err := put(PutOptions{IfMatch: info.ETag}); {
	case err == nil:
		return CapFull, nil
	case errors.Is(err, ErrPreconditionFailed), unsupported(err):
		return CapCreate, nil
	default:
		return "", fmt.Errorf("probe: matching if-match: %w", err)
	}
}
