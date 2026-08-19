package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"testing"

	"github.com/ccontavalli/enkit/lib/config"
	"github.com/ccontavalli/enkit/lib/config/marshal"
	"github.com/ccontavalli/enkit/lib/config/revision"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func testRng() *rand.Rand { return rand.New(rand.NewSource(1)) }

func writeOK(t testing.TB, loader config.Loader, desc config.Descriptor, data []byte) config.Descriptor {
	written, err := loader.Write(desc, data)
	require.NoError(t, err)
	return written
}

func TestSQLiteRequiresRNGOnlyWhenAtomic(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.db")
	db, err := New(WithPath(path))
	assert.Nil(t, db)
	assert.ErrorIs(t, err, revision.ErrGeneratorRequired)

	db, err = New(WithPath(path), WithAtomic(false))
	if assert.NoError(t, err) {
		assert.NoError(t, db.Close())
	}
}

func TestSQLiteStoreRoundTrip(t *testing.T) {
	tmp, err := os.CreateTemp("", "config-sqlite-*.db")
	assert.NoError(t, err)
	path := tmp.Name()
	assert.NoError(t, tmp.Close())
	defer os.Remove(path)

	db, err := New(WithPath(path), WithRng(testRng()))
	assert.NoError(t, err)
	defer db.Close()

	loader, err := db.Open("myapp", "testns")
	assert.NoError(t, err)
	store := config.OpenSimple(loader, marshal.Json)

	type TestConfig struct {
		Value string
	}
	_, err = store.Marshal(config.Key("config"), &TestConfig{Value: "hello"})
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

func TestConcurrentOrdinaryWritesIncrementRevision(t *testing.T) {
	db, err := New(WithPath(filepath.Join(t.TempDir(), "config.db")), WithRng(testRng()))
	require.NoError(t, err)
	defer db.Close()
	loader, err := db.Open("app")
	require.NoError(t, err)
	defer loader.Close()

	writeOK(t, loader, config.Key("item"), []byte("initial"))
	first, _, err := loader.Read(config.Atomic(config.Key("item")))
	require.NoError(t, err)
	firstRevision := first.(*revision.Descriptor).Revision()

	start := make(chan struct{})
	results := make(chan error, 2)

	for _, value := range [][]byte{[]byte("first"), []byte("second")} {

		go func(value []byte) {
			<-start
			_, err := loader.Write(config.Key("item"), value)
			results <- err

		}(value)
	}
	close(start)
	for range 2 {
		require.NoError(t, <-results)
	}

	current, _, err := loader.Read(config.Atomic(config.Key("item")))
	require.NoError(t, err)
	want := firstRevision.Next().Next()
	assert.True(t, want.Equal(current.(*revision.Descriptor).Revision()))
}

func TestSQLiteStoresRevisionAsInteger(t *testing.T) {
	db, err := New(WithPath(filepath.Join(t.TempDir(), "config.db")), WithRng(testRng()))
	require.NoError(t, err)
	defer db.Close()
	loader, err := db.Open("app")
	require.NoError(t, err)
	defer loader.Close()

	writeOK(t, loader, config.Key("item"), []byte("initial"))
	var storageType string
	var first int64
	require.NoError(t, db.db.QueryRow(
		`SELECT typeof(revision), revision FROM configs WHERE scope = ? AND name = ?`,
		"app", "item",
	).Scan(&storageType, &first))
	assert.Equal(t, "integer", storageType)

	writeOK(t, loader, config.Key("item"), []byte("updated"))
	var second int64
	require.NoError(t, db.db.QueryRow(
		`SELECT revision FROM configs WHERE scope = ? AND name = ?`,
		"app", "item",
	).Scan(&second))
	assert.Equal(t, first+1, second)
}

func TestSQLiteRevisionWrapsAsUint64(t *testing.T) {
	db, err := New(WithPath(filepath.Join(t.TempDir(), "config.db")), WithRng(testRng()))
	require.NoError(t, err)
	defer db.Close()
	loader, err := db.Open("app")
	require.NoError(t, err)
	defer loader.Close()

	writeOK(t, loader, config.Key("item"), []byte("initial"))
	setRevision := func(value int64) {
		_, err := db.db.Exec(
			`UPDATE configs SET revision = ? WHERE scope = ? AND name = ?`,
			value, "app", "item",
		)
		require.NoError(t, err)
	}
	getRevision := func() int64 {
		var value int64
		require.NoError(t, db.db.QueryRow(
			`SELECT revision FROM configs WHERE scope = ? AND name = ?`,
			"app", "item",
		).Scan(&value))
		return value
	}

	setRevision(revision.MaxInt64)
	observed, _, err := loader.Read(config.Atomic(config.Key("item")))
	require.NoError(t, err)

	writeOK(t, loader, observed, []byte("atomic"))
	assert.Equal(t, revision.MinInt64, getRevision())

	setRevision(-1)

	writeOK(t, loader, config.Key("item"), []byte("ordinary"))
	assert.Equal(t, int64(0), getRevision())
}

func TestConcurrentAtomicWritesHaveOneWinner(t *testing.T) {
	db, err := New(WithPath(filepath.Join(t.TempDir(), "config.db")), WithRng(testRng()))
	require.NoError(t, err)
	defer db.Close()
	loader, err := db.Open("app")
	require.NoError(t, err)
	defer loader.Close()

	writeOK(t, loader, config.Key("item"), []byte("initial"))
	first, _, err := loader.Read(config.Atomic(config.Key("item")))
	require.NoError(t, err)
	second, _, err := loader.Read(config.Atomic(config.Key("item")))
	require.NoError(t, err)

	start := make(chan struct{})
	results := make(chan error, 2)

	for _, desc := range []config.Descriptor{first, second} {

		go func(desc config.Descriptor) {
			<-start
			_, err := loader.Write(desc, []byte("updated"))
			results <- err

		}(desc)
	}
	close(start)

	successes := 0
	conflicts := 0
	for range 2 {
		switch err := <-results; {
		case err == nil:
			successes++
		case errors.Is(err, config.ErrConflict):
			conflicts++
		default:
			t.Fatalf("unexpected write error: %v", err)
		}
	}
	assert.Equal(t, 1, successes)
	assert.Equal(t, 1, conflicts)
}

func TestSQLiteRejectsSchemaWithoutRevisionColumn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.db")
	opts, err := configuredOptions(WithPath(path))
	require.NoError(t, err)
	legacy := sql.OpenDB(newSQLiteConnector(opts))
	_, err = legacy.Exec(`
		CREATE TABLE configs (
			scope TEXT NOT NULL,
			name TEXT NOT NULL,
			data BLOB NOT NULL,
			PRIMARY KEY (scope, name)
		);
		INSERT INTO configs (scope, name, data) VALUES ('app', 'item', 'old');
	`)
	require.NoError(t, err)
	require.NoError(t, legacy.Close())

	workspace, err := New(WithPath(path), WithRng(testRng()))
	assert.Nil(t, workspace)
	assert.ErrorContains(t, err, "incompatible sqlite config schema")
}

func TestStoreScopeEncodesEachHierarchyComponent(t *testing.T) {
	scope, err := storeScope("app/name", "namespace/name")
	assert.NoError(t, err)
	assert.Equal(t, "app%2Fname/namespace%2Fname", scope)
}

func TestExplorerKeepsSimilarScopesIsolated(t *testing.T) {
	tests := []struct {
		name         string
		targetApp    string
		collisionApp string
	}{
		{name: "encoded slash", targetApp: "a/b", collisionApp: "ax2Fb"},
		{name: "encoded percent", targetApp: "a%b", collisionApp: "ax25b"},
		{name: "like underscore", targetApp: "a_b", collisionApp: "axb"},
		{name: "ascii case", targetApp: "Case", collisionApp: "case"},
		{name: "UTF-8 before encoded slash", targetApp: "日/本", collisionApp: "日x2F本"},
	}

	for _, tc := range tests {

		t.Run(tc.name, func(t *testing.T) {
			db, err := New(WithPath(filepath.Join(t.TempDir(), "config.db")), WithRng(testRng()))
			require.NoError(t, err)
			defer db.Close()

			target, err := db.Open(tc.targetApp, "wanted")
			require.NoError(t, err)
			defer target.Close()
			writeOK(t, target, config.Key("target"), []byte("target"))

			targetDescendant, err := db.Open(tc.targetApp, "wanted", "nested")
			require.NoError(t, err)
			defer targetDescendant.Close()
			writeOK(t, targetDescendant, config.Key("target"), []byte("target descendant"))

			collision, err := db.Open(tc.collisionApp, "wanted", "nested")
			require.NoError(t, err)
			defer collision.Close()
			writeOK(t, collision, config.Key("collision"), []byte("collision"))

			explorer, err := db.Explore(tc.targetApp)
			require.NoError(t, err)
			defer explorer.Close()
			descriptors, err := explorer.List()
			require.NoError(t, err)
			require.Len(t, descriptors, 1)
			assert.Equal(t, "wanted", descriptors[0].Key())

			require.NoError(t, explorer.Delete(config.NewNamespaceDescriptor([]string{"wanted"})))
			_, _, err = target.Read(config.Key("target"))
			assert.ErrorIs(t, err, os.ErrNotExist)
			_, _, err = targetDescendant.Read(config.Key("target"))
			assert.ErrorIs(t, err, os.ErrNotExist)
			_, data, err := collision.Read(config.Key("collision"))
			require.NoError(t, err)
			assert.Equal(t, []byte("collision"), data)
		})
	}
}

func TestSQLiteStoreJSON(t *testing.T) {
	tmp, err := os.CreateTemp("", "config-sqlite-json-*.db")
	assert.NoError(t, err)
	path := tmp.Name()
	assert.NoError(t, tmp.Close())
	defer os.Remove(path)

	db, err := New(WithPath(path), WithRng(testRng()))
	assert.NoError(t, err)
	defer db.Close()

	loader, err := db.Open("myapp", "json")
	assert.NoError(t, err)
	store := config.OpenSimple(loader, marshal.Json)

	type TestConfig struct {
		Value string `json:"value"`
	}
	_, err = store.Marshal(config.Key("config"), TestConfig{Value: "hello"})
	assert.NoError(t, err)

	scope, err := storeScope("myapp", "json")
	assert.NoError(t, err)
	loader2, err := newLoader(db.db, scope, db.revisions)
	assert.NoError(t, err)

	_, data, err := loader2.Read(config.Key("config." + marshal.Json.Extension()))
	assert.NoError(t, err)

	expected, err := json.Marshal(TestConfig{Value: "hello"})
	assert.NoError(t, err)
	assert.Equal(t, expected, data)
	_, err = loader2.Write(config.Key("bad."+marshal.Json.Extension()), []byte("{"))
	assert.NoError(t, err)

	var loaded TestConfig
	badDesc, err := store.Unmarshal(config.Key("bad"), &loaded)
	assert.Error(t, err)
	assert.Nil(t, badDesc)
}

func TestSQLiteLoaderCloseClosesPreparedStatements(t *testing.T) {
	tmp, err := os.CreateTemp("", "config-sqlite-close-*.db")
	assert.NoError(t, err)
	path := tmp.Name()
	assert.NoError(t, tmp.Close())
	defer os.Remove(path)

	db, err := New(WithPath(path), WithRng(testRng()))
	assert.NoError(t, err)
	defer db.Close()

	loader, err := db.Open("myapp", "close")
	assert.NoError(t, err)

	writeOK(t, loader, config.Key("config.json"), []byte(`{"value":"hello"}`))
	assert.NoError(t, loader.Close())

	_, _, err = loader.Read(config.Key("config.json"))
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
		WithRng(testRng()),
		WithJournalMode(""),
		WithBusyTimeout(12345),
		WithSynchronous(" off "),
		WithCacheSize(-1234),
		WithMmapSize(1048576),
		WithTempStore(" memory "),
		WithJournalSizeLimit(8*1024*1024),
		WithWALAutoCheckpoint(321),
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

func TestStringPragmaValidationRejectsSQLFragments(t *testing.T) {
	tests := []struct {
		name    string
		mod     Modifier
		wantErr string
	}{
		{
			name:    "journal mode",
			mod:     WithJournalMode("WAL; DROP TABLE configs;--"),
			wantErr: `invalid SQLite journal_mode value "WAL; DROP TABLE configs;--"`,
		},
		{
			name:    "synchronous",
			mod:     WithSynchronous("FULL; SELECT 1;--"),
			wantErr: `invalid SQLite synchronous value "FULL; SELECT 1;--"`,
		},
		{
			name:    "temp store",
			mod:     WithTempStore("MEMORY; SELECT 1;--"),
			wantErr: `invalid SQLite temp_store value "MEMORY; SELECT 1;--"`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.db")
			db, err := New(WithPath(path), WithRng(testRng()), tc.mod)
			if db != nil {
				_ = db.Close()
			}
			require.EqualError(t, err, tc.wantErr)
			assert.NoFileExists(t, path)
		})
	}
}

func TestNormalizePragmaValue(t *testing.T) {
	tests := []struct {
		name  string
		value string
		want  string
	}{
		{name: "journal_mode", value: " wal ", want: "WAL"},
		{name: "synchronous", value: "extra", want: "EXTRA"},
		{name: "synchronous", value: "0", want: "0"},
		{name: "temp_store", value: " file ", want: "FILE"},
		{name: "temp_store", value: "2", want: "2"},
		{name: "journal_mode", value: "  ", want: ""},
	}
	for _, tc := range tests {
		t.Run(tc.name+"/"+tc.value, func(t *testing.T) {
			got, err := normalizePragmaValue(tc.name, tc.value)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func assertConnectionPragmas(t *testing.T, ctx context.Context, conn *sql.Conn) {
	t.Helper()
	assert.Equal(t, 12345, readIntPragma(t, ctx, conn, "busy_timeout"))
	assert.Equal(t, 0, readIntPragma(t, ctx, conn, "synchronous"))
	assert.Equal(t, -1234, readIntPragma(t, ctx, conn, "cache_size"))
	assert.Equal(t, 1048576, readIntPragma(t, ctx, conn, "mmap_size"))
	assert.Equal(t, 2, readIntPragma(t, ctx, conn, "temp_store"))
	assert.Equal(t, 8*1024*1024, readIntPragma(t, ctx, conn, "journal_size_limit"))
	assert.Equal(t, 321, readIntPragma(t, ctx, conn, "wal_autocheckpoint"))
}

func TestCheckpointReportsAndTruncatesWAL(t *testing.T) {
	db, err := New(WithPath(filepath.Join(t.TempDir(), "config.db")), WithRng(testRng()))
	require.NoError(t, err)
	defer db.Close()
	loader, err := db.Open("myapp", "checkpoint")
	require.NoError(t, err)
	defer loader.Close()
	for i := 0; i < 100; i++ {
		_, err := loader.Write(config.Key(fmt.Sprintf("key-%03d", i)), []byte("value"))
		require.NoError(t, err)
	}
	result, err := db.Checkpoint(context.Background(), CheckpointTruncate)
	require.NoError(t, err)
	assert.False(t, result.Busy)
	assert.Equal(t, 0, result.LogFrames)
	assert.Equal(t, 0, result.CheckpointedFrames)
	_, err = db.Checkpoint(context.Background(), CheckpointMode("INVALID"))
	require.EqualError(t, err, `invalid SQLite checkpoint mode "INVALID"`)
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
