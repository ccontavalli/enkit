package config_test

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ccontavalli/enkit/lib/config"
	"github.com/ccontavalli/enkit/lib/config/bbolt"
	"github.com/ccontavalli/enkit/lib/config/directory"
	"github.com/ccontavalli/enkit/lib/config/marshal"
	"github.com/ccontavalli/enkit/lib/config/memory"
	"github.com/ccontavalli/enkit/lib/config/sqlite"
)

type benchConfig struct {
	Value string `json:"value"`
}

var benchRecordCounts = []int{1, 1000, 10000}
var benchParallelism = []int{1, 4}
var benchWriteValues = [...]benchConfig{{Value: "value-0"}, {Value: "value-1"}}

type backend struct {
	name string
	open func(tb testing.TB, atomic bool) (config.Store, func(), error)
}

type op struct {
	name string
	run  func(b *testing.B, backend backend, parallelism int, store config.Store, keys []string, miss func(int) string)
}

func BenchmarkConfigStore(b *testing.B) {
	recordCounts := benchIntsFromEnv(b, "ENKIT_CONFIG_BENCH_COUNTS", benchRecordCounts)
	parallelismValues := benchIntsFromEnv(b, "ENKIT_CONFIG_BENCH_PARALLELISM", benchParallelism)

	for _, atomicEnabled := range []bool{false, true} {
		b.Run(fmt.Sprintf("atomic-enabled=%t", atomicEnabled), func(b *testing.B) {
			for _, backend := range benchBackends() {
				b.Run(backend.name, func(b *testing.B) {
					for _, operation := range benchOps() {
						b.Run(operation.name, func(b *testing.B) {
							for _, count := range recordCounts {
								b.Run(fmt.Sprintf("n=%d", count), func(b *testing.B) {
									for _, parallelism := range parallelismValues {
										b.Run(fmt.Sprintf("p=%d", parallelism), func(b *testing.B) {
											store, cleanup, err := backend.open(b, atomicEnabled)
											if err != nil {
												b.Fatal(err)
											}
											defer cleanup()

											keys := benchKeys(count)
											populateStore(b, store, keys)

											b.ResetTimer()
											b.SetParallelism(parallelism)
											operation.run(b, backend, parallelism, store, keys, benchMissingKey)
										})
									}
								})
							}
						})
					}
				})
			}
		})
	}
}

func BenchmarkConfigAtomic(b *testing.B) {
	recordCounts := benchIntsFromEnv(b, "ENKIT_CONFIG_BENCH_COUNTS", benchRecordCounts)
	parallelismValues := benchIntsFromEnv(b, "ENKIT_CONFIG_BENCH_PARALLELISM", benchParallelism)
	for _, backend := range benchBackends() {
		b.Run(backend.name, func(b *testing.B) {
			for _, operation := range benchAtomicOps() {
				b.Run(operation.name, func(b *testing.B) {
					for _, count := range recordCounts {
						b.Run(fmt.Sprintf("n=%d", count), func(b *testing.B) {
							for _, parallelism := range parallelismValues {
								b.Run(fmt.Sprintf("p=%d", parallelism), func(b *testing.B) {
									store, cleanup, err := backend.open(b, true)
									if err != nil {
										b.Fatal(err)
									}
									defer cleanup()

									keys := benchKeys(count)
									populateStore(b, store, keys)

									b.ResetTimer()
									b.SetParallelism(parallelism)
									operation.run(b, backend, parallelism, store, keys, benchMissingKey)
								})
							}
						})
					}
				})
			}
		})
	}
}

func benchAtomicOps() []op {
	return []op{
		{
			name: "GetPlain",
			run:  benchGet(false),
		},
		{
			name: "GetAtomic",
			run:  benchGet(true),
		},
		{
			name: "UpdatePlain",
			run:  benchUpdate(false),
		},
		{
			name: "UpdateAtomic",
			run:  benchUpdate(true),
		},
	}
}

func benchGet(useAtomic bool) func(*testing.B, backend, int, config.Store, []string, func(int) string) {
	return func(b *testing.B, backend backend, parallelism int, store config.Store, keys []string, miss func(int) string) {
		var counter uint64
		b.RunParallel(func(pb *testing.PB) {
			var value benchConfig
			for pb.Next() {
				index := int(atomic.AddUint64(&counter, 1)-1) % len(keys)
				desc := config.Descriptor(config.Key(keys[index]))
				if useAtomic {
					desc = config.Atomic(desc)
				}
				if _, err := store.Unmarshal(desc, &value); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func benchUpdate(useAtomic bool) func(*testing.B, backend, int, config.Store, []string, func(int) string) {

	return func(b *testing.B, backend backend, parallelism int, store config.Store, keys []string, miss func(int) string) {
		var counter uint64
		b.RunParallel(func(pb *testing.PB) {
			var value benchConfig
			for pb.Next() {
				key := keys[int(atomic.AddUint64(&counter, 1)-1)%len(keys)]
				for {
					desc := config.Descriptor(config.Key(key))
					if useAtomic {
						desc = config.Atomic(desc)
					}
					observed, err := store.Unmarshal(desc, &value)
					if err != nil {
						b.Fatal(err)
					}
					if !useAtomic {
						observed = config.Key(key)
					}
					_, err = store.Marshal(observed, value)

					if err == nil {
						break
					}
					if !errors.Is(err, config.ErrConflict) {
						b.Fatal(err)
					}
				}
			}
		})
	}
}

func benchOps() []op {

	return []op{
		{
			name: "List",
			run: func(b *testing.B, backend backend, parallelism int, store config.Store, keys []string, miss func(int) string) {
				for i := 0; i < b.N; i++ {
					if _, err := store.List(); err != nil {
						b.Fatal(err)
					}
				}
			},
		},
		{
			name: "ListUnmarshal",
			run: func(b *testing.B, backend backend, parallelism int, store config.Store, keys []string, miss func(int) string) {
				target := &benchConfig{}
				for i := 0; i < b.N; i++ {
					list, err := store.List(config.Unmarshal(target, func(desc config.Descriptor, value *benchConfig) error {
						_ = desc
						_ = value
						return nil
					}))
					if err != nil {
						b.Fatal(err)
					}
					if len(list) != 0 {
						b.Fatalf("expected empty list with unmarshal, got %d", len(list))
					}
				}
			},
		},
		{
			name: "ListStartFrom",
			run: func(b *testing.B, backend backend, parallelism int, store config.Store, keys []string, miss func(int) string) {
				for i := 0; i < b.N; i++ {
					start := benchStartFromKey(keys, i)
					if _, err := store.List(config.WithStartFrom(config.Key(start))); err != nil {
						b.Fatal(err)
					}
				}
			},
		},
		{
			name: "ListStartFromUnmarshal",
			run: func(b *testing.B, backend backend, parallelism int, store config.Store, keys []string, miss func(int) string) {
				target := &benchConfig{}
				for i := 0; i < b.N; i++ {
					start := benchStartFromKey(keys, i)
					list, err := store.List(
						config.WithStartFrom(config.Key(start)),
						config.Unmarshal(target, func(desc config.Descriptor, value *benchConfig) error {
							_ = desc
							_ = value
							return nil
						}),
					)
					if err != nil {
						b.Fatal(err)
					}
					if len(list) != 0 {
						b.Fatalf("expected empty list with unmarshal, got %d", len(list))
					}
				}
			},
		},
		{
			name: "ListOffsetLimit",
			run: func(b *testing.B, backend backend, parallelism int, store config.Store, keys []string, miss func(int) string) {
				for i := 0; i < b.N; i++ {
					offset, limit := benchOffsetLimitAt(len(keys), i)
					if _, err := store.List(config.WithOffset(offset), config.WithLimit(limit)); err != nil {
						b.Fatal(err)
					}
				}
			},
		},
		{
			name: "ListOffsetLimitUnmarshal",
			run: func(b *testing.B, backend backend, parallelism int, store config.Store, keys []string, miss func(int) string) {
				target := &benchConfig{}
				for i := 0; i < b.N; i++ {
					offset, limit := benchOffsetLimitAt(len(keys), i)
					list, err := store.List(
						config.WithOffset(offset),
						config.WithLimit(limit),
						config.Unmarshal(target, func(desc config.Descriptor, value *benchConfig) error {
							_ = desc
							_ = value
							return nil
						}),
					)
					if err != nil {
						b.Fatal(err)
					}
					if len(list) != 0 {
						b.Fatalf("expected empty list with unmarshal, got %d", len(list))
					}
				}
			},
		},
		{
			name: "Get",
			run: func(b *testing.B, backend backend, parallelism int, store config.Store, keys []string, miss func(int) string) {
				var counter uint64
				b.RunParallel(func(pb *testing.PB) {
					var value benchConfig
					for pb.Next() {
						index := int(atomic.AddUint64(&counter, 1)-1) % len(keys)
						if _, err := store.Unmarshal(config.Key(keys[index]), &value); err != nil {
							b.Fatal(err)
						}
					}
				})
			},
		},
		{
			name: "Store",
			run: func(b *testing.B, backend backend, parallelism int, store config.Store, keys []string, miss func(int) string) {
				if strings.HasPrefix(backend.name, "sqlite") {
					for i := 0; i < b.N; i++ {
						index := i % len(keys)
						value := benchWriteValues[(i/len(keys))%len(benchWriteValues)]
						if _, err := store.Marshal(config.Key(keys[index]), value); err != nil {
							b.Fatal(err)
						}
					}
					return
				}

				var counter uint64
				b.RunParallel(func(pb *testing.PB) {
					for pb.Next() {
						sequence := atomic.AddUint64(&counter, 1) - 1
						index := int(sequence) % len(keys)
						value := benchWriteValues[(sequence/uint64(len(keys)))%uint64(len(benchWriteValues))]
						if err := storeMarshalWithRetry(backend.name, store, keys[index], value); err != nil {
							b.Fatal(err)
						}
					}
				})
			},
		},
		{
			name: "LookupMissing",
			run: func(b *testing.B, backend backend, parallelism int, store config.Store, keys []string, miss func(int) string) {
				var counter uint64
				b.RunParallel(func(pb *testing.PB) {
					var value benchConfig
					for pb.Next() {
						index := atomic.AddUint64(&counter, 1) - 1
						key := miss(int(index))
						if _, err := store.Unmarshal(config.Key(key), &value); err == nil || !os.IsNotExist(err) {
							b.Fatalf("expected not-exist error, got %v", err)
						}
					}
				})
			},
		},
	}
}

func benchBackends() []backend {
	backends := []backend{}
	backends = append(backends, benchMemoryBackends()...)
	backends = append(backends, benchDirectorySimpleBackends()...)
	backends = append(backends, benchDirectoryMultiBackends()...)
	backends = append(backends, benchSQLiteBackends()...)
	backends = append(backends, benchBboltBackends()...)
	return backends
}

func benchMemoryBackends() []backend {
	return []backend{
		{
			name: "memory-simple-json",
			open: func(tb testing.TB, atomic bool) (config.Store, func(), error) {
				tb.Helper()
				loader := memoryLoader(tb, memory.WithAtomic(atomic))
				store := config.OpenSimple(loader, marshal.Json)
				return store, func() {}, nil
			},
		},
		{
			name: "memory-store",
			open: func(tb testing.TB, atomic bool) (config.Store, func(), error) {
				tb.Helper()
				store := memoryStore(tb, memory.WithAtomic(atomic))
				return store, func() {}, nil
			},
		},
	}
}

func benchDirectorySimpleBackends() []backend {
	marshallers := []struct {
		name string
		m    marshal.FileMarshaller
	}{
		{"json", marshal.Json},
		{"toml", marshal.Toml},
		{"yaml", marshal.Yaml},
		{"gob", marshal.Gob},
	}
	backends := make([]backend, 0, len(marshallers))
	for _, m := range marshallers {
		m := m
		backends = append(backends, backend{
			name: "directory-simple-" + m.name,
			open: func(tb testing.TB, atomic bool) (config.Store, func(), error) {
				tb.Helper()
				dir, err := os.MkdirTemp("", "config-bench-dir")
				if err != nil {
					return nil, nil, err
				}

				workspace := directory.New(dir, directory.WithAtomic(atomic))
				loader, err := workspace.Open("app", "ns")
				if err != nil {
					_ = os.RemoveAll(dir)
					return nil, nil, err
				}

				store := config.OpenSimple(loader, m.m)
				cleanup := func() {
					_ = os.RemoveAll(dir)
				}
				return store, cleanup, nil
			},
		})
	}
	return backends
}

func benchDirectoryMultiBackends() []backend {
	marshallers := []struct {
		name string
		m    marshal.FileMarshaller
	}{
		{"json", marshal.Json},
		{"toml", marshal.Toml},
		{"yaml", marshal.Yaml},
		{"gob", marshal.Gob},
	}
	backends := make([]backend, 0, len(marshallers))
	for _, m := range marshallers {
		m := m
		backends = append(backends, backend{
			name: "directory-multi-" + m.name,
			open: func(tb testing.TB, atomic bool) (config.Store, func(), error) {
				tb.Helper()
				dir, err := os.MkdirTemp("", "config-bench-dir")
				if err != nil {
					return nil, nil, err
				}

				workspace := directory.New(dir, directory.WithAtomic(atomic))
				loader, err := workspace.Open("app", "ns")
				if err != nil {
					_ = os.RemoveAll(dir)
					return nil, nil, err
				}

				store := config.OpenMulti(loader, m.m)
				cleanup := func() {
					_ = os.RemoveAll(dir)
				}
				return store, cleanup, nil
			},
		})
	}
	return backends
}

func benchSQLiteBackends() []backend {
	return []backend{
		{
			name: "sqlite-store",
			open: func(tb testing.TB, atomic bool) (config.Store, func(), error) {
				tb.Helper()
				tmp, err := os.CreateTemp("", "config-bench-sqlite-*.db")
				if err != nil {
					return nil, nil, err
				}
				path := tmp.Name()
				if err := tmp.Close(); err != nil {
					_ = os.Remove(path)
					return nil, nil, err
				}

				db, err := sqlite.New(
					sqlite.WithPath(path),
					sqlite.WithAtomic(atomic),
					sqlite.WithRng(configTestRng()),
					sqlite.WithJournalMode("WAL"),
					sqlite.WithSynchronous("NORMAL"),
					sqlite.WithBusyTimeout(5000),
					sqlite.WithMaxOpenConns(8),
					sqlite.WithMaxIdleConns(8),
				)
				if err != nil {
					_ = os.Remove(path)
					return nil, nil, err
				}

				loader, err := db.Open("app", "ns")
				if err != nil {
					db.Close()
					_ = os.Remove(path)
					return nil, nil, err
				}
				store := config.OpenSimple(loader, marshal.Json)

				cleanup := func() {
					_ = db.Close()
					_ = os.Remove(path)
				}
				return store, cleanup, nil
			},
		},
	}
}

func benchBboltBackends() []backend {
	return []backend{
		{
			name: "bbolt",
			open: func(tb testing.TB, atomic bool) (config.Store, func(), error) {
				tb.Helper()
				tmp, err := os.CreateTemp("", "config-bench-bbolt-*.db")
				if err != nil {
					return nil, nil, err
				}
				path := tmp.Name()
				if err := tmp.Close(); err != nil {
					_ = os.Remove(path)
					return nil, nil, err
				}

				db, err := bbolt.New(bbolt.WithPath(path), bbolt.WithAtomic(atomic), bbolt.WithRng(configTestRng()))
				if err != nil {
					_ = os.Remove(path)
					return nil, nil, err
				}

				loader, err := db.Open("app", "ns")
				if err != nil {
					db.Close()
					_ = os.Remove(path)
					return nil, nil, err
				}
				store := config.OpenSimple(loader, marshal.Json)

				cleanup := func() {
					_ = db.Close()
					_ = os.Remove(path)
				}
				return store, cleanup, nil
			},
		},
	}
}

func populateStore(tb testing.TB, store config.Store, keys []string) {
	tb.Helper()

	for _, key := range keys {
		if _, err := store.Marshal(config.Key(key), benchConfig{Value: "value"}); err != nil {
			tb.Fatalf("populate %s: %v", key, err)
		}
	}
}

func benchKeys(count int) []string {
	keys := make([]string, count)
	for i := range keys {
		keys[i] = benchKey(i)
	}
	return keys
}

func benchKey(index int) string {
	return fmt.Sprintf("key-%d", index)
}

func benchMissingKey(index int) string {
	return fmt.Sprintf("missing-%d", index)
}

func benchStartFromKey(keys []string, seed int) string {
	if len(keys) == 0 {
		return ""
	}
	index := (seed * 101) % len(keys)
	return keys[index]
}

func benchOffsetLimitAt(count int, seed int) (int, int) {
	if count <= 0 {
		return 0, 0
	}
	offset := (seed * 9973) % count
	limitMax := count / 10
	if limitMax < 1 {
		limitMax = 1
	}
	limit := (seed*37)%limitMax + 1
	if offset+limit > count {
		limit = count - offset
	}
	return offset, limit
}

func storeMarshalWithRetry(backendName string, store config.Store, key string, value benchConfig) error {
	_, err := store.Marshal(config.Key(key), value)
	if err == nil || !strings.HasPrefix(backendName, "sqlite") {
		return err
	}
	if !isSQLiteBusy(err) {
		return err
	}

	for i := 0; i < 20; i++ {
		time.Sleep(5 * time.Millisecond)
		_, err = store.Marshal(config.Key(key), value)

		if err == nil {
			return nil
		}
		if !isSQLiteBusy(err) {
			return err
		}
	}
	return err
}

func isSQLiteBusy(err error) bool {
	if err == nil {
		return false
	}
	message := err.Error()
	return strings.Contains(message, "SQLITE_BUSY") || strings.Contains(message, "database is locked")
}

func benchIntsFromEnv(b *testing.B, name string, fallback []int) []int {
	b.Helper()
	raw := os.Getenv(name)
	if raw == "" {
		return fallback
	}

	fields := strings.Split(raw, ",")
	result := make([]int, 0, len(fields))
	for _, field := range fields {
		trimmed := strings.TrimSpace(field)
		if trimmed == "" {
			continue
		}
		value, err := strconv.Atoi(trimmed)
		if err != nil {
			b.Fatalf("invalid %s value %q: %v", name, trimmed, err)
		}
		result = append(result, value)
	}
	if len(result) == 0 {
		return fallback
	}
	return result
}
