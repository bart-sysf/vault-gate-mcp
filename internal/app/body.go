package app

import (
	"net/http"
	"time"
)

// bodyReadTimeout bounds how long reading an /mcp request body may take.
const bodyReadTimeout = 30 * time.Second

// readBodyWithin reads the request body (at most max bytes) under a read
// deadline of d, clears the deadline, and calls next with the buffered body.
func readBodyWithin(d time.Duration, max int64, next http.Handler) http.Handler {
	return next // TODO: stub
}
