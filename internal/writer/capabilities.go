package writer

import (
	"context"
	"log/slog"
	"sync"

	"github.com/bart-sysf/vault-gate-mcp/internal/storage"
)

// Capabilities holds the conditional-write capability of the storage: known
// at once for a declared setting, or detected by a probe for "auto".
type Capabilities struct {
	probing sync.Mutex // held while a probe runs

	mu    sync.Mutex
	cap   storage.Capability
	known bool
}

// NewCapabilities returns the capability for setting: none, create and full
// are known at once; auto stays unknown until Resolve succeeds.
func NewCapabilities(setting string) *Capabilities {
	c := &Capabilities{}
	switch c2 := storage.Capability(setting); c2 {
	case storage.CapNone, storage.CapCreate, storage.CapFull:
		c.cap, c.known = c2, true
	}
	return c
}

// Get returns the capability and whether it is known.
func (c *Capabilities) Get() (storage.Capability, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cap, c.known
}

// Resolve probes the storage with the marker at key when the capability is
// still unknown. It returns at once when the capability is known or another
// Resolve is running.
func (c *Capabilities) Resolve(ctx context.Context, st storage.Storage, key string, log *slog.Logger) {
	if _, ok := c.Get(); ok {
		return
	}
	if !c.probing.TryLock() {
		return
	}
	defer c.probing.Unlock()
	if _, ok := c.Get(); ok {
		return
	}
	got, err := storage.Probe(ctx, st, key)
	if err != nil {
		if ctx.Err() == nil {
			log.Warn("conditional-write probe failed", "error", err.Error())
		}
		return
	}
	c.mu.Lock()
	c.cap, c.known = got, true
	c.mu.Unlock()
	log.Info("conditional writes detected", "capability", string(got))
}
