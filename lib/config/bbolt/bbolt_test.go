package bbolt

import (
	"encoding/json"
	"errors"
	"math/rand"
	"os"
	"testing"

	"github.com/ccontavalli/enkit/lib/config"
	"github.com/ccontavalli/enkit/lib/config/marshal"
	"github.com/ccontavalli/enkit/lib/config/revision"
	"github.com/stretchr/testify/assert"
	bolt "go.etcd.io/bbolt"
)

func testRng() *rand.Rand { return rand.New(rand.NewSource(1)) }

func TestBoltRequiresRNGOnlyWhenAtomic(t *testing.T) {
	path := t.TempDir() + "/config.bbolt"
	db, err := New(WithPath(path))
	assert.Nil(t, db)
	assert.ErrorIs(t, err, revision.ErrGeneratorRequired)

	db, err = New(WithPath(path), WithAtomic(false))
	if assert.NoError(t, err) {
		assert.NoError(t, db.Close())
	}
}

func TestAtomicOpenMigratesLegacyValuesTransactionally(t *testing.T) {
	path := t.TempDir() + "/config.bbolt"
	legacy, err := New(WithPath(path), WithAtomic(false))
	assert.NoError(t, err)
	loader, err := legacy.Open("myapp", "legacy")
	assert.NoError(t, err)
	_, err = loader.Write(config.Key("item"), []byte("legacy value"))
	assert.NoError(t, err)
	assert.NoError(t, legacy.Close())

	db, err := New(WithPath(path), WithRng(testRng()))
	assert.NoError(t, err)
	loader, err = db.Open("myapp", "legacy")
	assert.NoError(t, err)
	desc, value, err := loader.Read(config.Atomic(config.Key("item")))
	assert.NoError(t, err)
	assert.Equal(t, []byte("legacy value"), value)
	written, err := loader.Write(desc, []byte("updated"))
	assert.NoError(t, err)
	assert.True(t, config.IsAtomic(written))
	assert.NoError(t, db.Close())

	_, err = New(WithPath(path), WithAtomic(false))
	assert.ErrorIs(t, err, ErrAtomicFormatMismatch)

	reopened, err := New(WithPath(path), WithRng(testRng()))
	assert.NoError(t, err)
	defer reopened.Close()
	loader, err = reopened.Open("myapp", "legacy")
	assert.NoError(t, err)
	_, value, err = loader.Read(config.Key("item"))
	assert.NoError(t, err)
	assert.Equal(t, []byte("updated"), value)
}

func TestAtomicOpenRejectsUnknownFormat(t *testing.T) {
	path := t.TempDir() + "/config.bbolt"
	db, err := New(WithPath(path), WithRng(testRng()))
	assert.NoError(t, err)
	assert.NoError(t, db.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket(metadataBucket).Put(formatKey, []byte("future-format"))
	}))
	assert.NoError(t, db.Close())

	_, err = New(WithPath(path), WithRng(testRng()))
	assert.ErrorIs(t, err, ErrAtomicFormatMismatch)
}

func TestBoltStoreRoundTrip(t *testing.T) {
	tmp, err := os.CreateTemp("", "config-bbolt-*.db")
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

func TestStoreScopeEncodesEachHierarchyComponent(t *testing.T) {
	scope, err := storeScope("app/name", "namespace/name")
	assert.NoError(t, err)
	assert.Equal(t, "app%2Fname/namespace%2Fname", scope)
}

func TestBoltStoreJSON(t *testing.T) {
	tmp, err := os.CreateTemp("", "config-bbolt-json-*.db")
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

func TestAtomicVersionsIncrementPerRecord(t *testing.T) {
	tmp, err := os.CreateTemp("", "config-bbolt-versions-*.db")
	assert.NoError(t, err)
	path := tmp.Name()
	assert.NoError(t, tmp.Close())
	defer os.Remove(path)

	db, err := New(WithPath(path), WithRng(testRng()))
	assert.NoError(t, err)
	defer db.Close()

	loader, err := db.Open("myapp", "versions")
	assert.NoError(t, err)

	_, err = loader.Write(config.Key("item"), []byte("first"))
	assert.NoError(t, err)

	first, _, err := loader.Read(config.Atomic(config.Key("item")))
	assert.NoError(t, err)
	firstVersion := first.(*revision.Descriptor).Revision()

	_, err = loader.Write(first, []byte("second"))
	assert.NoError(t, err)

	second, _, err := loader.Read(config.Atomic(config.Key("item")))
	assert.NoError(t, err)
	secondVersion := second.(*revision.Descriptor).Revision()
	expectedSecond := firstVersion.Next()
	assert.True(t, expectedSecond.Equal(secondVersion))
	assert.NoError(t, loader.Delete(second))

	_, err = loader.Write(config.Atomic(config.Key("item")), []byte("third"))
	assert.NoError(t, err)
	third, _, err := loader.Read(config.Atomic(config.Key("item")))
	assert.NoError(t, err)
	assert.False(t, secondVersion.Equal(third.(*revision.Descriptor).Revision()))

	failed, err := loader.Write(second, []byte("stale"))
	assert.ErrorIs(t, err, config.ErrConflict)
	assert.Nil(t, failed)
}

func TestAtomicWriteSerializesCheckAndPut(t *testing.T) {
	tmp, err := os.CreateTemp("", "config-bbolt-concurrent-*.db")
	assert.NoError(t, err)
	path := tmp.Name()
	assert.NoError(t, tmp.Close())
	defer os.Remove(path)

	db, err := New(WithPath(path), WithRng(testRng()))
	assert.NoError(t, err)
	defer db.Close()

	loader, err := db.Open("myapp", "concurrent")
	assert.NoError(t, err)

	_, err = loader.Write(config.Key("item"), []byte("initial"))
	assert.NoError(t, err)

	first, _, err := loader.Read(config.Atomic(config.Key("item")))
	assert.NoError(t, err)
	second, _, err := loader.Read(config.Atomic(config.Key("item")))
	assert.NoError(t, err)

	start := make(chan struct{})
	results := make(chan error, 2)

	for i, desc := range []config.Descriptor{first, second} {

		go func(value byte, desc config.Descriptor) {
			<-start
			_, err := loader.Write(desc, []byte{value})
			results <- err

		}(byte(i), desc)
	}
	close(start)

	successes := 0
	conflicts := 0
	for range 2 {
		err := <-results
		switch {
		case err == nil:
			successes++
		case errors.Is(err, config.ErrConflict):
			conflicts++
		default:
			t.Errorf("unexpected write error: %v", err)
		}
	}
	assert.Equal(t, 1, successes)
	assert.Equal(t, 1, conflicts)
}

func descriptorListContains(descs []config.Descriptor, name string) bool {
	for _, desc := range descs {
		if desc != nil && desc.Key() == name {
			return true
		}
	}
	return false
}
