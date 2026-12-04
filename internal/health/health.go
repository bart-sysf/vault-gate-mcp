// Package health serves the liveness and readiness endpoints. Neither needs
// authentication and neither reveals configuration.
package health

import (
	"encoding/json"
	"net/http"
)

type readiness struct {
	Ready  bool   `json:"ready"`
	Reason string `json:"reason,omitempty"`
}

// Handler serves GET /healthz and GET /readyz (HEAD is matched by the GET
// patterns). ready reports whether the server is ready and, if not, why.
func Handler(ready func() (bool, string)) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, _ *http.Request) {
		ok, reason := ready()
		if ok {
			writeJSON(w, http.StatusOK, readiness{Ready: true})
			return
		}
		writeJSON(w, http.StatusServiceUnavailable, readiness{Ready: false, Reason: reason})
	})
	return mux
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
