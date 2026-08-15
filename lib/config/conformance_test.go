package config_test

import (
	"errors"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"sort"
	"testing"

	"github.com/ccontavalli/enkit/lib/config"
	"github.com/ccontavalli/enkit/lib/config/bbolt"
	"github.com/ccontavalli/enkit/lib/config/directory"
	"github.com/ccontavalli/enkit/lib/config/marshal"
	"github.com/ccontavalli/enkit/lib/config/sqlite"
	"github.com/stretchr/testify/assert"
)

type conformanceConfig struct {
	Value string `json:"value"`
}

type storeFactory struct {
	name string
	open func(t *testing.T) (config.Store, func())
}

type scopeValidationWorkspace struct {
	name    string
	open    func(string, ...string) error
	explore func(string, ...string) error
}

type explorerFactory struct {
	name string
	open func(*testing.T) (config.Explorer, func())
}

func TestWorkspaceScopeValidation(t *testing.T) {
	directoryWorkspace := directory.New(t.TempDir())
	memoryStoreWorkspace := memoryRaw(t)
	memoryLoaderWorkspace := memoryMarshal(t)
	boltWorkspace, err := bbolt.New(bbolt.WithPath(filepath.Join(t.TempDir(), "config.bbolt")), bbolt.WithRng(configTestRng()))
	assert.NoError(t, err)
	defer boltWorkspace.Close()
	sqliteWorkspace, err := sqlite.New(sqlite.WithPath(filepath.Join(t.TempDir(), "config.db")), sqlite.WithRng(configTestRng()))
	assert.NoError(t, err)
	defer sqliteWorkspace.Close()

	storeWorkspace := func(name string, workspace config.StoreWorkspace) scopeValidationWorkspace {
		return scopeValidationWorkspace{
			name: name,
			open: func(app string, namespace ...string) error {
				store, err := workspace.Open(app, namespace...)
				if store != nil {
					_ = store.Close()
				}
				return err
			},
			explore: func(app string, namespace ...string) error {
				explorer, err := workspace.Explore(app, namespace...)
				if explorer != nil {
					_ = explorer.Close()
				}
				return err
			},
		}
	}
	loaderWorkspace := func(name string, workspace config.LoaderWorkspace) scopeValidationWorkspace {
		return scopeValidationWorkspace{
			name: name,
			open: func(app string, namespace ...string) error {
				loader, err := workspace.Open(app, namespace...)
				if loader != nil {
					_ = loader.Close()
				}
				return err
			},
			explore: func(app string, namespace ...string) error {
				explorer, err := workspace.Explore(app, namespace...)
				if explorer != nil {
					_ = explorer.Close()
				}
				return err
			},
		}
	}

	workspaces := []scopeValidationWorkspace{
		loaderWorkspace("directory", directoryWorkspace),
		storeWorkspace("memory-store", memoryStoreWorkspace),
		loaderWorkspace("memory-loader", memoryLoaderWorkspace),
		loaderWorkspace("bbolt", boltWorkspace),
		loaderWorkspace("sqlite", sqliteWorkspace),
	}
	for _, workspace := range workspaces {
		workspace := workspace
		t.Run(workspace.name, func(t *testing.T) {
			assert.EqualError(t, workspace.open(""), "workspace app name cannot be empty")
			assert.EqualError(t, workspace.open("app", "namespace", ""), "workspace namespace component 1 cannot be empty")
			assert.EqualError(t, workspace.explore(""), "workspace app name cannot be empty")
			assert.EqualError(t, workspace.explore("app", "namespace", ""), "workspace namespace component 1 cannot be empty")
		})
	}
}

func TestExplorerWithKeyConformance(t *testing.T) {
	factories := []explorerFactory{
		{
			name: "directory",
			open: func(t *testing.T) (config.Explorer, func()) {
				return openLoaderExplorer(t, directory.New(t.TempDir()))
			},
		},
		{
			name: "memory-loader",
			open: func(t *testing.T) (config.Explorer, func()) {
				return openLoaderExplorer(t, memoryMarshal(t))
			},
		},
		{
			name: "memory-store",
			open: func(t *testing.T) (config.Explorer, func()) {
				return openStoreExplorer(t, memoryRaw(t))
			},
		},
		{
			name: "bbolt",
			open: func(t *testing.T) (config.Explorer, func()) {
				workspace, err := bbolt.New(bbolt.WithPath(filepath.Join(t.TempDir(), "config.bbolt")), bbolt.WithRng(configTestRng()))
				if err != nil {
					t.Fatalf("open bbolt: %v", err)
				}
				return openLoaderExplorer(t, workspace)
			},
		},
		{
			name: "sqlite",
			open: func(t *testing.T) (config.Explorer, func()) {
				workspace, err := sqlite.New(sqlite.WithPath(filepath.Join(t.TempDir(), "config.db")), sqlite.WithRng(configTestRng()))
				if err != nil {
					t.Fatalf("open sqlite: %v", err)
				}
				return openLoaderExplorer(t, workspace)
			},
		},
	}

	for _, factory := range factories {
		t.Run(factory.name, func(t *testing.T) {
			explorer, cleanup := factory.open(t)
			defer cleanup()
			defer explorer.Close()

			var seen []string
			descs, err := explorer.List(
				config.WithStartFrom(config.Key("beta")),
				config.WithLimit(1),
				config.WithKey(func(desc config.Descriptor, _ []byte) error {
					seen = append(seen, desc.Key())
					return nil
				}),
			)
			assert.NoError(t, err)
			assert.Empty(t, descs)
			assert.Equal(t, []string{"beta"}, seen)
		})
	}
}

func openLoaderExplorer(t *testing.T, workspace config.LoaderWorkspace) (config.Explorer, func()) {
	t.Helper()

	for _, child := range []string{"alpha", "beta", "gamma"} {
		loader, err := workspace.Open("app", child)
		if err != nil {
			t.Fatalf("open child %q: %v", child, err)
		}
		if _, err := loader.Write(config.Key("seed"), []byte(child)); err != nil {
			_ = loader.Close()
			t.Fatalf("seed child %q: %v", child, err)
		}
		if err := loader.Close(); err != nil {
			t.Fatalf("close child %q: %v", child, err)
		}
	}
	explorer, err := workspace.Explore("app")
	if err != nil {
		_ = workspace.Close()
		t.Fatalf("explore app: %v", err)
	}
	return explorer, func() { _ = workspace.Close() }
}

func openStoreExplorer(t *testing.T, workspace config.StoreWorkspace) (config.Explorer, func()) {
	t.Helper()

	for _, child := range []string{"alpha", "beta", "gamma"} {
		store, err := workspace.Open("app", child)
		if err != nil {
			t.Fatalf("open child %q: %v", child, err)
		}
		if _, err := store.Marshal(config.Key("seed"), conformanceConfig{Value: child}); err != nil {
			_ = store.Close()
			t.Fatalf("seed child %q: %v", child, err)
		}
		if err := store.Close(); err != nil {
			t.Fatalf("close child %q: %v", child, err)
		}
	}
	explorer, err := workspace.Explore("app")
	if err != nil {
		_ = workspace.Close()
		t.Fatalf("explore app: %v", err)
	}
	return explorer, func() { _ = workspace.Close() }
}

func TestStoreConformance(t *testing.T) {
	factories := []storeFactory{
		{
			name: "simple-json",
			open: func(t *testing.T) (config.Store, func()) {
				t.Helper()
				dir := t.TempDir()
				loader, err := directory.OpenDir(dir)
				if err != nil {
					t.Fatalf("open dir: %v", err)
				}
				return config.OpenSimple(loader, marshal.Json), func() {}
			},
		},
		{
			name: "multi-json",
			open: func(t *testing.T) (config.Store, func()) {
				t.Helper()
				dir := t.TempDir()
				loader, err := directory.OpenDir(dir)
				if err != nil {
					t.Fatalf("open dir: %v", err)
				}
				return config.OpenMulti(loader, marshal.Json), func() {}
			},
		},
		{
			name: "sqlite",
			open: func(t *testing.T) (config.Store, func()) {
				t.Helper()
				tmp, err := os.CreateTemp("", "config-conformance-sqlite-*.db")
				if err != nil {
					t.Fatalf("temp db: %v", err)
				}
				path := tmp.Name()
				if err := tmp.Close(); err != nil {
					_ = os.Remove(path)
					t.Fatalf("close db: %v", err)
				}
				db, err := sqlite.New(sqlite.WithPath(path), sqlite.WithRng(configTestRng()))
				if err != nil {
					_ = os.Remove(path)
					t.Fatalf("open sqlite: %v", err)
				}
				loader, err := db.Open("app", "ns")
				if err != nil {
					_ = db.Close()
					_ = os.Remove(path)
					t.Fatalf("open store: %v", err)
				}
				store := config.OpenSimple(loader, marshal.Json)
				cleanup := func() {
					_ = os.Remove(path)
				}
				return store, cleanup
			},
		},
		{
			name: "bbolt",
			open: func(t *testing.T) (config.Store, func()) {
				t.Helper()
				tmp, err := os.CreateTemp("", "config-conformance-bbolt-*.db")
				if err != nil {
					t.Fatalf("temp db: %v", err)
				}
				path := tmp.Name()
				if err := tmp.Close(); err != nil {
					_ = os.Remove(path)
					t.Fatalf("close db: %v", err)
				}
				db, err := bbolt.New(bbolt.WithPath(path), bbolt.WithRng(configTestRng()))
				if err != nil {
					_ = os.Remove(path)
					t.Fatalf("open bbolt: %v", err)
				}
				loader, err := db.Open("app", "ns")
				if err != nil {
					_ = db.Close()
					_ = os.Remove(path)
					t.Fatalf("open store: %v", err)
				}
				store := config.OpenSimple(loader, marshal.Json)
				cleanup := func() {
					_ = os.Remove(path)
				}
				return store, cleanup
			},
		},
		{
			name: "memory",
			open: func(t *testing.T) (config.Store, func()) {
				t.Helper()
				return memoryStore(t), func() {}
			},
		},
		{
			name: "memory-loader-json",
			open: func(t *testing.T) (config.Store, func()) {
				t.Helper()
				loader := memoryLoader(t)
				return config.OpenSimple(loader, marshal.Json), func() {}
			},
		},
	}

	for _, factory := range factories {
		factory := factory

		t.Run(factory.name, func(t *testing.T) {
			store, cleanup := factory.open(t)
			defer func() {
				assert.NoError(t, store.Close())
			}()
			defer cleanup()

			keys := make([]string, 1000)
			for i := range keys {
				keys[i] = fmt.Sprintf("k%04d", i)
			}
			seeded := make([]string, len(keys))
			copy(seeded, keys)
			rng := rand.New(rand.NewSource(1337))
			rng.Shuffle(len(seeded), func(i, j int) {
				seeded[i], seeded[j] = seeded[j], seeded[i]
			})
			for _, key := range seeded {
				_, err := store.Marshal(config.Key(key), conformanceConfig{Value: key})
				assert.NoError(t, err, "marshal %q", key)
			}

			descs, err := store.List()
			assert.NoError(t, err)
			got := make([]string, len(descs))
			for i, desc := range descs {
				got[i] = desc.Key()
			}
			want := append([]string(nil), keys...)
			sort.Strings(want)
			assert.Equal(t, want, got)

			var loaded conformanceConfig
			_, err = store.Unmarshal(config.Key(keys[0]), &loaded)
			assert.NoError(t, err)
			assert.Equal(t, keys[0], loaded.Value)

			assert.NoError(t, store.Delete(config.Key(keys[0])))
			_, err = store.Unmarshal(config.Key(keys[0]), &loaded)
			assert.True(t, err != nil && os.IsNotExist(err), "expected not exist, got %v", err)
			err = store.Delete(config.Key(keys[0]))
			assert.True(t, err != nil && os.IsNotExist(err), "expected not exist delete, got %v", err)
			remaining := want[1:]

			var seen []string
			target := &conformanceConfig{}
			list, err := store.List(config.Unmarshal(target, func(desc config.Descriptor, value *conformanceConfig) error {
				seen = append(seen, desc.Key()+"="+value.Value)
				return nil
			}))
			assert.NoError(t, err)
			assert.Len(t, list, 0)
			assert.Len(t, seen, len(remaining))

			assertOffsetLimit(t, store, remaining, 0, 0)
			assertOffsetLimit(t, store, remaining, 0, 10)
			assertOffsetLimit(t, store, remaining, len(remaining)-1, 1)
			assertOffsetLimit(t, store, remaining, len(remaining), 1)
			assertOffsetLimit(t, store, remaining, len(remaining)+10, 5)
			assertOffsetLimit(t, store, remaining, 10, 0)
			assertOffsetLimit(t, store, remaining, 10, 5)
			assertOffsetLimit(t, store, remaining, 10, len(remaining))

			assertStartFrom(t, store, remaining, remaining[100], 0, 0)
			assertStartFrom(t, store, remaining, remaining[100], 5, 10)
			assertStartFrom(t, store, remaining, remaining[len(remaining)-1], 0, 5)

			assertOffsetLimitUnmarshal(t, store, remaining, 0, 10)
			assertOffsetLimitUnmarshal(t, store, remaining, len(remaining)-5, 10)
			assertOffsetLimitUnmarshal(t, store, remaining, len(remaining), 5)
			assertOffsetLimitUnmarshal(t, store, remaining, len(remaining)+5, 5)

			assertStartFromUnmarshal(t, store, remaining, remaining[200], 3, 7)
			assertStartFromUnmarshal(t, store, remaining, remaining[len(remaining)-1], 0, 5)
			assertWithKey(t, store, remaining)
			assertStartFromWithKey(t, store, remaining, remaining[200], 3, 7)
			assertWithKeyError(t, store)
		})
	}
}

func assertOffsetLimit(t *testing.T, store config.Store, all []string, offset int, limit int) {
	t.Helper()
	descs, err := store.List(config.WithOffset(offset), config.WithLimit(limit))
	assert.NoError(t, err)
	got := make([]string, len(descs))
	for i, desc := range descs {
		got[i] = desc.Key()
	}
	want := sliceOffsetLimit(all, offset, limit)
	assert.Equal(t, want, got)
}

func assertStartFrom(t *testing.T, store config.Store, all []string, start string, offset int, limit int) {
	t.Helper()
	descs, err := store.List(config.WithStartFrom(config.Key(start)), config.WithOffset(offset), config.WithLimit(limit))
	assert.NoError(t, err)
	got := make([]string, len(descs))
	for i, desc := range descs {
		got[i] = desc.Key()
	}
	want := sliceOffsetLimit(sliceStartFrom(all, start), offset, limit)
	assert.Equal(t, want, got)
}

func assertOffsetLimitUnmarshal(t *testing.T, store config.Store, all []string, offset int, limit int) {
	t.Helper()
	var seen []string
	target := &conformanceConfig{}
	list, err := store.List(
		config.WithOffset(offset),
		config.WithLimit(limit),
		config.Unmarshal(target, func(desc config.Descriptor, value *conformanceConfig) error {
			seen = append(seen, desc.Key())
			return nil
		}),
	)
	assert.NoError(t, err)
	assert.Len(t, list, 0)
	want := sliceOffsetLimit(all, offset, limit)
	assert.Equal(t, want, append([]string{}, seen...))
}

func assertStartFromUnmarshal(t *testing.T, store config.Store, all []string, start string, offset int, limit int) {
	t.Helper()
	var seen []string
	target := &conformanceConfig{}
	list, err := store.List(
		config.WithStartFrom(config.Key(start)),
		config.WithOffset(offset),
		config.WithLimit(limit),
		config.Unmarshal(target, func(desc config.Descriptor, value *conformanceConfig) error {
			seen = append(seen, desc.Key())
			return nil
		}),
	)
	assert.NoError(t, err)
	assert.Len(t, list, 0)
	want := sliceOffsetLimit(sliceStartFrom(all, start), offset, limit)
	assert.Equal(t, want, append([]string{}, seen...))
}

func assertWithKey(t *testing.T, store config.Store, all []string) {
	t.Helper()
	var seen []string
	list, err := store.List(config.WithKey(func(desc config.Descriptor, _ []byte) error {
		seen = append(seen, desc.Key())
		return nil
	}))
	assert.NoError(t, err)
	assert.Empty(t, list)
	sort.Strings(seen)
	assert.Equal(t, all, seen)
}

func assertStartFromWithKey(t *testing.T, store config.Store, all []string, start string, offset int, limit int) {
	t.Helper()
	var seen []string
	list, err := store.List(
		config.WithStartFrom(config.Key(start)),
		config.WithOffset(offset),
		config.WithLimit(limit),
		config.WithKey(func(desc config.Descriptor, _ []byte) error {
			seen = append(seen, desc.Key())
			return nil
		}),
	)
	assert.NoError(t, err)
	assert.Empty(t, list)
	want := sliceOffsetLimit(sliceStartFrom(all, start), offset, limit)
	assert.Equal(t, want, seen)
}

func assertWithKeyError(t *testing.T, store config.Store) {
	t.Helper()
	sentinel := errors.New("stop listing")
	calls := 0
	_, err := store.List(config.WithKey(func(config.Descriptor, []byte) error {
		calls++
		return sentinel
	}))
	assert.ErrorIs(t, err, sentinel)
	assert.Equal(t, 1, calls)
}

func sliceOffsetLimit(all []string, offset int, limit int) []string {
	if offset < 0 {
		offset = 0
	}
	if offset > len(all) {
		offset = len(all)
	}
	end := len(all)
	if limit > 0 && offset+limit < end {
		end = offset + limit
	}
	return append([]string{}, all[offset:end]...)
}

func sliceStartFrom(all []string, start string) []string {
	index := sort.SearchStrings(all, start)
	return append([]string{}, all[index:]...)
}
