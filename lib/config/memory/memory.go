// Package memory provides an in-memory loader suitable for tests and benchmarks.
package memory

import (
	"bytes"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/ccontavalli/enkit/lib/config"
)

// Loader is an in-memory implementation of config.Loader and blob.StreamLoader.
//
// Data is stored in memory only and is lost on process exit.
type Loader struct {
	mu   sync.RWMutex
	data map[string]entry
}

type entry struct {
	data    []byte
	modTime time.Time
}

// Open returns a new in-memory loader.
func Open() *Loader {
	return &Loader{data: make(map[string]entry)}
}

// List returns the stored keys in sorted order.
func (m *Loader) List(mods ...config.ListModifier) ([]string, error) {
	opts := &config.ListOptions{}
	if err := config.ListModifiers(mods).Apply(opts); err != nil {
		return nil, err
	}
	callback, needsData := opts.SelectedCallback()
	m.mu.RLock()
	defer m.mu.RUnlock()
	if callback != nil && !needsData && opts.StartFrom == "" && opts.Offset == 0 && opts.Limit == 0 {
		for key := range m.data {
			if err := callback(config.Key(key), nil); err != nil {
				return nil, err
			}
		}
		return opts.FinalizeKeys(m, nil, 0)
	}
	keys := make([]string, 0, len(m.data))
	for key := range m.data {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return opts.FinalizeKeys(m, keys, 0)
}

// Read returns a copy of the stored data.
func (m *Loader) Read(name string) ([]byte, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	entry, ok := m.data[name]
	if !ok {
		return nil, os.ErrNotExist
	}
	return append([]byte(nil), entry.data...), nil
}

// Write stores a copy of the data.
func (m *Loader) Write(name string, data []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.data[name] = entry{
		data:    append([]byte(nil), data...),
		modTime: time.Now(),
	}
	return nil
}

// Delete removes the key if present.
func (m *Loader) Delete(name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.data[name]; !ok {
		return os.ErrNotExist
	}
	delete(m.data, name)
	return nil
}

func (m *Loader) Close() error {
	return nil
}

// Reader returns a seekable reader for the stored data.
func (m *Loader) Reader(name string) (io.ReadCloser, error) {
	m.mu.RLock()
	entry, ok := m.data[name]
	m.mu.RUnlock()
	if !ok {
		return nil, os.ErrNotExist
	}
	data := append([]byte(nil), entry.data...)
	return &readSeekerCloser{
		Reader: bytes.NewReader(data),
		info: memoryFileInfo{
			name:    filepath.Base(name),
			size:    int64(len(data)),
			modTime: entry.modTime,
		},
	}, nil
}

// Writer returns a write-closer that stores the written data on close.
func (m *Loader) Writer(name string) (config.StreamWriter, error) {
	return &memoryWriter{loader: m, key: name}, nil
}

type readSeekerCloser struct {
	*bytes.Reader
	info memoryFileInfo
}

func (r *readSeekerCloser) Close() error {
	return nil
}

func (r *readSeekerCloser) Stat() (fs.FileInfo, error) {
	return r.info, nil
}

type memoryFileInfo struct {
	name    string
	size    int64
	modTime time.Time
}

func (m memoryFileInfo) Name() string       { return m.name }
func (m memoryFileInfo) Size() int64        { return m.size }
func (m memoryFileInfo) Mode() fs.FileMode  { return 0o600 }
func (m memoryFileInfo) ModTime() time.Time { return m.modTime }
func (m memoryFileInfo) IsDir() bool        { return false }
func (m memoryFileInfo) Sys() interface{}   { return nil }

type memoryWriter struct {
	loader *Loader
	key    string
	data   []byte
	offset int64
}

func (w *memoryWriter) Write(p []byte) (int, error) {
	if w.loader == nil {
		return 0, fmt.Errorf("writer already closed")
	}
	end := int(w.offset) + len(p)
	if end > len(w.data) {
		grown := make([]byte, end)
		copy(grown, w.data)
		w.data = grown
	}
	copy(w.data[int(w.offset):end], p)
	w.offset += int64(len(p))
	return len(p), nil
}

func (w *memoryWriter) Seek(offset int64, whence int) (int64, error) {
	if w.loader == nil {
		return 0, fmt.Errorf("writer already closed")
	}
	var base int64
	switch whence {
	case io.SeekStart:
		base = 0
	case io.SeekCurrent:
		base = w.offset
	case io.SeekEnd:
		base = int64(len(w.data))
	default:
		return 0, fmt.Errorf("unsupported seek mode: %d", whence)
	}
	next := base + offset
	if next < 0 {
		return 0, fmt.Errorf("negative seek offset")
	}
	w.offset = next
	return next, nil
}

func (w *memoryWriter) Commit() error {
	if w.loader == nil {
		return nil
	}
	w.loader.Write(w.key, w.data)
	w.loader = nil
	w.data = nil
	return nil
}

func (w *memoryWriter) Abort() error {
	w.loader = nil
	w.data = nil
	return nil
}
