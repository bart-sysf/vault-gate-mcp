package storage

import (
	"context"
	"crypto/md5" // mimics S3 single-part ETags
	"encoding/hex"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"
)

// Memory is an in-memory Storage for tests, with fault injection. It is safe
// for concurrent use.
type Memory struct {
	mu       sync.Mutex
	objects  map[string]memObject
	now      func() time.Time
	pageSize int
	listErr  error
	getErr   map[string]error
	blocked  map[string]chan struct{}
	gets     int
	calls    []string
	cond     Capability
	putErr   error
	putApply bool
	putHook  func()
	// offline fails every operation while set; offlineAfterPut is the error
	// the next Put fails with after storing its object.
	offline         error
	offlineAfterPut error
}

type memObject struct {
	data         []byte
	etag         string
	lastModified time.Time
	contentType  string
	metadata     map[string]string
}

// NewMemory returns an empty Memory with a page size of 1000.
func NewMemory() *Memory {
	return &Memory{
		objects:  map[string]memObject{},
		now:      time.Now,
		pageSize: defaultPageSize,
		getErr:   map[string]error{},
		blocked:  map[string]chan struct{}{},
		cond:     CapFull,
	}
}

// SetConditionalSupport sets which Put conditions Memory honors (default
// CapFull). CapNone ignores both, CapCreate honors only IfNoneMatch.
func (m *Memory) SetConditionalSupport(c Capability) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.cond = c
}

// FailNextPut makes the next Put return err. With applied, that Put stores
// the object first, which simulates a lost response.
func (m *Memory) FailNextPut(err error, applied bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.putErr, m.putApply = err, applied
}

func memETag(data []byte) string {
	sum := md5.Sum(data)
	return `"` + hex.EncodeToString(sum[:]) + `"`
}

// SetClock sets the clock Put uses for LastModified.
func (m *Memory) SetClock(now func() time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.now = now
}

// Set stores data at key with the given LastModified.
func (m *Memory) Set(key string, data []byte, lastModified time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.objects[key] = memObject{data: slices.Clone(data), etag: memETag(data), lastModified: lastModified.UTC()}
}

// SetMeta sets the content type and a copy of the metadata of the object at
// key. It does nothing when key does not exist.
func (m *Memory) SetMeta(key, contentType string, md map[string]string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	o, ok := m.objects[key]
	if !ok {
		return
	}
	o.contentType, o.metadata = contentType, maps.Clone(md)
	m.objects[key] = o
}

// OnNextPut runs fn once, after the next successful Put has stored its
// object and outside the lock, so fn may call Set. It simulates another
// writer right after a Put.
func (m *Memory) OnNextPut(fn func()) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.putHook = fn
}

// SetOffline makes every List, Get, Head and Put fail with err, without
// effect, until SetOffline(nil).
func (m *Memory) SetOffline(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.offline = err
}

// OfflineAfterNextPut makes the next Put store its object and then fail with
// err, and leaves Memory offline with err afterwards, as if the connection
// dropped after the request reached the storage.
func (m *Memory) OfflineAfterNextPut(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.offlineAfterPut = err
}

// Delete removes key.
func (m *Memory) Delete(key string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.objects, key)
}

// SetPageSize sets the listing page size.
func (m *Memory) SetPageSize(n int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pageSize = n
}

// FailList makes the next listing return err after delivering its first page.
func (m *Memory) FailList(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.listErr = err
}

// FailGet makes every Get of key fail with err until FailGet(key, nil).
func (m *Memory) FailGet(key string, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err == nil {
		delete(m.getErr, key)
		return
	}
	m.getErr[key] = err
}

// BlockGet makes a Get of key block until release is called or its context
// is done; in the latter case the Get returns the context error.
func (m *Memory) BlockGet(key string) (release func()) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ch := make(chan struct{})
	m.blocked[key] = ch
	var once sync.Once
	return func() {
		once.Do(func() {
			m.mu.Lock()
			if m.blocked[key] == ch {
				delete(m.blocked, key)
			}
			m.mu.Unlock()
			close(ch)
		})
	}
}

// Gets returns the number of Get calls so far.
func (m *Memory) Gets() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.gets
}

// Calls returns the operation names called so far, in order.
func (m *Memory) Calls() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.calls)
}

// List implements Storage.
func (m *Memory) List(ctx context.Context, prefix string, fn func(Object) error) error {
	m.mu.Lock()
	m.calls = append(m.calls, "List")
	if m.offline != nil {
		err := m.offline
		m.mu.Unlock()
		return fmt.Errorf("storage: list %q: %w", prefix, err)
	}
	var keys []string
	for k := range m.objects {
		if len(k) >= len(prefix) && k[:len(prefix)] == prefix {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	objs := make([]Object, len(keys))
	for i, k := range keys {
		o := m.objects[k]
		objs[i] = Object{Key: k, Size: int64(len(o.data)), ETag: o.etag, LastModified: o.lastModified}
	}
	pageSize, listErr := m.pageSize, m.listErr
	m.listErr = nil
	m.mu.Unlock()

	for start := 0; start < len(objs); start += pageSize {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("storage: list %q: %w", prefix, err)
		}
		if start > 0 && listErr != nil {
			return fmt.Errorf("storage: list %q: %w", prefix, listErr)
		}
		for _, o := range objs[start:min(start+pageSize, len(objs))] {
			if err := fn(o); err != nil {
				return err
			}
		}
	}
	if listErr != nil { // at most one page: fail after it
		return fmt.Errorf("storage: list %q: %w", prefix, listErr)
	}
	return nil
}

// Get implements Storage.
func (m *Memory) Get(ctx context.Context, key string, maxBytes int64) ([]byte, ObjectInfo, error) {
	m.mu.Lock()
	m.calls = append(m.calls, "Get")
	m.gets++
	if m.offline != nil {
		err := m.offline
		m.mu.Unlock()
		return nil, ObjectInfo{}, fmt.Errorf("storage: get %q: %w", key, err)
	}
	block := m.blocked[key]
	m.mu.Unlock()
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			return nil, ObjectInfo{}, fmt.Errorf("storage: get %q: %w", key, ctx.Err())
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, ObjectInfo{}, fmt.Errorf("storage: get %q: %w", key, err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.getErr[key]; err != nil {
		return nil, ObjectInfo{}, fmt.Errorf("storage: get %q: %w", key, err)
	}
	o, ok := m.objects[key]
	if !ok {
		return nil, ObjectInfo{}, fmt.Errorf("storage: get %q: %w", key, ErrNotFound)
	}
	if int64(len(o.data)) > maxBytes {
		return nil, ObjectInfo{}, fmt.Errorf("storage: get %q: %w", key, ErrTooLarge)
	}
	return slices.Clone(o.data), o.info(key), nil
}

// Head implements Storage.
func (m *Memory) Head(ctx context.Context, key string) (ObjectInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls = append(m.calls, "Head")
	if m.offline != nil {
		return ObjectInfo{}, fmt.Errorf("storage: head %q: %w", key, m.offline)
	}
	o, ok := m.objects[key]
	if !ok {
		return ObjectInfo{}, fmt.Errorf("storage: head %q: %w", key, ErrNotFound)
	}
	return o.info(key), nil
}

// Put implements Storage.
func (m *Memory) Put(ctx context.Context, key string, data []byte, opts PutOptions) (string, error) {
	etag, hook, err := m.put(key, data, opts)
	if hook != nil {
		hook()
	}
	return etag, err
}

// put stores the object and returns the OnNextPut hook to run after a
// successful Put.
func (m *Memory) put(key string, data []byte, opts PutOptions) (string, func(), error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls = append(m.calls, "Put")
	if m.offline != nil {
		return "", nil, fmt.Errorf("storage: put %q: %w", key, m.offline)
	}
	failErr, failApply := m.putErr, m.putApply
	m.putErr, m.putApply = nil, false
	if m.offlineAfterPut != nil {
		// The object reaches the storage, then the connection drops.
		failErr, failApply = m.offlineAfterPut, true
		m.offline, m.offlineAfterPut = m.offlineAfterPut, nil
	}
	if failErr != nil && !failApply {
		return "", nil, fmt.Errorf("storage: put %q: %w", key, failErr)
	}
	existing, exists := m.objects[key]
	if failErr == nil {
		if opts.IfNoneMatch && m.cond != CapNone && exists {
			return "", nil, fmt.Errorf("storage: put %q: %w", key, ErrPreconditionFailed)
		}
		if opts.IfMatch != "" && m.cond == CapFull && (!exists || existing.etag != opts.IfMatch) {
			return "", nil, fmt.Errorf("storage: put %q: %w", key, ErrPreconditionFailed)
		}
	}
	o := memObject{
		data:         slices.Clone(data),
		etag:         memETag(data),
		lastModified: m.now().UTC(),
		contentType:  opts.ContentType,
		metadata:     maps.Clone(opts.Metadata),
	}
	m.objects[key] = o
	if failErr != nil {
		return "", nil, fmt.Errorf("storage: put %q: %w", key, failErr)
	}
	hook := m.putHook
	m.putHook = nil
	return o.etag, hook, nil
}

func (o memObject) info(key string) ObjectInfo {
	md := maps.Clone(o.metadata)
	if md == nil {
		md = map[string]string{}
	}
	return ObjectInfo{
		Object:      Object{Key: key, Size: int64(len(o.data)), ETag: o.etag, LastModified: o.lastModified},
		ContentType: o.contentType,
		Metadata:    md,
	}
}
