package storage

import (
	"context"
	"errors"
	"testing"
	"time"
)

const testProbeKey = "vault/" + ProbeKeySuffix

func TestMemoryConditions(t *testing.T) {
	ctx := context.Background()
	m := NewMemory()
	etag, err := m.Put(ctx, "k", []byte("a"), PutOptions{IfNoneMatch: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Put(ctx, "k", []byte("b"), PutOptions{IfNoneMatch: true}); !errors.Is(err, ErrPreconditionFailed) {
		t.Errorf("full IfNoneMatch on existing key: %v", err)
	}
	if _, err := m.Put(ctx, "k", []byte("b"), PutOptions{IfMatch: `"other"`}); !errors.Is(err, ErrPreconditionFailed) {
		t.Errorf("full IfMatch mismatch: %v", err)
	}
	if _, err := m.Put(ctx, "missing", []byte("b"), PutOptions{IfMatch: etag}); !errors.Is(err, ErrPreconditionFailed) {
		t.Errorf("full IfMatch on absent key: %v", err)
	}
	if _, err := m.Put(ctx, "k", []byte("b"), PutOptions{IfMatch: etag}); err != nil {
		t.Errorf("full IfMatch match: %v", err)
	}

	m.SetConditionalSupport(CapCreate)
	if _, err := m.Put(ctx, "k", []byte("c"), PutOptions{IfNoneMatch: true}); !errors.Is(err, ErrPreconditionFailed) {
		t.Errorf("create IfNoneMatch: %v", err)
	}
	if _, err := m.Put(ctx, "k", []byte("c"), PutOptions{IfMatch: `"other"`}); err != nil {
		t.Errorf("create ignores IfMatch: %v", err)
	}

	m.SetConditionalSupport(CapNone)
	if _, err := m.Put(ctx, "k", []byte("d"), PutOptions{IfNoneMatch: true}); err != nil {
		t.Errorf("none ignores IfNoneMatch: %v", err)
	}

	boom := errors.New("connection reset")
	m.FailNextPut(boom, false)
	if _, err := m.Put(ctx, "n1", []byte("x"), PutOptions{}); !errors.Is(err, boom) {
		t.Errorf("FailNextPut: %v", err)
	}
	if _, err := m.Head(ctx, "n1"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unapplied put stored the object: %v", err)
	}
	m.FailNextPut(boom, true)
	if _, err := m.Put(ctx, "n2", []byte("x"), PutOptions{}); !errors.Is(err, boom) {
		t.Errorf("FailNextPut applied: %v", err)
	}
	if _, err := m.Head(ctx, "n2"); err != nil {
		t.Errorf("applied put did not store the object: %v", err)
	}
	if _, err := m.Put(ctx, "n3", []byte("x"), PutOptions{}); err != nil {
		t.Errorf("FailNextPut is not one-shot: %v", err)
	}
}

func TestProbe(t *testing.T) {
	ctx := context.Background()
	for _, c := range []Capability{CapFull, CapCreate, CapNone} {
		t.Run(string(c), func(t *testing.T) {
			m := NewMemory()
			m.SetConditionalSupport(c)
			got, err := Probe(ctx, m, testProbeKey)
			if err != nil || got != c {
				t.Errorf("Probe = %q, %v; want %q", got, err, c)
			}
			data, _, err := m.Get(ctx, testProbeKey, 100)
			if err != nil || string(data) != string(probeBody) || len(data) != 39 {
				t.Errorf("marker = %q, %v", data, err)
			}
		})
	}
	t.Run("existing marker", func(t *testing.T) {
		m := NewMemory()
		m.Set(testProbeKey, probeBody, time.Now())
		got, err := Probe(ctx, m, testProbeKey)
		if err != nil || got != CapFull {
			t.Errorf("Probe = %q, %v; want full", got, err)
		}
	})
	t.Run("error", func(t *testing.T) {
		m := NewMemory()
		m.FailNextPut(errors.New("connection refused"), false)
		if got, err := Probe(ctx, m, testProbeKey); err == nil {
			t.Errorf("Probe = %q, want an error", got)
		}
	})
	t.Run("unsupported", func(t *testing.T) {
		m := NewMemory()
		m.FailNextPut(&StatusError{Code: 501}, false)
		if got, err := Probe(ctx, m, testProbeKey); err != nil || got != CapNone {
			t.Errorf("Probe = %q, %v; want none", got, err)
		}
	})
}
