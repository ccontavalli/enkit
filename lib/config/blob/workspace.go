package blob

import (
	"fmt"
	"io"
	"net/url"
	"strings"

	"github.com/ccontavalli/enkit/lib/config"
)

type loaderWorkspaceAdapter struct {
	workspace config.LoaderWorkspace
}

// WrapLoaderWorkspace adapts a config loader workspace into a blob stream
// workspace while preserving the hierarchy established by Open.
//
// Each Open expects the resolved config loader to also implement
// blob.StreamLoader. This is true for file-backed loaders such as directory and
// memory, but not guaranteed for all config loader backends. The concrete
// loader backend owns physical key encoding.
func WrapLoaderWorkspace(workspace config.LoaderWorkspace) StreamWorkspace {
	return &loaderWorkspaceAdapter{workspace: workspace}
}

func (w *loaderWorkspaceAdapter) Open(name string, namespace ...string) (StreamLoader, error) {
	if w.workspace == nil {
		return nil, fmt.Errorf("config loader workspace is required")
	}
	if err := config.ValidateScope(name, namespace...); err != nil {
		return nil, err
	}
	loader, err := w.workspace.Open(name, namespace...)
	if err != nil {
		return nil, err
	}
	stream, ok := loader.(StreamLoader)
	if !ok {
		_ = loader.Close()
		parts := append([]string{name}, namespace...)
		return nil, fmt.Errorf("loader for %s does not implement blob.StreamLoader", strings.Join(parts, "/"))
	}
	return stream, nil
}

func (w *loaderWorkspaceAdapter) Close() error {
	if w.workspace == nil {
		return nil
	}
	return w.workspace.Close()
}

type prefixedStore struct {
	store  Store
	prefix string
}

// PrefixStore returns a logical store view that prepends prefix to every flat
// key. The wrapped backend remains responsible for physical key encoding.
func PrefixStore(store Store, prefix string) Store {
	return &prefixedStore{store: store, prefix: prefix}
}

func (s *prefixedStore) List() ([]Descriptor, error) {
	descs, err := s.store.List()
	if err != nil {
		return nil, err
	}
	out := make([]Descriptor, 0, len(descs))
	for _, desc := range descs {
		rel, ok := stripScopePrefix(s.prefix, desc.Key())
		if !ok || rel == "" {
			continue
		}
		out = append(out, Key(rel))
	}
	return out, nil
}

func (s *prefixedStore) Stat(desc Descriptor) (Stat, error) {
	return s.store.Stat(Key(s.prefix + desc.Key()))
}

func (s *prefixedStore) DownloadURL(desc Descriptor, opts ...TransferOption) (*url.URL, error) {
	return s.store.DownloadURL(Key(s.prefix+desc.Key()), opts...)
}

func (s *prefixedStore) UploadURL(desc Descriptor, opts ...TransferOption) (*url.URL, error) {
	return s.store.UploadURL(Key(s.prefix+desc.Key()), opts...)
}

func (s *prefixedStore) Delete(desc Descriptor) error {
	return s.store.Delete(Key(s.prefix + desc.Key()))
}

func (s *prefixedStore) Close() error { return nil }

type prefixedStreamLoader struct {
	loader StreamLoader
	prefix string
}

// PrefixStreamLoader returns a logical loader view that prepends prefix to
// every flat key. The wrapped backend remains responsible for physical key
// encoding.
func PrefixStreamLoader(loader StreamLoader, prefix string) StreamLoader {
	return &prefixedStreamLoader{loader: loader, prefix: prefix}
}

func (l *prefixedStreamLoader) List(mods ...config.ListModifier) ([]string, error) {
	opts := &config.ListOptions{}
	if err := config.ListModifiers(mods).Apply(opts); err != nil {
		return nil, err
	}
	keys, err := l.loader.List()
	if err != nil {
		return nil, err
	}
	filtered := make([]string, 0, len(keys))
	for _, key := range keys {
		rel, ok := stripScopePrefix(l.prefix, key)
		if !ok || rel == "" {
			continue
		}
		filtered = append(filtered, rel)
	}
	return opts.FinalizeKeys(l, filtered, 0)
}

func (l *prefixedStreamLoader) Reader(name string) (io.ReadCloser, error) {
	return l.loader.Reader(l.prefix + name)
}

func (l *prefixedStreamLoader) Read(name string) ([]byte, error) {
	reader, err := l.Reader(name)
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	return io.ReadAll(reader)
}

func (l *prefixedStreamLoader) Writer(name string) (io.WriteCloser, error) {
	return l.loader.Writer(l.prefix + name)
}

func (l *prefixedStreamLoader) Write(name string, data []byte) error {
	writer, err := l.Writer(name)
	if err != nil {
		return err
	}
	if _, err := writer.Write(data); err != nil {
		_ = writer.Close()
		return err
	}
	return writer.Close()
}

func (l *prefixedStreamLoader) Delete(name string) error {
	return l.loader.Delete(l.prefix + name)
}

func (l *prefixedStreamLoader) Close() error { return nil }

func stripScopePrefix(prefix string, key string) (string, bool) {
	if prefix == "" {
		return key, true
	}
	if !strings.HasPrefix(key, prefix) {
		return "", false
	}
	return strings.TrimPrefix(key, prefix), true
}
