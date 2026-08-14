package blob

import (
	"errors"
	"fmt"
	"io"
	"net/http"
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
// config.StreamingLoader. This is true for file-backed loaders such as
// directory and memory, but not guaranteed for all config loader backends. The
// concrete loader backend owns physical key encoding.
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
	stream, ok := loader.(config.StreamingLoader)
	if !ok {
		_ = loader.Close()
		parts := append([]string{name}, namespace...)
		return nil, fmt.Errorf("loader for %s does not implement config.StreamingLoader", strings.Join(parts, "/"))
	}
	return &configStreamAdapter{loader: stream}, nil
}

type configStreamAdapter struct {
	loader config.StreamingLoader
}

// WrapStreamingLoader adapts a descriptor-based config streaming loader to a
// string-keyed blob streaming loader.
func WrapStreamingLoader(loader config.StreamingLoader) StreamLoader {
	return &configStreamAdapter{loader: loader}
}

func (a *configStreamAdapter) List(mods ...config.ListModifier) ([]string, error) {
	return a.loader.List(mods...)
}

func (a *configStreamAdapter) Reader(name string) (io.ReadCloser, error) {
	return a.loader.Reader(config.Key(name))
}

func (a *configStreamAdapter) Writer(name string) (config.StreamWriter, error) {
	return a.loader.Writer(config.Key(name))
}

func (a *configStreamAdapter) Delete(name string) error {
	return a.loader.Delete(config.Key(name))
}

func (a *configStreamAdapter) Close() error {
	return a.loader.Close()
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

func (s *prefixedStore) List(mods ...ListModifier) ([]Descriptor, error) {
	opts := &ListOptions{}
	if err := ListModifiers(mods).Apply(opts); err != nil {
		return nil, err
	}
	innerMods := []ListModifier{}
	if opts.Key != nil {
		innerMods = append(innerMods, WithKey(func(desc Descriptor, _ []byte) error {
			rel, ok := stripScopePrefix(s.prefix, desc.Key())
			if !ok || rel == "" {
				return nil
			}
			return opts.Key(Key(rel), nil)
		}))
	}
	descs, err := s.store.List(innerMods...)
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
	return opts.Finalize(out)
}

func (s *prefixedStore) Stat(desc Descriptor) (Stat, error) {
	return s.store.Stat(Key(s.prefix + desc.Key()))
}

func (s *prefixedStore) DownloadURL(desc Descriptor, mods ...DownloadModifier) (*url.URL, error) {
	return s.store.DownloadURL(Key(s.prefix+desc.Key()), mods...)
}

func (s *prefixedStore) UploadURL(desc Descriptor, mods ...UploadModifier) (*url.URL, http.Header, error) {
	return s.store.UploadURL(Key(s.prefix+desc.Key()), mods...)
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
	callback, needsData := opts.SelectedCallback()
	// Adding one constant prefix preserves key ordering, and all matching keys
	// form one contiguous range. Translate the relative lower bound and let the
	// wrapped loader apply pagination before it invokes a callback or returns
	// accumulated keys.
	//
	// Do not manufacture this lower bound for an unbounded listing. Some
	// loaders stream key callbacks only when all range options remain zero;
	// adding StartFrom would make them collect and sort the full key set.
	hasRange := opts.StartFrom != "" || opts.Offset != 0 || opts.Limit != 0
	innerMods := []config.ListModifier{}
	if hasRange {
		start := l.prefix
		if opts.StartFrom != "" {
			start = l.prefix + opts.StartFrom
		}
		innerMods = append(innerMods,
			config.WithStartFrom(config.Key(start)),
			config.WithOffset(opts.Offset),
			config.WithLimit(opts.Limit),
		)
	}
	if callback != nil {
		translated := func(desc config.Descriptor, data []byte) error {
			rel, ok := stripScopePrefix(l.prefix, desc.Key())
			if !ok || rel == "" {
				return nil
			}
			return callback(config.Key(rel), data)
		}
		if needsData {
			innerMods = append(innerMods, config.WithData(translated))
		} else {
			innerMods = append(innerMods, config.WithKey(translated))
		}
	}
	keys, err := l.loader.List(innerMods...)
	if err != nil {
		return nil, err
	}
	// Callback backends normally return no keys. For ordinary listings, convert
	// the wrapped loader's prefixed keys back into this view's relative keys.
	filtered := make([]string, 0, len(keys))
	for _, key := range keys {
		rel, ok := stripScopePrefix(l.prefix, key)
		if !ok || rel == "" {
			continue
		}
		filtered = append(filtered, rel)
	}
	// Requested ranges and data callbacks were delegated to the wrapped loader.
	// Flags for options the caller did not select are ignored by FinalizeKeys.
	return opts.FinalizeKeys(
		nil,
		filtered,
		config.OptimizedStartFrom|config.OptimizedOffsetLimit|config.OptimizedData,
	)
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

func (l *prefixedStreamLoader) Writer(name string) (config.StreamWriter, error) {
	return l.loader.Writer(l.prefix + name)
}

func (l *prefixedStreamLoader) Write(name string, data []byte) error {
	writer, err := l.Writer(name)
	if err != nil {
		return err
	}
	if _, err := writer.Write(data); err != nil {
		return errors.Join(err, writer.Abort())
	}
	return writer.Commit()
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
