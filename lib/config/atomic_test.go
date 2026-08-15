package config_test

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/ccontavalli/enkit/lib/config"
	"github.com/ccontavalli/enkit/lib/config/bbolt"
	"github.com/ccontavalli/enkit/lib/config/directory"
	"github.com/ccontavalli/enkit/lib/config/marshal"
	"github.com/ccontavalli/enkit/lib/config/memory"
	"github.com/ccontavalli/enkit/lib/config/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type atomicConfig struct {
	Value string `json:"value" toml:"value"`
}

type testAtomicObservation struct {
	config.AtomicDescriptorBase
	revision uint64
}

type testLayeredAtomicObservation struct {
	config.AtomicDescriptorBase
	key string
}

func (d *testLayeredAtomicObservation) Key() string { return d.key }

type testLogicalDescriptor struct{ key string }

func (d *testLogicalDescriptor) Key() string { return d.key }

func atomicStoreFactories() []storeFactory {
	return atomicStoreFactoriesWithSupport(true)
}

func atomicStoreFactoriesWithSupport(enabled bool) []storeFactory {
	return []storeFactory{
		{
			name: "memory-store",
			open: func(t *testing.T) (config.Store, func()) {
				return memoryStore(t, memory.WithAtomic(enabled)), func() {}
			},
		},
		{
			name: "memory-loader",
			open: func(t *testing.T) (config.Store, func()) {
				return config.OpenSimple(memoryLoader(t, memory.WithAtomic(enabled)), marshal.Json), func() {}
			},
		},
		{
			name: "directory",
			open: func(t *testing.T) (config.Store, func()) {
				workspace := directory.New(t.TempDir(), directory.WithAtomic(enabled))
				loader, err := workspace.Open("app")
				if err != nil {
					t.Fatal(err)
				}
				return config.OpenSimple(loader, marshal.Json), func() {}
			},
		},
		{
			name: "bbolt",
			open: func(t *testing.T) (config.Store, func()) {
				workspace, err := bbolt.New(
					bbolt.WithPath(filepath.Join(t.TempDir(), "atomic.bbolt")),
					bbolt.WithAtomic(enabled),
					bbolt.WithRng(configTestRng()),
				)
				if err != nil {
					t.Fatal(err)
				}
				loader, err := workspace.Open("app")
				if err != nil {
					t.Fatal(err)
				}
				return config.OpenSimple(loader, marshal.Json), func() { _ = workspace.Close() }
			},
		},
		{
			name: "sqlite",
			open: func(t *testing.T) (config.Store, func()) {
				workspace, err := sqlite.New(
					sqlite.WithPath(filepath.Join(t.TempDir(), "atomic.db")),
					sqlite.WithAtomic(enabled),
					sqlite.WithRng(configTestRng()),
				)
				if err != nil {
					t.Fatal(err)
				}
				loader, err := workspace.Open("app")
				if err != nil {
					t.Fatal(err)
				}
				return config.OpenSimple(loader, marshal.Json), func() { _ = workspace.Close() }
			},
		},
	}
}

func TestAtomicStoreConformance(t *testing.T) {

	for _, factory := range atomicStoreFactories() {
		factory := factory

		t.Run(factory.name, func(t *testing.T) {
			store, cleanup := factory.open(t)
			defer cleanup()
			defer store.Close()

			written, err := store.Marshal(config.Key("item"), atomicConfig{Value: "initial"})
			assert.NoError(t, err)
			assert.Equal(t, "item", written.Key())
			assert.True(t, config.IsAtomic(written))
			written, err = store.Marshal(written, atomicConfig{Value: "updated from write descriptor"})
			assert.NoError(t, err)
			assert.True(t, config.IsAtomic(written))
			var firstValue, secondValue atomicConfig
			first, err := store.Unmarshal(config.Atomic(config.Key("item")), &firstValue)
			assert.NoError(t, err)
			second, err := store.Unmarshal(config.Atomic(config.Key("item")), &secondValue)
			assert.NoError(t, err)
			_, firstAtomic := first.(config.AtomicDescriptor)
			assert.True(t, firstAtomic)

			next, err := store.Marshal(first, atomicConfig{Value: "first"})
			assert.NoError(t, err)
			assert.True(t, config.IsAtomic(next))
			assert.Equal(t, "item", next.Key())
			failed, err := store.Marshal(second, atomicConfig{Value: "stale"})
			assert.ErrorIs(t, err, config.ErrConflict)
			assert.Nil(t, failed)

			var currentValue atomicConfig
			current, err := store.Unmarshal(config.Atomic(config.Key("item")), &currentValue)
			assert.NoError(t, err)
			assert.Equal(t, "first", currentValue.Value)
			_, err = store.Marshal(config.Key("item"), atomicConfig{Value: "ordinary"})
			assert.NoError(t, err)
			failed, err = store.Marshal(current, atomicConfig{Value: "stale"})
			assert.ErrorIs(t, err, config.ErrConflict)
			assert.Nil(t, failed)

			beforeDelete, err := store.Unmarshal(config.Atomic(config.Key("item")), &currentValue)
			assert.NoError(t, err)
			assert.NoError(t, store.Delete(beforeDelete))
			assert.ErrorIs(t, store.Delete(beforeDelete), config.ErrConflict)
			failed, err = store.Marshal(beforeDelete, atomicConfig{Value: "stale"})
			assert.ErrorIs(t, err, config.ErrConflict)
			assert.Nil(t, failed)

			recreated, err := store.Marshal(config.Atomic(config.Key("item")), atomicConfig{Value: "recreated"})
			assert.NoError(t, err)
			assert.True(t, config.IsAtomic(recreated))
			failed, err = store.Marshal(config.Atomic(config.Key("item")), atomicConfig{Value: "duplicate"})
			assert.ErrorIs(t, err, config.ErrConflict)
			assert.Nil(t, failed)
			failed, err = store.Marshal(beforeDelete, atomicConfig{Value: "aba"})
			assert.ErrorIs(t, err, config.ErrConflict)
			assert.Nil(t, failed)
			assert.ErrorIs(t, store.Delete(config.Atomic(config.Key("item"))), config.ErrInvalidAtomicDescriptor)
		})
	}
}

func TestConflictError(t *testing.T) {
	assert.ErrorIs(t, config.ErrConflict, config.ErrConflict)
	var plain *config.ConflictError
	require.ErrorAs(t, config.ErrConflict, &plain)
	assert.Nil(t, plain.Current)

	current := config.Atomic(config.Key("item"))
	err := &config.ConflictError{Current: current}
	assert.ErrorIs(t, err, config.ErrConflict)
	var conflict *config.ConflictError
	require.ErrorAs(t, err, &conflict)
	assert.Same(t, current, conflict.Current)
}

func TestConflictCurrentDescriptorConformance(t *testing.T) {

	for _, factory := range atomicStoreFactories() {
		factory := factory

		t.Run(factory.name, func(t *testing.T) {
			store, cleanup := factory.open(t)
			defer cleanup()
			defer store.Close()

			_, err := store.Marshal(config.Key("item"), atomicConfig{Value: "initial"})
			require.NoError(t, err)
			var value atomicConfig
			stale, err := store.Unmarshal(config.Atomic(config.Key("item")), &value)
			require.NoError(t, err)
			_, err = store.Marshal(config.Key("item"), atomicConfig{Value: "newer"})
			require.NoError(t, err)

			failed, err := store.Marshal(stale, atomicConfig{Value: "stale"})
			require.ErrorIs(t, err, config.ErrConflict)
			assert.Nil(t, failed)
			var conflict *config.ConflictError
			require.ErrorAs(t, err, &conflict)
			if factory.name == "sqlite" {
				assert.Nil(t, conflict.Current)
				return
			}
			require.NotNil(t, conflict.Current)
			assert.Equal(t, "item", conflict.Current.Key())
			assert.True(t, config.IsAtomic(conflict.Current))
			_, err = store.Marshal(conflict.Current, atomicConfig{Value: "retried"})
			require.NoError(t, err)

			var retried atomicConfig
			_, err = store.Unmarshal(config.Key("item"), &retried)
			require.NoError(t, err)
			assert.Equal(t, "retried", retried.Value)

			err = store.Delete(conflict.Current)
			require.ErrorIs(t, err, config.ErrConflict)
			var deleteConflict *config.ConflictError
			require.ErrorAs(t, err, &deleteConflict)
			require.NotNil(t, deleteConflict.Current)
			assert.Equal(t, "item", deleteConflict.Current.Key())
			require.NoError(t, store.Delete(deleteConflict.Current))
		})
	}
}

func TestScalarStoreErrorsReturnNilDescriptor(t *testing.T) {
	for _, factory := range atomicStoreFactories() {
		factory := factory
		t.Run(factory.name, func(t *testing.T) {
			store, cleanup := factory.open(t)
			defer cleanup()
			defer store.Close()

			var value atomicConfig
			desc, err := store.Unmarshal(config.Key("missing"), &value)
			require.Error(t, err)
			assert.Nil(t, desc)
		})
	}
}

func TestListUnmarshalDescriptorConformance(t *testing.T) {

	for _, enabled := range []bool{true, false} {

		for _, factory := range atomicStoreFactoriesWithSupport(enabled) {
			name := fmt.Sprintf("%s/atomic=%t", factory.name, enabled)

			t.Run(name, func(t *testing.T) {
				store, cleanup := factory.open(t)
				defer cleanup()
				defer store.Close()

				_, err := store.Marshal(config.Key("item"), atomicConfig{Value: "initial"})
				require.NoError(t, err)
				var listed config.Descriptor
				var target atomicConfig
				result, err := store.List(config.Unmarshal(&target, func(desc config.Descriptor, value *atomicConfig) error {
					listed = desc
					assert.Equal(t, "initial", value.Value)
					return nil
				}))
				require.NoError(t, err)
				assert.Empty(t, result)
				require.NotNil(t, listed)
				_, atomic := listed.(config.AtomicDescriptor)
				assert.Equal(t, enabled, atomic)

				_, err = store.Marshal(config.Key("item"), atomicConfig{Value: "changed"})
				require.NoError(t, err)
				failed, err := store.Marshal(listed, atomicConfig{Value: "listed"})
				if enabled {
					assert.ErrorIs(t, err, config.ErrConflict)
					assert.Nil(t, failed)
				} else {
					assert.NoError(t, err)
				}
			})
		}
	}
}

func TestListDataDescriptorConformance(t *testing.T) {

	for _, enabled := range []bool{true, false} {

		for _, factory := range atomicStoreFactoriesWithSupport(enabled) {
			if factory.name == "memory-store" {
				continue
			}
			name := fmt.Sprintf("%s/atomic=%t", factory.name, enabled)

			t.Run(name, func(t *testing.T) {
				store, cleanup := factory.open(t)
				defer cleanup()
				defer store.Close()

				_, err := store.Marshal(config.Key("item"), atomicConfig{Value: "initial"})
				require.NoError(t, err)
				var listed config.Descriptor
				result, err := store.List(config.WithData(func(desc config.Descriptor, data []byte) error {
					listed = desc
					assert.Contains(t, string(data), "initial")
					return nil
				}))
				require.NoError(t, err)
				assert.Empty(t, result)
				require.NotNil(t, listed)
				_, atomic := listed.(config.AtomicDescriptor)
				assert.Equal(t, enabled, atomic)
			})
		}
	}
}

func TestListKeyDescriptorsRemainPlain(t *testing.T) {

	for _, factory := range atomicStoreFactories() {

		t.Run(factory.name, func(t *testing.T) {
			store, cleanup := factory.open(t)
			defer cleanup()
			defer store.Close()

			_, err := store.Marshal(config.Key("item"), atomicConfig{Value: "initial"})
			require.NoError(t, err)
			var listed config.Descriptor
			result, err := store.List(config.WithKey(func(desc config.Descriptor, _ []byte) error {
				listed = desc
				return nil
			}))
			require.NoError(t, err)
			assert.Empty(t, result)
			require.NotNil(t, listed)
			_, atomic := listed.(config.AtomicDescriptor)
			assert.False(t, atomic)
		})
	}
}

func TestMultiListDataPreservesAtomicDescriptor(t *testing.T) {
	store := config.OpenMulti(memoryLoader(t), marshal.Json, marshal.Toml)
	defer store.Close()

	_, err := store.Marshal(config.Key("item"), atomicConfig{Value: "initial"})
	require.NoError(t, err)

	var listed config.Descriptor
	result, err := store.List(config.WithData(func(desc config.Descriptor, data []byte) error {
		listed = desc
		assert.Contains(t, string(data), "initial")
		return nil
	}))
	require.NoError(t, err)
	assert.Empty(t, result)
	require.NotNil(t, listed)
	_, atomic := listed.(config.AtomicDescriptor)
	assert.True(t, atomic)

	_, err = store.Marshal(config.Key("item"), atomicConfig{Value: "changed"})
	require.NoError(t, err)

	failed, err := store.Marshal(listed, atomicConfig{Value: "stale"})
	assert.ErrorIs(t, err, config.ErrConflict)
	assert.Nil(t, failed)
}

func TestAtomicDisabled(t *testing.T) {
	store := memoryStore(t, memory.WithAtomic(false))

	written, err := store.Marshal(config.Key("item"), atomicConfig{Value: "plain"})
	assert.NoError(t, err)
	assert.False(t, config.IsAtomic(written))
	var value atomicConfig
	_, err = store.Unmarshal(config.Atomic(config.Key("item")), &value)
	assert.ErrorIs(t, err, config.ErrAtomicUnsupported)

	failed, err := store.Marshal(config.Atomic(config.Key("new")), atomicConfig{})
	assert.ErrorIs(t, err, config.ErrAtomicUnsupported)
	assert.Nil(t, failed)
}

func TestNonAtomicWriteReturnsInputDescriptor(t *testing.T) {
	for _, factory := range atomicStoreFactoriesWithSupport(false) {
		factory := factory
		t.Run(factory.name, func(t *testing.T) {
			store, cleanup := factory.open(t)
			defer cleanup()
			defer store.Close()

			desc := &testLogicalDescriptor{key: "item"}
			written, err := store.Marshal(desc, atomicConfig{Value: "value"})
			require.NoError(t, err)
			assert.Same(t, desc, written)
		})
	}
}

func TestAtomicIsIdempotent(t *testing.T) {
	first := config.Atomic(config.Key("item"))
	assert.Same(t, first, config.Atomic(first))
}

func TestForwardAtomic(t *testing.T) {
	plain := config.Descriptor(config.Key("item"))
	assert.False(t, config.IsAtomic(plain))

	request := config.Atomic(plain)
	assert.True(t, config.IsAtomic(request))
	assert.Equal(t, plain.Key(), request.Key())
	assert.Equal(t, plain, request.Unwrap())

	target := config.Key("target")
	assert.Equal(t, target, config.ForwardAtomic(plain, target))
	propagated := config.ForwardAtomic(request, target)
	assert.True(t, config.IsAtomic(propagated))
	assert.Equal(t, target, propagated.(config.AtomicDescriptor).Unwrap())

	underlying := &testAtomicObservation{
		AtomicDescriptorBase: config.AtomicDescriptorBase{Descriptor: config.Key("physical")},
		revision:             42,
	}
	inner := &testLayeredAtomicObservation{
		AtomicDescriptorBase: config.AtomicDescriptorBase{Descriptor: underlying},
		key:                  "encoded",
	}
	outer := &testLayeredAtomicObservation{
		AtomicDescriptorBase: config.AtomicDescriptorBase{Descriptor: inner},
		key:                  "logical",
	}
	assert.Same(t, inner, outer.Unwrap())
	assert.Same(t, underlying, inner.Unwrap())
	assert.Equal(t, "logical", outer.Key())
	assert.Same(t, inner, config.ForwardAtomic(outer, target))
	assert.Same(t, underlying, config.ForwardAtomic(inner, target))
}

func TestMultiFormatAtomicDescriptorPreservesExactFormat(t *testing.T) {
	loader := memoryLoader(t)
	store := config.OpenMulti(loader, marshal.Json, marshal.Toml)

	written, err := store.Marshal(config.FormatKey("item", marshal.Toml), atomicConfig{Value: "toml"})
	assert.NoError(t, err)
	assert.Equal(t, "item", written.Key())
	assert.True(t, config.IsAtomic(written))
	written, err = store.Marshal(written, atomicConfig{Value: "toml again"})
	assert.NoError(t, err)

	var value atomicConfig
	desc, err := store.Unmarshal(config.Atomic(config.Key("item")), &value)
	assert.NoError(t, err)
	assert.Equal(t, "toml again", value.Value)

	next, err := store.Marshal(desc, atomicConfig{Value: "updated"})
	assert.NoError(t, err)
	assert.True(t, config.IsAtomic(next))
	assert.Equal(t, "item", next.Key())

	_, data, err := loader.Read(config.Key("item.toml"))
	assert.NoError(t, err)
	assert.Contains(t, string(data), "updated")
	_, _, err = loader.Read(config.Key("item.json"))
	assert.True(t, errors.Is(err, os.ErrNotExist))
}

func TestMultiFormatAtomicCreateChecksEveryFormat(t *testing.T) {
	loader := memoryLoader(t)
	store := config.OpenMulti(loader, marshal.Json, marshal.Toml)

	_, err := store.Marshal(config.FormatKey("item", marshal.Toml), atomicConfig{Value: "toml"})
	require.NoError(t, err)
	failed, err := store.Marshal(config.Atomic(config.Key("item")), atomicConfig{Value: "json"})
	assert.ErrorIs(t, err, config.ErrConflict)
	assert.Nil(t, failed)
	var conflict *config.ConflictError
	require.ErrorAs(t, err, &conflict)
	require.NotNil(t, conflict.Current)
	assert.Equal(t, "item", conflict.Current.Key())

	_, err = store.Marshal(conflict.Current, atomicConfig{Value: "updated"})
	require.NoError(t, err)
	_, _, err = loader.Read(config.Key("item.json"))
	assert.ErrorIs(t, err, os.ErrNotExist)
	_, data, err := loader.Read(config.Key("item.toml"))
	require.NoError(t, err)
	assert.Contains(t, string(data), "updated")
	keys, err := loader.List()
	require.NoError(t, err)
	assert.Equal(t, []string{"item.toml"}, keys)
}

func TestDirectoryAtomicDescriptorConflictsAcrossWorkspaceInstances(t *testing.T) {
	root := t.TempDir()
	firstWorkspace := directory.New(root)
	secondWorkspace := directory.New(root)
	firstLoader, err := firstWorkspace.Open("app")
	assert.NoError(t, err)
	secondLoader, err := secondWorkspace.Open("app")
	assert.NoError(t, err)
	first := config.OpenSimple(firstLoader, marshal.Json)
	second := config.OpenSimple(secondLoader, marshal.Json)
	defer first.Close()
	defer second.Close()

	_, err = first.Marshal(config.Key("item"), atomicConfig{Value: "initial"})
	assert.NoError(t, err)
	var value atomicConfig
	observed, err := first.Unmarshal(config.Atomic(config.Key("item")), &value)
	assert.NoError(t, err)

	_, err = second.Marshal(config.Key("item"), atomicConfig{Value: "other"})
	assert.NoError(t, err)

	failed, err := first.Marshal(observed, atomicConfig{Value: "stale"})
	assert.ErrorIs(t, err, config.ErrConflict)
	assert.Nil(t, failed)
}

func TestSQLiteAtomicDescriptorConflictsAcrossConnections(t *testing.T) {
	path := filepath.Join(t.TempDir(), "shared.db")
	firstWorkspace, err := sqlite.New(sqlite.WithPath(path), sqlite.WithRng(configTestRng()))
	assert.NoError(t, err)
	defer firstWorkspace.Close()
	secondWorkspace, err := sqlite.New(sqlite.WithPath(path), sqlite.WithRng(configTestRng()))
	assert.NoError(t, err)
	defer secondWorkspace.Close()
	firstLoader, err := firstWorkspace.Open("app")
	assert.NoError(t, err)
	secondLoader, err := secondWorkspace.Open("app")
	assert.NoError(t, err)
	first := config.OpenSimple(firstLoader, marshal.Json)
	second := config.OpenSimple(secondLoader, marshal.Json)
	defer first.Close()
	defer second.Close()

	_, err = first.Marshal(config.Key("item"), atomicConfig{Value: "initial"})
	assert.NoError(t, err)
	var value atomicConfig
	observed, err := first.Unmarshal(config.Atomic(config.Key("item")), &value)
	assert.NoError(t, err)

	_, err = second.Marshal(config.Key("item"), atomicConfig{Value: "other"})
	assert.NoError(t, err)

	failed, err := first.Marshal(observed, atomicConfig{Value: "stale"})
	assert.ErrorIs(t, err, config.ErrConflict)
	assert.Nil(t, failed)
}
