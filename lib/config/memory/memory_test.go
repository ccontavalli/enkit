package memory

import (
	"io"
	"io/fs"
	"os"
	"sort"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestNamespaceKeyEncodesEachHierarchyComponent(t *testing.T) {
	key, err := namespaceKey("app/name", "namespace/name")
	assert.NoError(t, err)
	assert.Equal(t, "app%2Fname/namespace%2Fname", key)
}

func TestLoaderReadWriteDelete(t *testing.T) {
	loader := Open()

	keys, err := loader.List()
	assert.NoError(t, err)
	assert.Empty(t, keys)

	err = loader.Write("b", []byte("two"))
	assert.NoError(t, err)
	err = loader.Write("a", []byte("one"))
	assert.NoError(t, err)

	keys, err = loader.List()
	assert.NoError(t, err)
	assert.True(t, sort.StringsAreSorted(keys))
	assert.Equal(t, []string{"a", "b"}, keys)

	data, err := loader.Read("a")
	assert.NoError(t, err)
	assert.Equal(t, []byte("one"), data)

	_, err = loader.Read("missing")
	assert.True(t, os.IsNotExist(err))

	err = loader.Delete("a")
	assert.NoError(t, err)
	err = loader.Delete("missing")
	assert.True(t, os.IsNotExist(err))
	keys, err = loader.List()
	assert.NoError(t, err)
	assert.Equal(t, []string{"b"}, keys)
}

func TestLoaderStreamIO(t *testing.T) {
	loader := Open()

	writer, err := loader.Writer("stream")
	assert.NoError(t, err)
	if err != nil {
		return
	}
	_, err = writer.Write([]byte("streamed"))
	assert.NoError(t, err)
	assert.NoError(t, writer.Commit())

	reader, err := loader.Reader("stream")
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
	loader := Open()
	assert.NoError(t, loader.Write("stream", []byte("original")))

	writer, err := loader.Writer("stream")
	assert.NoError(t, err)
	_, err = writer.Write([]byte("replacement"))
	assert.NoError(t, err)

	data, err := loader.Read("stream")
	assert.NoError(t, err)
	assert.Equal(t, []byte("original"), data)

	assert.NoError(t, writer.Abort())
	data, err = loader.Read("stream")
	assert.NoError(t, err)
	assert.Equal(t, []byte("original"), data)
}
