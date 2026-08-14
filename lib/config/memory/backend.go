package memory

import (
	"fmt"
	"os"
	"strings"
	"sync"

	"github.com/ccontavalli/enkit/lib/config"
)

// Backend provides Open and Explore over in-memory stores.
type Backend struct {
	mu     sync.RWMutex
	stores map[string]*Store
	opts   options
}

// NewRaw returns a new in-memory backend with raw stores.
func NewRaw(mods ...Modifier) (*Backend, error) {
	opts, err := applyOptions(mods...)
	if err != nil {
		return nil, err
	}
	return &Backend{stores: make(map[string]*Store), opts: opts}, nil
}

// Open returns a Store for the specified namespace path.
func (b *Backend) Open(app string, namespace ...string) (config.Store, error) {
	key, err := namespaceKey(app, namespace...)
	if err != nil {
		return nil, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	store, ok := b.stores[key]
	if !ok {
		store = newStore(b.opts)
		b.stores[key] = store
	}
	return store, nil
}

// Explore returns a Store that lists child namespaces under the provided path.
func (b *Backend) Explore(app string, namespace ...string) (config.Explorer, error) {
	if err := config.ValidateScope(app, namespace...); err != nil {
		return nil, err
	}
	return &explorator{backend: b, app: app, base: append([]string(nil), namespace...)}, nil
}

func (b *Backend) ParsePath(path string) (config.ParsedPath, error) {
	return config.DefaultParsePath(path)
}

func (b *Backend) Close() error {
	return nil
}

type explorator struct {
	backend *Backend
	app     string
	base    []string
}

func (s *explorator) List(mods ...config.ListModifier) ([]config.Descriptor, error) {
	opts := &config.ListOptions{}
	if err := config.ListModifiers(mods).Apply(opts); err != nil {
		return nil, err
	}
	if opts.Unmarshal != nil {
		return nil, fmt.Errorf("namespace list does not support unmarshal")
	}
	if opts.Data != nil {
		return nil, fmt.Errorf("namespace list does not support data callbacks")
	}

	prefix, err := namespaceKey(s.app, s.base...)
	if err != nil {
		return nil, err
	}
	if prefix != "" {
		prefix += "/"
	}
	childSet := map[string]struct{}{}

	s.backend.mu.RLock()
	for key := range s.backend.stores {
		if !strings.HasPrefix(key, prefix) {
			continue
		}
		rel := strings.TrimPrefix(key, prefix)
		parts := strings.Split(rel, "/")
		if len(parts) == 0 || parts[0] == "" {
			continue
		}
		childSet[config.DecodeKey(parts[0])] = struct{}{}
	}
	s.backend.mu.RUnlock()

	descs := config.SortedNamespaceDescriptors(s.base, config.KeysFromSet(childSet))

	return opts.Finalize(nil, descs, 0)
}

func (s *explorator) Delete(desc config.Descriptor) error {
	path := config.NamespacePathFromDescriptor(s.base, desc)
	target, err := namespaceKey(s.app, path...)
	if err != nil {
		return err
	}
	prefix := target + "/"

	s.backend.mu.Lock()
	defer s.backend.mu.Unlock()
	deleted := false
	for key := range s.backend.stores {
		if key == target || strings.HasPrefix(key, prefix) {
			delete(s.backend.stores, key)
			deleted = true
		}
	}
	if !deleted {
		return os.ErrNotExist
	}
	return nil
}

func (s *explorator) Close() error { return nil }

func namespaceKey(app string, namespace ...string) (string, error) {
	return config.JoinScope(config.DefaultKeyCodec(), "/", app, namespace...)
}
