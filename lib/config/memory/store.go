package memory

import (
	"fmt"
	"os"
	"reflect"
	"sync"

	"github.com/ccontavalli/enkit/lib/config"
	"github.com/ccontavalli/enkit/lib/config/revision"
)

// Store is an in-memory config.Store that avoids serialization costs.
type Store struct {
	mu        sync.RWMutex
	items     map[string]storeEntry
	revisions *revision.Generator
}

type storeEntry struct {
	value    interface{}
	revision revision.Revision
}

// NewStore returns an in-memory Store.
func NewStore(mods ...Modifier) (*Store, error) {
	opts, err := applyOptions(mods...)
	if err != nil {
		return nil, err
	}
	return newStore(opts), nil
}

func newStore(opts options) *Store {
	return &Store{items: make(map[string]storeEntry), revisions: opts.revisions}
}

// List returns descriptors in sorted order, honoring list modifiers.
func (s *Store) List(mods ...config.ListModifier) ([]config.Descriptor, error) {
	opts := &config.ListOptions{}
	if err := config.ListModifiers(mods).Apply(opts); err != nil {
		return nil, err
	}

	s.mu.RLock()
	keys := make([]string, 0, len(s.items))
	for key := range s.items {
		keys = append(keys, key)
	}
	s.mu.RUnlock()

	descs := config.SortedDescriptorsFromKeys(keys)

	return opts.Finalize(s, descs, 0)
}

// Marshal stores a reference to value under descriptor.
func (s *Store) Marshal(desc config.Descriptor, value interface{}) (config.Descriptor, error) {
	if desc == nil {
		return nil, fmt.Errorf("API Usage Error - Store.Marshal must be passed a non-nil descriptor")
	}

	observed, hasObservation := desc.(*revision.Descriptor)
	key := desc.Key()
	atomicDesc, atomic := desc.(config.AtomicDescriptor)
	if atomic && s.revisions == nil {
		return nil, config.ErrAtomicUnsupported
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.revisions == nil {
		s.items[key] = storeEntry{value: value}
		return desc, nil
	}
	current, found := s.items[key]
	if hasObservation {
		if !found {
			return nil, config.ErrConflict
		}
		if !current.revision.Equal(observed.Revision()) {
			return nil, conflict(key, current.revision)
		}
	} else if atomic {
		if found {
			return nil, conflict(key, current.revision)
		}
	}
	var next revision.Revision
	if found {
		next = current.revision.Next()
	} else {
		next = s.revisions.New()
	}
	s.items[key] = storeEntry{value: value, revision: next}
	base := desc
	if atomic {
		base = atomicDesc.Unwrap()
	}
	return revision.NewDescriptor(base, next), nil
}

// Unmarshal assigns the stored value into target. Reference-bearing fields
// remain shared with the stored object.
func (s *Store) Unmarshal(desc config.Descriptor, target interface{}) (config.Descriptor, error) {
	if desc == nil {
		return nil, fmt.Errorf("API Usage Error - Store.Unmarshal must be passed a non-nil descriptor")
	}
	key := desc.Key()
	atomic := config.IsAtomic(desc)
	if atomic && s.revisions == nil {
		return nil, config.ErrAtomicUnsupported
	}

	s.mu.RLock()
	entry, ok := s.items[key]
	s.mu.RUnlock()
	if !ok {
		return nil, os.ErrNotExist
	}
	value := entry.value
	result := config.Descriptor(config.Key(key))
	if atomic {
		result = revision.NewDescriptor(config.Key(key), entry.revision)
	}

	targetValue := reflect.ValueOf(target)
	if targetValue.Kind() != reflect.Ptr || targetValue.IsNil() {
		return nil, fmt.Errorf("target must be a non-nil pointer")
	}
	storedValue := reflect.ValueOf(value)
	targetType := targetValue.Elem().Type()

	if storedValue.Kind() == reflect.Ptr && storedValue.Type().Elem().AssignableTo(targetType) {
		targetValue.Elem().Set(storedValue.Elem())
		return result, nil
	}
	if storedValue.Type().AssignableTo(targetType) {
		targetValue.Elem().Set(storedValue)
		return result, nil
	}
	return nil, fmt.Errorf("stored value type %s is not assignable to %s", storedValue.Type(), targetType)
}

// Delete removes the stored value.
func (s *Store) Delete(desc config.Descriptor) error {
	if desc == nil {
		return fmt.Errorf("API Usage Error - Store.Delete must be passed a non-nil descriptor")
	}
	observed, hasObservation := desc.(*revision.Descriptor)
	key := desc.Key()
	atomic := config.IsAtomic(desc)
	if atomic && s.revisions == nil {
		return config.ErrAtomicUnsupported
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if hasObservation {
		current, found := s.items[key]
		if !found {
			return config.ErrConflict
		}
		if !current.revision.Equal(observed.Revision()) {
			return conflict(key, current.revision)
		}
	} else if atomic {
		return config.ErrInvalidAtomicDescriptor
	}
	if _, ok := s.items[key]; !ok {
		return os.ErrNotExist
	}
	delete(s.items, key)
	return nil
}

func (s *Store) Close() error {
	return nil
}
