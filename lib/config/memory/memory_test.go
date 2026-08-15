package memory

import (
	"fmt"
	"io"
	"io/fs"
	"math/rand"
	"os"
	"sort"
	"testing"

	"github.com/ccontavalli/enkit/lib/config"
	"github.com/ccontavalli/enkit/lib/config/revision"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func testRng() *rand.Rand { return rand.New(rand.NewSource(1)) }

func TestAtomicConstructorsRequireRNG(t *testing.T) {
	loader, err := Open()
	assert.Nil(t, loader)
	assert.ErrorIs(t, err, revision.ErrGeneratorRequired)

	store, err := NewStore()
	assert.Nil(t, store)
	assert.ErrorIs(t, err, revision.ErrGeneratorRequired)

	backend, err := NewRaw()
	assert.Nil(t, backend)
	assert.ErrorIs(t, err, revision.ErrGeneratorRequired)

	workspace, err := NewMarshal()
	assert.Nil(t, workspace)
	assert.ErrorIs(t, err, revision.ErrGeneratorRequired)
}

func TestNonAtomicConstructorsDoNotRequireRNG(t *testing.T) {
	loader, err := Open(WithAtomic(false))
	require.NoError(t, err)
	assert.NotNil(t, loader)

	store, err := NewStore(WithAtomic(false))
	require.NoError(t, err)
	assert.NotNil(t, store)

	backend, err := NewRaw(WithAtomic(false))
	require.NoError(t, err)
	assert.NotNil(t, backend)

	workspace, err := NewMarshal(WithAtomic(false))
	require.NoError(t, err)
	assert.NotNil(t, workspace)
}

func openTest(t testing.TB, mods ...Modifier) *Loader {
	mods = append(mods, WithRng(testRng()))
	loader, err := Open(mods...)
	require.NoError(t, err)
	return loader
}

func newStoreTest(t testing.TB, mods ...Modifier) *Store {
	mods = append(mods, WithRng(testRng()))
	store, err := NewStore(mods...)
	require.NoError(t, err)
	return store
}

type testDescriptor struct{ key string }

func (d *testDescriptor) Key() string { return d.key }

func TestWriteReusesInputDescriptor(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run(fmt.Sprintf("atomic=%t", enabled), func(t *testing.T) {
			loader := openTest(t, WithAtomic(enabled))
			desc := &testDescriptor{key: "item"}
			written, err := loader.Write(desc, []byte("value"))
			require.NoError(t, err)
			if enabled {
				assert.Same(t, desc, written.(config.AtomicDescriptor).Unwrap())
			} else {
				assert.Same(t, desc, written)
			}
		})
	}
}

func TestNamespaceKeyEncodesEachHierarchyComponent(t *testing.T) {
	key, err := namespaceKey("app/name", "namespace/name")
	assert.NoError(t, err)
	assert.Equal(t, "app%2Fname/namespace%2Fname", key)
}

func TestLoaderReadWriteDelete(t *testing.T) {
	loader := openTest(t)

	keys, err := loader.List()
	assert.NoError(t, err)
	assert.Empty(t, keys)
	_, err = loader.Write(config.Key("b"), []byte("two"))
	assert.NoError(t, err)
	_, err = loader.Write(config.Key("a"), []byte("one"))
	assert.NoError(t, err)

	keys, err = loader.List()
	assert.NoError(t, err)
	assert.True(t, sort.StringsAreSorted(keys))
	assert.Equal(t, []string{"a", "b"}, keys)

	_, data, err := loader.Read(config.Key("a"))
	assert.NoError(t, err)
	assert.Equal(t, []byte("one"), data)

	missingDesc, missingData, err := loader.Read(config.Key("missing"))
	assert.True(t, os.IsNotExist(err))
	assert.Nil(t, missingDesc)
	assert.Nil(t, missingData)

	err = loader.Delete(config.Key("a"))
	assert.NoError(t, err)
	err = loader.Delete(config.Key("missing"))
	assert.True(t, os.IsNotExist(err))
	keys, err = loader.List()
	assert.NoError(t, err)
	assert.Equal(t, []string{"b"}, keys)
}

func TestAtomicRevisionsIncrementPerRecord(t *testing.T) {
	loader := openTest(t)

	_, err := loader.Write(config.Key("item"), []byte("first"))
	assert.NoError(t, err)
	first, _, err := loader.Read(config.Atomic(config.Key("item")))
	assert.NoError(t, err)
	firstRevision := first.(*revision.Descriptor).Revision()

	_, err = loader.Write(config.Key("other"), []byte("unrelated"))
	assert.NoError(t, err)

	_, err = loader.Write(first, []byte("second"))
	assert.NoError(t, err)
	second, _, err := loader.Read(config.Atomic(config.Key("item")))
	assert.NoError(t, err)
	expected := firstRevision.Next()
	assert.True(t, expected.Equal(second.(*revision.Descriptor).Revision()))
}

func TestLoaderStreamIO(t *testing.T) {
	loader := openTest(t)

	writer, err := loader.Writer(config.Key("stream"))
	assert.NoError(t, err)
	if err != nil {
		return
	}
	_, err = writer.Write([]byte("streamed"))
	assert.NoError(t, err)
	assert.NoError(t, writer.Commit())

	reader, err := loader.Reader(config.Key("stream"))
	assert.NoError(t, err)
	if err != nil {
		return
	}
	defer reader.Close()

	payload, err := io.ReadAll(reader)
	assert.NoError(t, err)
	assert.Equal(t, []byte("streamed"), payload)

	statter, ok := reader.(interface{ Stat() (fs.FileInfo, error) })
	assert.True(t, ok)
	if ok {
		info, err := statter.Stat()
		assert.NoError(t, err)
		assert.Equal(t, int64(len("streamed")), info.Size())
		assert.False(t, info.ModTime().IsZero())
	}
}

func TestLoaderStreamAbortPreservesExistingValue(t *testing.T) {
	loader := openTest(t)

	_, err := loader.Write(config.Key("stream"), []byte("original"))
	assert.NoError(t, err)

	writer, err := loader.Writer(config.Key("stream"))
	assert.NoError(t, err)
	_, err = writer.Write([]byte("replacement"))
	assert.NoError(t, err)

	_, data, err := loader.Read(config.Key("stream"))
	assert.NoError(t, err)
	assert.Equal(t, []byte("original"), data)

	assert.NoError(t, writer.Abort())
	_, data, err = loader.Read(config.Key("stream"))
	assert.NoError(t, err)
	assert.Equal(t, []byte("original"), data)
}
