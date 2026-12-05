package storage

import (
	"context"
	"errors"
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

func TestMemoryOffline(t *testing.T) {
	ctx := context.Background()
	m := NewMemory()
	m.Set("a.md", []byte("a"), time.Now())
	down := errors.New("connection refused")
	m.SetOffline(down)

	ops := map[string]func() error{
		"list": func() error { return m.List(ctx, "", func(Object) error { return nil }) },
		"get":  func() error { _, _, err := m.Get(ctx, "a.md", 100); return err },
		"head": func() error { _, err := m.Head(ctx, "a.md"); return err },
		"put":  func() error { _, err := m.Put(ctx, "b.md", []byte("b"), PutOptions{}); return err },
	}
	for name, op := range ops {
		if err := op(); !errors.Is(err, down) {
			t.Errorf("%s while offline: %v, want %v", name, err, down)
		}
	}
	m.SetOffline(nil)
	if _, err := m.Head(ctx, "b.md"); !errors.Is(err, ErrNotFound) {
		t.Errorf("offline put stored an object: %v", err)
	}
	for name, op := range ops {
		if err := op(); err != nil {
			t.Errorf("%s after SetOffline(nil): %v", name, err)
		}
	}

	reset := errors.New("connection reset")
	m.OfflineAfterNextPut(reset)
	if _, err := m.Put(ctx, "c.md", []byte("c"), PutOptions{}); !errors.Is(err, reset) {
		t.Errorf("put = %v, want %v", err, reset)
	}
	if _, _, err := m.Get(ctx, "c.md", 100); !errors.Is(err, reset) {
		t.Errorf("get after OfflineAfterNextPut = %v, want %v", err, reset)
	}
	m.SetOffline(nil)
	if data, _, err := m.Get(ctx, "c.md", 100); err != nil || string(data) != "c" {
		t.Errorf("get after recovery = %q, %v", data, err)
	}
}
