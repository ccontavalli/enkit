package bbolt

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/ccontavalli/enkit/lib/config"
	"github.com/ccontavalli/enkit/lib/config/marshal"
	"github.com/stretchr/testify/assert"
)

func TestBoltStoreRoundTrip(t *testing.T) {
	tmp, err := os.CreateTemp("", "config-bbolt-*.db")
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

	scope, err := storeScope("myapp", "json")
	assert.NoError(t, err)
	loader2, err := newLoader(db.db, scope)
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

func descriptorListContains(descs []config.Descriptor, name string) bool {
	for _, desc := range descs {
		if desc != nil && desc.Key() == name {
			return true
		}
	}
	return false
}
