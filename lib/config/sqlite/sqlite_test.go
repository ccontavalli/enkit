package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"testing"

	"github.com/ccontavalli/enkit/lib/config"
	"github.com/ccontavalli/enkit/lib/config/marshal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSQLiteStoreRoundTrip(t *testing.T) {
	tmp, err := os.CreateTemp("", "config-sqlite-*.db")
	assert.NoError(t, err)
	path := tmp.Name()
	assert.NoError(t, tmp.Close())
	defer os.Remove(path)

	db, err := New(WithPath(path))
	assert.NoError(t, err)
	defer db.Close()

	loader, err := db.Open("myapp", "testns")
	assert.NoError(t, err)
	store := config.OpenSimple(loader, marshal.Json)

	type TestConfig struct {
		Value string
	}

	err = store.Marshal(config.Key("config"), &TestConfig{Value: "hello"})
	assert.NoError(t, err)

	var loaded TestConfig
	_, err = store.Unmarshal(config.Key("config"), &loaded)
	assert.NoError(t, err)
	assert.Equal(t, "hello", loaded.Value)

	descs, err := store.List()
	assert.NoError(t, err)
	assert.True(t, descriptorListContains(descs, "config"))

	err = store.Delete(config.Key("config"))
	assert.NoError(t, err)

	_, err = store.Unmarshal(config.Key("config"), &loaded)
	assert.Error(t, err)
	assert.True(t, os.IsNotExist(err))
}

func TestSQLiteStoreJSON(t *testing.T) {
	tmp, err := os.CreateTemp("", "config-sqlite-json-*.db")
	assert.NoError(t, err)
	path := tmp.Name()
	assert.NoError(t, tmp.Close())
	defer os.Remove(path)

	db, err := New(WithPath(path))
	assert.NoError(t, err)
	defer db.Close()

	loader, err := db.Open("myapp", "json")
	assert.NoError(t, err)
	store := config.OpenSimple(loader, marshal.Json)

	type TestConfig struct {
		Value string `json:"value"`
	}

	err = store.Marshal(config.Key("config"), TestConfig{Value: "hello"})
	assert.NoError(t, err)

	loader2, err := newLoader(db.db, storeScope("myapp", "json"))
	assert.NoError(t, err)

	data, err := loader2.Read("config." + marshal.Json.Extension())
	assert.NoError(t, err)

	expected, err := json.Marshal(TestConfig{Value: "hello"})
	assert.NoError(t, err)
	assert.Equal(t, expected, data)

	err = loader2.Write("bad."+marshal.Json.Extension(), []byte("{"))
	assert.NoError(t, err)

	var loaded TestConfig
	_, err = store.Unmarshal(config.Key("bad"), &loaded)
	assert.Error(t, err)
}

func TestSQLiteLoaderCloseClosesPreparedStatements(t *testing.T) {
	tmp, err := os.CreateTemp("", "config-sqlite-close-*.db")
	assert.NoError(t, err)
	path := tmp.Name()
	assert.NoError(t, tmp.Close())
	defer os.Remove(path)

	db, err := New(WithPath(path))
	assert.NoError(t, err)
	defer db.Close()

	loader, err := db.Open("myapp", "close")
	assert.NoError(t, err)
	assert.NoError(t, loader.Write("config.json", []byte(`{"value":"hello"}`)))
	assert.NoError(t, loader.Close())

	_, err = loader.Read("config.json")
	assert.Error(t, err)
}

func TestConnectionPragmasApplyToNewConnections(t *testing.T) {
	tmp, err := os.CreateTemp("", "config-sqlite-busy-timeout-*.db")
	require.NoError(t, err)
	path := tmp.Name()
	require.NoError(t, tmp.Close())
	defer os.Remove(path)

	db, err := New(
		WithPath(path),
		WithJournalMode(""),
		WithBusyTimeout(12345),
		WithSynchronous("OFF"),
		WithCacheSize(-1234),
		WithMmapSize(1048576),
		WithTempStore("MEMORY"),
		WithMaxOpenConns(2),
		WithMaxIdleConns(2),
	)
	require.NoError(t, err)
	defer db.Close()

	ctx := context.Background()
	conn1, err := db.db.Conn(ctx)
	require.NoError(t, err)
	defer conn1.Close()
	conn2, err := db.db.Conn(ctx)
	require.NoError(t, err)
	defer conn2.Close()

	assertConnectionPragmas(t, ctx, conn1)
	assertConnectionPragmas(t, ctx, conn2)
}

func assertConnectionPragmas(t *testing.T, ctx context.Context, conn *sql.Conn) {
	t.Helper()
	assert.Equal(t, 12345, readIntPragma(t, ctx, conn, "busy_timeout"))
	assert.Equal(t, 0, readIntPragma(t, ctx, conn, "synchronous"))
	assert.Equal(t, -1234, readIntPragma(t, ctx, conn, "cache_size"))
	assert.Equal(t, 1048576, readIntPragma(t, ctx, conn, "mmap_size"))
	assert.Equal(t, 2, readIntPragma(t, ctx, conn, "temp_store"))
}

func readIntPragma(t *testing.T, ctx context.Context, conn *sql.Conn, name string) int {
	t.Helper()
	var value int
	require.NoError(t, conn.QueryRowContext(ctx, "PRAGMA "+name).Scan(&value))
	return value
}

func descriptorListContains(descs []config.Descriptor, name string) bool {
	for _, desc := range descs {
		if desc != nil && desc.Key() == name {
			return true
		}
	}
	return false
}
