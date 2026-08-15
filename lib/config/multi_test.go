package config_test

import (
	"encoding/binary"
	"io/ioutil"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ccontavalli/enkit/lib/config"
	"github.com/ccontavalli/enkit/lib/config/directory"
	"github.com/ccontavalli/enkit/lib/config/marshal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type InnerTestConfig struct {
	Wisdom string
}

type TestConfig struct {
	Key   string
	Value string
	Inner InnerTestConfig
}

func TestMulti(t *testing.T) {
	td, err := ioutil.TempDir("", "test-multi")
	assert.Nil(t, err)

	hd, err := directory.OpenDir(filepath.Join(td, "test"))
	assert.Nil(t, err)

	data := TestConfig{
		Key:   "Despair",
		Value: "is typical of those who do not understand the causes of evil, see no way out, and are incapable of struggle.",
		Inner: InnerTestConfig{
			Wisdom: "We shouldn't be looking for heroes, we should be looking for good ideas.",
		},
	}

	m := config.OpenMulti(hd)

	found, err := m.List()
	assert.Nil(t, err)
	assert.Equal(t, 0, len(found))

	var read TestConfig
	_, err = m.Unmarshal(config.Key("quote"), &read)
	assert.True(t, os.IsNotExist(err))

	err = m.Delete(config.Key("quote"))
	assert.True(t, os.IsNotExist(err), "%v", err)
	err = m.Delete(config.Key("quote.toml"))
	assert.True(t, os.IsNotExist(err))
	_, err = m.Marshal(config.Key("quote"), data)
	assert.Nil(t, err)

	desc, err := m.Unmarshal(config.Key("quote"), &read)
	assert.Nil(t, err)
	assert.Equal(t, "quote", desc.Key())
	assert.Equal(t, data, read)

	data2 := TestConfig{
		Key: "If we don't believe in freedom of expression for people we despise, we don't believe in it at all.",
	}
	data3 := TestConfig{
		Key: "If you assume that there is no hope, you guarantee that there will be no hope.",
	}
	_, err = m.Marshal(config.FormatKey("quote", marshal.Json), data2)
	assert.Nil(t, err)

	// Despite writing a quote.json file, the preferred quote is the toml one.
	desc, err = m.Unmarshal(config.Key("quote"), &read)
	assert.Nil(t, err)
	assert.Equal(t, "quote", desc.Key())
	assert.Equal(t, data, read)
	// And writing it affects the toml, but not the json.
	_, err = m.Marshal(config.Key("quote"), data3)
	assert.Nil(t, err)

	desc, err = m.Unmarshal(config.FormatKey("quote", marshal.Json), &read)
	assert.Nil(t, err)
	assert.Equal(t, "quote", desc.Key())
	assert.Equal(t, data2, read)
	// Marshalling via descriptor affects the correct file.
	_, err = m.Marshal(desc, data)
	assert.Nil(t, err)
	// Now we add a 3rd format, just so we can delete a file later.
	_, err = m.Marshal(config.FormatKey("quote", marshal.Yaml), data2)
	assert.Nil(t, err)

	found, err = m.List()
	assert.Nil(t, err)
	assert.Len(t, found, 3)
	files, err := hd.List()
	assert.Nil(t, err)
	assert.ElementsMatch(t, []string{"quote.json", "quote.toml", "quote.yaml"}, files)

	// Let's delete a specific file.
	err = m.Delete(desc)
	assert.Nil(t, err)

	// Check that only one file was deleted.
	found, err = m.List()
	assert.Nil(t, err)
	assert.Len(t, found, 2)
	files, err = hd.List()
	assert.Nil(t, err)
	assert.ElementsMatch(t, []string{"quote.toml", "quote.yaml"}, files)

	// Let's delete the whole key.
	err = m.Delete(config.Key("quote"))
	assert.Nil(t, err)

	// No quote anymore.
	found, err = m.List()
	assert.Nil(t, err)
	assert.Empty(t, found)
}

func TestMultiKeyWithExtension(t *testing.T) {
	td, err := ioutil.TempDir("", "test-multi")
	assert.Nil(t, err)

	hd, err := directory.OpenDir(filepath.Join(td, "test"))
	assert.Nil(t, err)

	m := config.OpenMulti(hd, marshal.Toml)
	data := TestConfig{Key: "k", Value: "v"}
	key := "foo.toml"
	_, err = m.Marshal(config.Key(key), data)
	assert.Nil(t, err)

	var read TestConfig
	_, err = m.Unmarshal(config.Key(key), &read)
	assert.Nil(t, err)
	assert.Equal(t, data, read)

	files, err := hd.List()
	assert.Nil(t, err)
	assert.Len(t, files, 1)
	assert.Equal(t, "foo.toml.toml", files[0])
}

func TestMultiHidesCoordinationKeys(t *testing.T) {
	loader := memoryLoader(t)
	store := config.OpenMulti(loader, marshal.Toml)

	_, err := loader.Write(config.Key("a.__lock"), nil)
	assert.NoError(t, err)

	_, err = store.Marshal(config.Key("b"), TestConfig{Key: "b"})
	assert.NoError(t, err)

	_, err = store.Marshal(config.Key("item.__lock"), TestConfig{Key: "item"})
	assert.NoError(t, err)

	descs, err := store.List(config.WithLimit(1))
	assert.NoError(t, err)
	if assert.Len(t, descs, 1) {
		assert.Equal(t, "b", descs[0].Key())
	}

	var callbackKeys []string
	descs, err = store.List(config.WithLimit(1), config.WithData(func(desc config.Descriptor, _ []byte) error {
		callbackKeys = append(callbackKeys, desc.Key())
		return nil
	}))
	assert.NoError(t, err)
	assert.Empty(t, descs)
	assert.Equal(t, []string{"b"}, callbackKeys)

	descs, err = store.List()
	assert.NoError(t, err)
	if assert.Len(t, descs, 2) {
		assert.Equal(t, "b", descs[0].Key())
		assert.Equal(t, "item.__lock", descs[1].Key())
	}
}

func TestMultiRecoversLegacyCoordinationLock(t *testing.T) {
	loader := memoryLoader(t)
	store := config.OpenMulti(loader, marshal.Toml)

	_, err := loader.Write(config.Atomic(config.Key("item.__lock")), nil)
	require.NoError(t, err)

	_, err = store.Marshal(config.Atomic(config.Key("item")), TestConfig{Key: "item"})
	require.NoError(t, err)

	_, _, err = loader.Read(config.Key("item.__lock"))
	assert.ErrorIs(t, err, os.ErrNotExist)
}

func TestMultiRecoversExpiredCoordinationLock(t *testing.T) {
	loader := memoryLoader(t)
	store := config.OpenMulti(loader, marshal.Toml)
	lock := make([]byte, 9)
	lock[0] = 1
	binary.BigEndian.PutUint64(lock[1:], uint64(time.Now().Add(-time.Minute).UnixNano()))

	_, err := loader.Write(config.Atomic(config.Key("item.__lock")), lock)
	require.NoError(t, err)

	_, err = store.Marshal(config.Atomic(config.Key("item")), TestConfig{Key: "item"})
	require.NoError(t, err)

	_, _, err = loader.Read(config.Key("item.__lock"))
	assert.ErrorIs(t, err, os.ErrNotExist)
}

func TestMultiKeyWithColon(t *testing.T) {
	td, err := ioutil.TempDir("", "test-multi")
	assert.Nil(t, err)

	hd, err := directory.OpenDir(filepath.Join(td, "test"))
	assert.Nil(t, err)

	m := config.OpenMulti(hd, marshal.Toml)
	data := TestConfig{Key: "k", Value: "v"}
	key := "user:123"
	_, err = m.Marshal(config.Key(key), data)
	assert.Nil(t, err)

	var read TestConfig
	_, err = m.Unmarshal(config.Key(key), &read)
	assert.Nil(t, err)
	assert.Equal(t, data, read)

	files, err := hd.List()
	assert.Nil(t, err)
	assert.Len(t, files, 1)
	assert.Equal(t, "user:123.toml", files[0])

	list, err := m.List()
	assert.Nil(t, err)
	assert.Len(t, list, 1)
	assert.Equal(t, key, list[0].Key())
}

func TestMultiPropagatesKeyCodecErrors(t *testing.T) {
	td, err := ioutil.TempDir("", "test-multi")
	assert.Nil(t, err)

	hd, err := directory.OpenDir(filepath.Join(td, "test"))
	assert.Nil(t, err)

	m := config.OpenMultiWithOptions(hd, []marshal.FileMarshaller{marshal.Toml}, config.WithKeyCodec(failingKeyCodec{encodeErr: assert.AnError}))
	_, err = m.Marshal(config.Key("quote"), TestConfig{Key: "k", Value: "v"})
	assert.ErrorIs(t, err, assert.AnError)

	_, err = hd.Write(config.Key("broken.toml"), []byte("Key = \"k\"\nValue = \"v\"\n"))
	assert.NoError(t, err)
	m = config.OpenMultiWithOptions(hd, []marshal.FileMarshaller{marshal.Toml}, config.WithKeyCodec(failingKeyCodec{decodeErr: assert.AnError}))
	_, err = m.List()
	assert.ErrorIs(t, err, assert.AnError)
}
