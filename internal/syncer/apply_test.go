package syncer

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bart-sysf/vault-gate-mcp/internal/index"
	"github.com/bart-sysf/vault-gate-mcp/internal/storage"
)

func TestApplyLocalThenPoll(t *testing.T) {
	e := newEnv(t, nil)
	e.set("a.md", "existing")
	e.poll()

	ctx := context.Background()
	data := body("created by the writer")
	etag, err := e.st.Put(ctx, prefix+"Inbox/new.md", data, storage.PutOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.s.ApplyLocal(ctx, "Inbox/new.md", data, etag); err != nil {
		t.Fatal(err)
	}
	if got, _ := e.file("Inbox/new.md"); got != string(data) {
		t.Errorf("mirror file = %q", got)
	}
	n := e.notes()["Inbox/new.md"]
	if n.ContentHash != index.ContentHash(data) || n.RemoteETag != etag || n.RemoteLastModified != "" || n.SyncState != index.StateSynced {
		t.Errorf("row = %+v", n)
	}

	res := e.poll()
	if res.MetadataUpdated != 1 || res.Deleted != 0 || res.Downloaded != 0 {
		t.Fatalf("result = %+v", res)
	}
	if lm := e.notes()["Inbox/new.md"].RemoteLastModified; lm == "" {
		t.Error("remote_last_modified not updated by the poll")
	}
}

func TestRunCallsAfterPoll(t *testing.T) {
	e := newEnv(t, func(c *Config) { c.PollInterval = 10 * time.Millisecond })
	var calls atomic.Int32
	var listsAtFirst atomic.Int32
	e.s.SetAfterPoll(func(context.Context) {
		if calls.Add(1) == 1 {
			lists := 0
			for _, c := range e.st.Calls() {
				if c == "List" {
					lists++
				}
			}
			listsAtFirst.Store(int32(lists))
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		e.s.Run(ctx)
		close(done)
	}()
	deadline := time.Now().Add(5 * time.Second)
	for calls.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
	if calls.Load() < 2 {
		t.Errorf("after-poll calls = %d, want at least 2", calls.Load())
	}
	if listsAtFirst.Load() != 1 {
		t.Errorf("first hook call after %d polls, want 1", listsAtFirst.Load())
	}
}
