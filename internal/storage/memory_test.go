package storage

import (
	"context"
	"maps"
	"testing"
	"time"
)

func TestMemoryMetaAndHook(t *testing.T) {
	ctx := context.Background()
	m := NewMemory()
	m.SetMeta("missing.md", "text/plain", map[string]string{"a": "b"}) // no-op
	if _, err := m.Head(ctx, "missing.md"); err == nil {
		t.Fatal("SetMeta created an object")
	}

	m.Set("a.md", []byte("a"), time.Now())
	md := map[string]string{"mtime": "1", "ctime": "2"}
	m.SetMeta("a.md", "text/markdown", md)
	md["mtime"] = "changed" // SetMeta keeps a copy
	_, info, err := m.Get(ctx, "a.md", 100)
	if err != nil {
		t.Fatal(err)
	}
	if info.ContentType != "text/markdown" || !maps.Equal(info.Metadata, map[string]string{"mtime": "1", "ctime": "2"}) {
		t.Errorf("info = %+v", info)
	}

	runs := 0
	m.OnNextPut(func() {
		runs++
		m.Set("a.md", []byte("other"), time.Now())
	})
	m.FailNextPut(ErrNotFound, false) // a failed Put doesn't run the hook
	if _, err := m.Put(ctx, "a.md", []byte("mine"), PutOptions{}); err == nil {
		t.Fatal("injected failure missing")
	}
	if runs != 0 {
		t.Fatal("hook ran after a failed Put")
	}
	if _, err := m.Put(ctx, "a.md", []byte("mine"), PutOptions{}); err != nil {
		t.Fatal(err)
	}
	if data, _, _ := m.Get(ctx, "a.md", 100); string(data) != "other" {
		t.Errorf("after the hook data = %q, want other", data)
	}
	if _, err := m.Put(ctx, "a.md", []byte("mine"), PutOptions{}); err != nil {
		t.Fatal(err)
	}
	if runs != 1 {
		t.Errorf("hook ran %d times, want 1", runs)
	}
	data, _, _ := m.Get(ctx, "a.md", 100)
	if string(data) != "mine" {
		t.Errorf("data = %q, want mine (the hook runs once)", data)
	}
}
