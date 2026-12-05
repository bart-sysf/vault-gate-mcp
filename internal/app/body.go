package app

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"os"
	"time"
)

// bodyReadTimeout bounds how long reading an /mcp request body may take.
const bodyReadTimeout = 30 * time.Second

// readBodyWithin reads the request body (at most max bytes) under a read
// deadline of d, clears the deadline, and calls next with the buffered body.
// A body that is not read within d gets 408; next is not called then.
// Clearing the deadline keeps a long-running handler's context alive, which a
// server-wide ReadTimeout would cancel.
func readBodyWithin(d time.Duration, max int64, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rc := http.NewResponseController(w)
		// Without deadline support (such as under httptest.ResponseRecorder)
		// the body is read without a deadline.
		_ = rc.SetReadDeadline(time.Now().Add(d))
		data, err := io.ReadAll(io.LimitReader(r.Body, max))
		if err != nil {
			if errors.Is(err, os.ErrDeadlineExceeded) {
				http.Error(w, "request body read timed out", http.StatusRequestTimeout)
				return
			}
			http.Error(w, "cannot read request body", http.StatusBadRequest)
			return
		}
		_ = rc.SetReadDeadline(time.Time{})
		r.Body = io.NopCloser(bytes.NewReader(data))
		next.ServeHTTP(w, r)
	})
}
