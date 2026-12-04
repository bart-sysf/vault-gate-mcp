// Package mirror keeps the local copy of the vault. Every file system access
// goes through an os.Root, so no path can escape the mirror directory.
package mirror

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"strings"
	"syscall"
)

const (
	// MetaDir holds the server's own files inside the mirror.
	MetaDir = ".vault-gate-mcp"
	tmpDir  = MetaDir + "/tmp"
)

// ErrPathConflict means a file or directory is in the way of a write.
var ErrPathConflict = errors.New("mirror: path conflicts with an existing file or directory")

// Mirror is the local copy of the vault.
type Mirror struct {
	root *os.Root
}

// Open opens the mirror in dir, creates its temporary directory with mode
// 0700 and removes anything left in it.
func Open(dir string) (*Mirror, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("mirror: %w", err)
	}
	m := &Mirror{root: root}
	if err := m.clearTmp(); err != nil {
		_ = root.Close()
		return nil, err
	}
	return m, nil
}

func (m *Mirror) clearTmp() error {
	if err := m.root.MkdirAll(tmpDir, 0o700); err != nil {
		return fmt.Errorf("mirror: create temporary directory: %w", err)
	}
	entries, err := fs.ReadDir(m.root.FS(), tmpDir)
	if err != nil {
		return fmt.Errorf("mirror: read temporary directory: %w", err)
	}
	for _, e := range entries {
		if err := m.root.RemoveAll(tmpDir + "/" + e.Name()); err != nil {
			return fmt.Errorf("mirror: clear temporary directory: %w", err)
		}
	}
	return nil
}

// Close releases the mirror directory.
func (m *Mirror) Close() error { return m.root.Close() }

// Write atomically replaces the file at p with data. Parent directories are
// created with mode 0700 and the file gets mode 0600. It returns
// ErrPathConflict when a file is in the way of a parent directory or p is a
// directory.
func (m *Mirror) Write(p string, data []byte) error {
	if err := checkName(p); err != nil {
		return err
	}
	if dir := path.Dir(p); dir != "." {
		if err := m.root.MkdirAll(dir, 0o700); err != nil {
			if errors.Is(err, syscall.ENOTDIR) || errors.Is(err, fs.ErrExist) {
				return fmt.Errorf("mirror: write %q: %w", p, ErrPathConflict)
			}
			return fmt.Errorf("mirror: write %q: %w", p, err)
		}
	}
	if info, err := m.root.Lstat(p); err == nil && info.IsDir() {
		return fmt.Errorf("mirror: write %q: %w", p, ErrPathConflict)
	}
	tmp, err := m.writeTemp(data)
	if err != nil {
		return fmt.Errorf("mirror: write %q: %w", p, err)
	}
	if err := m.root.Rename(tmp, p); err != nil {
		_ = m.root.Remove(tmp)
		if errors.Is(err, syscall.EISDIR) || errors.Is(err, syscall.ENOTDIR) || errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("mirror: write %q: %w", p, ErrPathConflict)
		}
		return fmt.Errorf("mirror: write %q: %w", p, err)
	}
	return nil
}

func (m *Mirror) writeTemp(data []byte) (string, error) {
	var b [12]byte
	_, _ = rand.Read(b[:])
	name := tmpDir + "/" + hex.EncodeToString(b[:])
	f, err := m.root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	_, werr := f.Write(data)
	if werr == nil {
		werr = f.Sync()
	}
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		_ = m.root.Remove(name)
		return "", werr
	}
	return name, nil
}

// Read returns the content of the file at p.
func (m *Mirror) Read(p string) ([]byte, error) {
	if err := checkName(p); err != nil {
		return nil, err
	}
	data, err := m.root.ReadFile(p)
	if err != nil {
		return nil, fmt.Errorf("mirror: read %q: %w", p, err)
	}
	return data, nil
}

// Remove deletes the file at p, then every parent directory that became
// empty, up to but not including the mirror root. A missing file is not an
// error.
func (m *Mirror) Remove(p string) error {
	if err := checkName(p); err != nil {
		return err
	}
	if err := m.root.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("mirror: remove %q: %w", p, err)
	}
	for dir := path.Dir(p); dir != "."; dir = path.Dir(dir) {
		if err := m.root.Remove(dir); err != nil {
			break // not empty, or already gone
		}
	}
	return nil
}

// Walk calls fn with the slash-separated path and size of every regular file
// in the mirror. It skips entries whose name starts with "." (including the
// server's own directory), symlinks and other non-regular files.
func (m *Mirror) Walk(fn func(p string, size int64) error) error {
	return fs.WalkDir(m.root.FS(), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return fmt.Errorf("mirror: walk: %w", err)
		}
		if p == "." {
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() || !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return fmt.Errorf("mirror: walk: %w", err)
		}
		return fn(p, info.Size())
	})
}

func checkName(p string) error {
	if !fs.ValidPath(p) || p == "." || p == MetaDir || strings.HasPrefix(p, MetaDir+"/") {
		return fmt.Errorf("mirror: invalid path %q", p)
	}
	return nil
}
