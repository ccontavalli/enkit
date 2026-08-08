package blob

import (
	"errors"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/ccontavalli/enkit/lib/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type testCodec struct{}

func (testCodec) Encode(s string) (string, error) { return "e-" + s, nil }
func (testCodec) Decode(s string) (string, error) { return s[2:], nil }

type failingCodec struct{}

func (failingCodec) Encode(string) (string, error) { return "", errors.New("encode failed") }
func (failingCodec) Decode(string) (string, error) { return "", errors.New("decode failed") }

func TestCodecStoreList(t *testing.T) {
	store := &testBlobStore{list: []Descriptor{Key("e-two"), Key("e-one")}}
	wrapped := WrapCodecStore(store, testCodec{})
	list, err := wrapped.List()
	require.NoError(t, err)
	assert.Equal(t, []Descriptor{Key("two"), Key("one")}, list)
}

func TestCodecStoreListCallbackDecodesWithoutAccumulating(t *testing.T) {
	store := &testBlobStore{
		list:         []Descriptor{Key("path%2Fitem"), Key("plain")},
		optimizeList: true,
	}
	logical := WrapCodecStore(store, config.DefaultKeyCodec())
	var keys []string
	descs, err := logical.List(WithKey(func(desc Descriptor, _ []byte) error {
		keys = append(keys, desc.Key())
		return nil
	}))
	require.NoError(t, err)
	assert.NotNil(t, descs)
	assert.Empty(t, descs)
	assert.Equal(t, []string{"path/item", "plain"}, keys)
}

func TestCodecStoreListCallbackFinalizesFallbackResults(t *testing.T) {
	store := &testBlobStore{list: []Descriptor{Key("path%2Fitem"), Key("plain")}}
	logical := WrapCodecStore(store, config.DefaultKeyCodec())
	var keys []string

	descs, err := logical.List(WithKey(func(desc Descriptor, _ []byte) error {
		keys = append(keys, desc.Key())
		return nil
	}))

	require.NoError(t, err)
	assert.NotNil(t, descs)
	assert.Empty(t, descs)
	assert.Equal(t, []string{"path/item", "plain"}, keys)
}

func TestCodecStoreStat(t *testing.T) {
	store := &testBlobStore{}
	wrapped := WrapCodecStore(store, testCodec{})

	stat, err := wrapped.Stat(Key("file"))
	require.NoError(t, err)
	assert.Equal(t, Stat{Size: 5, LastModified: time.Unix(123, 0), Checksum: "checksum", ChecksumAlgorithm: "sha256"}, stat)
	assert.Equal(t, "e-file", store.lastKey)
}

func TestCodecStoreURL(t *testing.T) {
	store := &testBlobStore{}
	wrapped := WrapCodecStore(store, testCodec{})

	_, err := wrapped.DownloadURL(Key("file"))
	require.NoError(t, err)
	assert.Equal(t, "e-file", store.lastKey)
}

func TestCodecStorePropagatesCodecErrors(t *testing.T) {
	store := &testBlobStore{list: []Descriptor{Key("bad")}}
	wrapped := WrapCodecStore(store, failingCodec{})

	_, err := wrapped.List()
	require.EqualError(t, err, "decode failed")

	_, err = wrapped.DownloadURL(Key("file"))
	require.EqualError(t, err, "encode failed")

	err = wrapped.Delete(Key("file"))
	require.EqualError(t, err, "encode failed")
}

type testBlobStore struct {
	list         []Descriptor
	lastKey      string
	optimizeList bool
}

func (t *testBlobStore) List(mods ...ListModifier) ([]Descriptor, error) {
	opts := &ListOptions{}
	if err := ListModifiers(mods).Apply(opts); err != nil {
		return nil, err
	}
	if !t.optimizeList {
		return t.list, nil
	}
	return opts.Finalize(t.list)
}

func (t *testBlobStore) Stat(desc Descriptor) (Stat, error) {
	t.lastKey = desc.Key()
	return Stat{Size: 5, LastModified: time.Unix(123, 0), Checksum: "checksum", ChecksumAlgorithm: "sha256"}, nil
}

func (t *testBlobStore) DownloadURL(desc Descriptor, _ ...DownloadModifier) (*url.URL, error) {
	t.lastKey = desc.Key()
	return &url.URL{Path: "/"}, nil
}

func (t *testBlobStore) UploadURL(desc Descriptor, _ ...UploadModifier) (*url.URL, http.Header, error) {
	t.lastKey = desc.Key()
	return &url.URL{Path: "/"}, nil, nil
}

func (t *testBlobStore) Delete(desc Descriptor) error {
	t.lastKey = desc.Key()
	return nil
}

func (t *testBlobStore) Close() error { return nil }

var _ Store = (*testBlobStore)(nil)
var _ config.KeyCodec = testCodec{}
