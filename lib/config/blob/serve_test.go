package blob

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ccontavalli/enkit/lib/config"
	"github.com/ccontavalli/enkit/lib/config/directory"
	"github.com/ccontavalli/enkit/lib/config/marshal"
	"github.com/ccontavalli/enkit/lib/khttp/krequest"
	"github.com/ccontavalli/enkit/lib/khttp/ktest"
	"github.com/ccontavalli/enkit/lib/khttp/protocol"
	"github.com/ccontavalli/enkit/lib/srand"
	"github.com/ccontavalli/enkit/lib/token"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type storeOnlyMetadata struct {
	values map[string][]byte
}

func (m *storeOnlyMetadata) List(mods ...config.ListModifier) ([]config.Descriptor, error) {
	descs := make([]config.Descriptor, 0, len(m.values))
	for key := range m.values {
		descs = append(descs, config.Key(key))
	}
	return descs, nil
}

func (m *storeOnlyMetadata) Marshal(desc config.Descriptor, value interface{}) (config.Descriptor, error) {
	state, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	if m.values == nil {
		m.values = map[string][]byte{}
	}
	m.values[desc.Key()] = state
	return desc, nil
}

func (m *storeOnlyMetadata) Unmarshal(desc config.Descriptor, value interface{}) (config.Descriptor, error) {
	if m.values == nil {
		return nil, os.ErrNotExist
	}
	state, ok := m.values[desc.Key()]
	if !ok {
		return nil, os.ErrNotExist
	}
	if value == nil {
		return desc, nil
	}
	return desc, json.Unmarshal(state, value)
}

func (m *storeOnlyMetadata) Delete(desc config.Descriptor) error {
	if m.values != nil {
		delete(m.values, desc.Key())
	}
	return nil
}

func (m *storeOnlyMetadata) Close() error { return nil }

type failingDeleteLoader struct {
	StreamLoader
	err error
}

func (l *failingDeleteLoader) Delete(string) error {
	return l.err
}

func mustHeaderLayout(t *testing.T, loader StreamLoader) ObjectLayout {
	t.Helper()
	layout, err := NewHeaderLayout(loader, nil)
	assert.NoError(t, err)
	return layout
}

func mustSidecarLayout(t *testing.T, payload StreamLoader, metadata config.Store) ObjectLayout {
	t.Helper()
	layout, err := NewSidecarLayout(payload, metadata)
	assert.NoError(t, err)
	return layout
}

type writerSetupFailureLayout struct {
	err error
}

func (l *writerSetupFailureLayout) List(...ListModifier) ([]string, error) { return nil, nil }

func (l *writerSetupFailureLayout) Reader(string) (ObjectReader, error) {
	return nil, os.ErrNotExist
}

func (l *writerSetupFailureLayout) Writer(string) (ObjectWriter, error) {
	return nil, l.err
}

func (l *writerSetupFailureLayout) Stat(string) (Stat, error) {
	return Stat{}, ErrMetadataUnsupported
}

func (l *writerSetupFailureLayout) Delete(string) error { return nil }
func (l *writerSetupFailureLayout) Close() error        { return nil }

type partialStatLayout struct {
	writerSetupFailureLayout
	stat Stat
}

func (l *partialStatLayout) Stat(string) (Stat, error) { return l.stat, nil }

func TestServeStoreStatResponseAllowsMissingChecksum(t *testing.T) {
	modified := time.Unix(123, 0).UTC()
	store := &ServeStore{layout: &partialStatLayout{stat: Stat{Size: 42, LastModified: modified}}}
	response := httptest.NewRecorder()

	store.handleStatFromKey("item", response)

	result := response.Result()
	require.NoError(t, result.Body.Close())
	assert.Equal(t, http.StatusOK, result.StatusCode)
	assert.Equal(t, "42", result.Header.Get("Content-Length"))
	assert.Equal(t, modified.Format(http.TimeFormat), result.Header.Get("Last-Modified"))
	assert.Empty(t, result.Header.Get("Repr-Digest"))
}

func TestNewServeStoreDefaultsToUploadDownload(t *testing.T) {
	baseURL, err := url.Parse("https://example.test")
	require.NoError(t, err)
	var handler func(http.ResponseWriter, *http.Request)
	store, err := NewServeStore(
		&writerSetupFailureLayout{},
		func(prefix string, registered func(http.ResponseWriter, *http.Request)) {
			assert.Equal(t, DefaultServePrefix, prefix)
			handler = registered
		},
		baseURL,
	)
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })
	require.NotNil(t, handler)
	target, err := buildCollectionURL(baseURL, DefaultServePrefix, PlainCodec{}, transferList)
	require.NoError(t, err)
	response := httptest.NewRecorder()
	handler(response, httptest.NewRequest(http.MethodGet, target.String(), nil))

	assert.Equal(t, http.StatusBadRequest, response.Code)
}

func TestServeStoreRegisterUsesConfiguredOperationsAndPrefixes(t *testing.T) {
	baseURL, err := url.Parse("https://example.test")
	require.NoError(t, err)
	tests := []struct {
		name string
		mods []ServeStoreOption
		want []string
	}{
		{name: "default", want: []string{"/public/"}},
		{name: "common", mods: []ServeStoreOption{WithStatListDelete(true)}, want: []string{"/public/"}},
		{name: "custom", mods: []ServeStoreOption{WithStatListDeletePrefix("/management/")}, want: []string{"/public/", "/management/"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			mods := append([]ServeStoreOption{WithPrefix("/public/")}, test.mods...)
			store, err := BuildServeStore(&writerSetupFailureLayout{}, baseURL, mods...)
			require.NoError(t, err)
			t.Cleanup(func() { _ = store.Close() })
			var registered []string

			err = store.Register(func(prefix string, _ func(http.ResponseWriter, *http.Request)) {
				registered = append(registered, prefix)
			})

			require.NoError(t, err)
			assert.Equal(t, test.want, registered)
		})
	}
}

func TestStatListDeleteModifierOrdering(t *testing.T) {
	baseURL, err := url.Parse("https://example.test")
	require.NoError(t, err)
	stringPointer := func(value string) *string { return &value }
	tests := []struct {
		name string
		mods []ServeStoreOption
		want *string
	}{
		{name: "custom then disabled", mods: []ServeStoreOption{WithStatListDeletePrefix("/management/"), WithStatListDelete(false)}},
		{name: "disabled then enabled", mods: []ServeStoreOption{WithStatListDelete(false), WithStatListDelete(true)}, want: stringPointer("/public/")},
		{name: "enabled then custom", mods: []ServeStoreOption{WithStatListDelete(true), WithStatListDeletePrefix("/management/")}, want: stringPointer("/management/")},
		{name: "custom reset to default", mods: []ServeStoreOption{WithStatListDeletePrefix("/management/"), WithStatListDelete(false), WithStatListDelete(true)}, want: stringPointer("/public/")},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			mods := append([]ServeStoreOption{WithPrefix("/public/")}, test.mods...)
			store, err := BuildServeStore(&writerSetupFailureLayout{}, baseURL, mods...)
			require.NoError(t, err)
			t.Cleanup(func() { _ = store.Close() })
			if test.want == nil {
				assert.Nil(t, store.statListDeletePrefix)
				return
			}
			require.NotNil(t, store.statListDeletePrefix)
			assert.Equal(t, *test.want, *store.statListDeletePrefix)
		})
	}
}

func TestServeStoreRegisterRejectsOverlappingDistinctPrefixes(t *testing.T) {
	baseURL, err := url.Parse("https://example.test")
	require.NoError(t, err)
	store, err := BuildServeStore(
		&writerSetupFailureLayout{},
		baseURL,
		WithPrefix("/blobs/"),
		WithStatListDeletePrefix("/blobs/management/"),
	)
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })
	registrations := 0

	err = store.Register(func(string, func(http.ResponseWriter, *http.Request)) { registrations++ })

	assert.ErrorContains(t, err, "overlaps")
	assert.Zero(t, registrations)
}

func TestServeStoreUploadDownload(t *testing.T) {
	dir := t.TempDir()
	loader, err := directory.OpenDir(dir)
	assert.NoError(t, err)
	if err != nil {
		return
	}
	mux := http.NewServeMux()

	baseURL, err := ktest.StartURL(mux)
	assert.NoError(t, err, "StartURL")
	if err != nil {
		return
	}

	store, err := BuildServeStore(mustHeaderLayout(t, WrapStreamingLoader(loader)), baseURL, WithPrefix("/blobs/"))
	assert.NoError(t, err, "BuildServeStore")
	if err != nil {
		return
	}
	assert.NoError(t, store.Register(mux.HandleFunc), "Register")
	expires := "Thu, 30 Jul 2026 20:00:00 GMT"

	uploadURL, _, err := store.UploadURL(
		Key("item"),
		WithUploadFilename("item.txt"),
		WithUploadContentType("text/plain"),
		WithUploadHeader("Cache-Control", "private, max-age=60"),
		WithUploadHeader("Content-Language", "en"),
		WithUploadHeader("Expires", expires),
	)
	assert.NoError(t, err, "UploadURL")
	if err != nil {
		return
	}
	requestHeaders := http.Header{"Content-Type": {"application/octet-stream"}}
	assert.NoError(t, doRequest(http.MethodPut, uploadURL, "hello world", requestHeaders), "upload")

	downloadURL, err := store.DownloadURL(Key("item"))
	assert.NoError(t, err, "DownloadURL")
	if err != nil {
		return
	}
	resp := fetch(t, downloadURL.String(), nil)
	assert.Equal(t, http.StatusOK, resp.status, "unexpected status")
	assert.Equal(t, "text/plain", resp.headers.Get("Content-Type"), "unexpected content-type")
	assert.Contains(t, resp.headers.Get("Content-Disposition"), "item.txt", "unexpected content-disposition")
	assert.Equal(t, "private, max-age=60", resp.headers.Get("Cache-Control"))
	assert.Equal(t, "en", resp.headers.Get("Content-Language"))
	assert.Equal(t, expires, resp.headers.Get("Expires"))
	assert.Equal(t, "hello world", string(resp.body), "unexpected body")

	rangeHeader := http.Header{}
	rangeHeader.Set("Range", "bytes=1-3")
	resp = fetch(t, downloadURL.String(), rangeHeader)
	assert.Equal(t, http.StatusPartialContent, resp.status, "unexpected range status")
	assert.Equal(t, "ell", string(resp.body), "unexpected range body")

	overrideURL, err := store.DownloadURL(
		Key("item"),
		WithDownloadFilename("override.bin"),
		WithDownloadContentType("application/octet-stream"),
		WithDownloadHeader("Cache-Control", "no-store"),
		WithDownloadHeader("X-Robots-Tag", "noindex, nofollow"),
	)
	assert.NoError(t, err, "DownloadURL override")
	if err != nil {
		return
	}
	resp = fetch(t, overrideURL.String(), nil)
	assert.Equal(t, "application/octet-stream", resp.headers.Get("Content-Type"), "unexpected override content-type")
	assert.Contains(t, resp.headers.Get("Content-Disposition"), "override.bin", "unexpected override content-disposition")
	assert.Equal(t, "no-store", resp.headers.Get("Cache-Control"))
	assert.Equal(t, "noindex, nofollow", resp.headers.Get("X-Robots-Tag"))
}

func TestServeStoreRejectsProviderSpecificMetadata(t *testing.T) {
	loader, err := directory.OpenDir(t.TempDir())
	require.NoError(t, err)
	baseURL, err := url.Parse("https://example.com")
	require.NoError(t, err)
	store, err := BuildServeStore(mustHeaderLayout(t, WrapStreamingLoader(loader)), baseURL)
	require.NoError(t, err)

	_, _, err = store.UploadURL(Key("item"), WithUploadHeader("X-Amz-Meta-Team", "storage"))

	assert.EqualError(t, err, `served upload does not support header "X-Amz-Meta-Team"`)
}

func TestScopedStorePrefixKeepsHierarchyComponentsOpaque(t *testing.T) {
	prefix, err := scopedStorePrefix("/blobs/", "app/name", "namespace/name")
	require.NoError(t, err)
	assert.Equal(t, "/blobs/app%2Fname/namespace%2Fname/", prefix)

	name, namespace, key, err := parseScopedKey(prefix+"key%2Fname", "/blobs/")
	require.NoError(t, err)
	assert.Equal(t, "app/name", name)
	assert.Equal(t, []string{"namespace/name"}, namespace)
	assert.Equal(t, "key/name", key)
}

func TestScopedStorePrefixRejectsEmptyHierarchyComponents(t *testing.T) {
	_, err := scopedStorePrefix("/blobs/", "", "namespace")
	require.EqualError(t, err, "workspace app name cannot be empty")

	_, err = scopedStorePrefix("/blobs/", "app", "namespace", "")
	require.EqualError(t, err, "workspace namespace component 1 cannot be empty")
}

func TestServeStoreStreamLayoutPayloadOnlyUploadDownload(t *testing.T) {
	raw := memoryLoaderTest()
	layout, err := NewStreamLayout(WrapStreamingLoader(raw))
	assert.NoError(t, err)
	if err != nil {
		return
	}
	mux := http.NewServeMux()
	baseURL, err := ktest.StartURL(mux)
	assert.NoError(t, err)
	if err != nil {
		return
	}
	store, err := NewServeStore(layout, mux.HandleFunc, baseURL, WithPrefix("/blobs/"))
	assert.NoError(t, err)
	if err != nil {
		return
	}

	uploadURL, uploadHeaders, err := store.UploadURL(Key("item"))
	assert.NoError(t, err)
	if err != nil {
		return
	}
	assert.NoError(t, doRequest(http.MethodPut, uploadURL, "payload", uploadHeaders))

	downloadURL, err := store.DownloadURL(Key("item"))
	assert.NoError(t, err)
	if err != nil {
		return
	}
	resp := fetch(t, downloadURL.String(), nil)
	assert.Equal(t, http.StatusOK, resp.status)
	assert.Equal(t, "payload", string(resp.body))

	_, err = store.Stat(Key("item"))
	assert.ErrorIs(t, err, ErrMetadataUnsupported)
}

func TestServeStoreWriterSetupFailureReturnsError(t *testing.T) {
	setupErr := fmt.Errorf("writer setup failed")
	layout := &writerSetupFailureLayout{err: setupErr}
	mux := http.NewServeMux()
	baseURL, err := ktest.StartURL(mux)
	assert.NoError(t, err)
	if err != nil {
		return
	}
	store, err := NewServeStore(layout, mux.HandleFunc, baseURL, WithPrefix("/blobs/"))
	assert.NoError(t, err)
	if err != nil {
		return
	}
	uploadURL, uploadHeaders, err := store.UploadURL(Key("item"))
	assert.NoError(t, err)
	if err != nil {
		return
	}

	err = doRequest(http.MethodPut, uploadURL, "payload", uploadHeaders)
	assert.Error(t, err)
}

func TestServeStoreStatHashesPayload(t *testing.T) {
	dir := t.TempDir()
	loader, err := directory.OpenDir(dir)
	assert.NoError(t, err)
	if err != nil {
		return
	}
	mux := http.NewServeMux()

	baseURL, err := ktest.StartURL(mux)
	assert.NoError(t, err, "StartURL")
	if err != nil {
		return
	}

	store, err := NewServeStore(mustHeaderLayout(t, WrapStreamingLoader(loader)), mux.HandleFunc, baseURL, WithPrefix("/blobs/"))
	assert.NoError(t, err, "NewServeStore")
	if err != nil {
		return
	}

	uploadURL, uploadHeaders, err := store.UploadURL(Key("item"), WithUploadFilename("item.txt"), WithUploadContentType("text/plain"))
	assert.NoError(t, err, "UploadURL")
	if err != nil {
		return
	}
	assert.NoError(t, doRequest(http.MethodPut, uploadURL, "hello world", uploadHeaders), "upload")

	stat, err := store.Stat(Key("item"))
	assert.NoError(t, err, "Stat")
	if err != nil {
		return
	}

	sum := sha256.Sum256([]byte("hello world"))
	assert.Equal(t, int64(len("hello world")), stat.Size)
	assert.False(t, stat.LastModified.IsZero())
	assert.Equal(t, Stat{
		Size:              int64(len("hello world")),
		LastModified:      stat.LastModified,
		Checksum:          base64.StdEncoding.EncodeToString(sum[:]),
		ChecksumAlgorithm: "sha256",
	}, stat)
}

func TestServeStoreListShowsBlobKeys(t *testing.T) {
	dir := t.TempDir()
	loader, err := directory.OpenDir(dir)
	assert.NoError(t, err)
	if err != nil {
		return
	}
	mux := http.NewServeMux()

	baseURL, err := ktest.StartURL(mux)
	assert.NoError(t, err, "StartURL")
	if err != nil {
		return
	}

	store, err := NewServeStore(mustHeaderLayout(t, WrapStreamingLoader(loader)), mux.HandleFunc, baseURL, WithPrefix("/blobs/"))
	assert.NoError(t, err, "NewServeStore")
	if err != nil {
		return
	}

	uploadURL, uploadHeaders, err := store.UploadURL(Key("item"), WithUploadFilename("item.txt"), WithUploadContentType("text/plain"))
	assert.NoError(t, err, "UploadURL")
	if err != nil {
		return
	}
	assert.NoError(t, doRequest(http.MethodPut, uploadURL, "hello world", uploadHeaders), "upload")

	list, err := store.List()
	assert.NoError(t, err)
	assert.Equal(t, []Descriptor{Key("item")}, list)
}

func TestServeStoreWithStoreOnlyMetadata(t *testing.T) {
	dir := t.TempDir()
	loader, err := directory.OpenDir(dir)
	assert.NoError(t, err)
	if err != nil {
		return
	}
	mux := http.NewServeMux()

	baseURL, err := ktest.StartURL(mux)
	assert.NoError(t, err, "StartURL")
	if err != nil {
		return
	}

	meta := &storeOnlyMetadata{}
	store, err := NewServeStore(mustSidecarLayout(t, WrapStreamingLoader(loader), meta), mux.HandleFunc, baseURL, WithPrefix("/blobs/"))
	assert.NoError(t, err, "NewServeStore")
	if err != nil {
		return
	}

	uploadURL, uploadHeaders, err := store.UploadURL(Key("item"), WithUploadFilename("item.txt"), WithUploadContentType("text/plain"))
	assert.NoError(t, err, "UploadURL")
	if err != nil {
		return
	}
	assert.NoError(t, doRequest(http.MethodPut, uploadURL, "hello world", uploadHeaders), "upload")

	raw, err := os.ReadFile(dir + "/item")
	assert.NoError(t, err)
	assert.Equal(t, "hello world", string(raw))

	stat, err := store.Stat(Key("item"))
	assert.NoError(t, err)
	if err != nil {
		return
	}
	sum := sha256.Sum256([]byte("hello world"))
	assert.Equal(t, Stat{
		Size:              int64(len("hello world")),
		LastModified:      stat.LastModified,
		Checksum:          base64.StdEncoding.EncodeToString(sum[:]),
		ChecksumAlgorithm: "sha256",
	}, stat)
	assert.False(t, stat.LastModified.IsZero())

	downloadURL, err := store.DownloadURL(Key("item"))
	assert.NoError(t, err)
	if err != nil {
		return
	}
	resp := fetch(t, downloadURL.String(), nil)
	assert.Equal(t, http.StatusOK, resp.status)
	assert.Equal(t, "text/plain", resp.headers.Get("Content-Type"))
	assert.Contains(t, resp.headers.Get("Content-Disposition"), "item.txt")
	assert.Equal(t, "hello world", string(resp.body))
}

func TestServeStoreSidecarDownloadIgnoresMissingMetadata(t *testing.T) {
	payload := memoryLoaderTest()
	metadata := config.OpenSimple(memoryLoaderTest(), marshal.Json)
	layout, err := NewSidecarLayout(WrapStreamingLoader(payload), metadata)
	assert.NoError(t, err)
	if err != nil {
		return
	}

	writer, err := payload.Writer(config.Key("item"))
	assert.NoError(t, err)
	if err != nil {
		return
	}
	_, err = io.WriteString(writer, "payload")
	assert.NoError(t, err)
	assert.NoError(t, writer.Commit())

	mux := http.NewServeMux()
	baseURL, err := ktest.StartURL(mux)
	assert.NoError(t, err)
	if err != nil {
		return
	}
	store, err := NewServeStore(layout, mux.HandleFunc, baseURL, WithPrefix("/blobs/"))
	assert.NoError(t, err)
	if err != nil {
		return
	}

	downloadURL, err := store.DownloadURL(Key("item"))
	assert.NoError(t, err)
	if err != nil {
		return
	}
	resp := fetch(t, downloadURL.String(), nil)
	assert.Equal(t, http.StatusOK, resp.status)
	assert.Equal(t, "payload", string(resp.body))

	_, err = store.Stat(Key("item"))
	assert.ErrorIs(t, err, os.ErrNotExist)
}

func TestServeWorkspaceWithStoreOnlyMetadata(t *testing.T) {
	raw := memoryWorkspaceTest()
	metaRaw := memoryWorkspaceTest()
	mux := http.NewServeMux()

	baseURL, err := ktest.StartURL(mux)
	assert.NoError(t, err, "StartURL")
	if err != nil {
		return
	}

	ws, err := BuildServeWorkspace(
		NewSidecarLayoutWorkspace(WrapLoaderWorkspace(raw), config.NewSimple(metaRaw, marshal.Json)),
		baseURL,
		WithPrefix("/blobs/"),
	)
	assert.NoError(t, err, "BuildServeWorkspace")
	if err != nil {
		return
	}
	assert.NoError(t, ws.Register(mux.HandleFunc), "Register")

	store, err := ws.Open("profiles", "one")
	assert.NoError(t, err)
	if err != nil {
		return
	}

	uploadURL, uploadHeaders, err := store.UploadURL(Key("avatar"), WithUploadFilename("one.txt"), WithUploadContentType("text/plain"))
	assert.NoError(t, err)
	if err != nil {
		return
	}
	assert.NoError(t, doRequest(http.MethodPut, uploadURL, "one", uploadHeaders))

	stat, err := store.Stat(Key("avatar"))
	assert.NoError(t, err)
	if err != nil {
		return
	}
	assert.Equal(t, int64(len("one")), stat.Size)
	assert.False(t, stat.LastModified.IsZero())

	downloadURL, err := store.DownloadURL(Key("avatar"))
	assert.NoError(t, err)
	if err != nil {
		return
	}
	resp := fetch(t, downloadURL.String(), nil)
	assert.Equal(t, http.StatusOK, resp.status)
	assert.Equal(t, "one", string(resp.body))
	assert.Equal(t, "text/plain", resp.headers.Get("Content-Type"))
	assert.Contains(t, resp.headers.Get("Content-Disposition"), "one.txt")
}

func TestServeWorkspaceSupportsDynamicNamespaces(t *testing.T) {
	raw := memoryWorkspaceTest()
	mux := http.NewServeMux()

	baseURL, err := ktest.StartURL(mux)
	assert.NoError(t, err, "StartURL")
	if err != nil {
		return
	}

	ws, err := NewServeWorkspace(
		NewHeaderLayoutWorkspace(WrapLoaderWorkspace(raw), nil),
		mux.HandleFunc,
		baseURL,
		WithPrefix("/blobs/"),
	)
	assert.NoError(t, err, "NewServeWorkspace")
	if err != nil {
		return
	}

	profileA, err := ws.Open("profiles", "one")
	assert.NoError(t, err, "Open profile one")
	if err != nil {
		return
	}
	profileB, err := ws.Open("profiles", "two")
	assert.NoError(t, err, "Open profile two")
	if err != nil {
		return
	}

	uploadA, uploadAHeaders, err := profileA.UploadURL(Key("avatar"), WithUploadFilename("one.txt"), WithUploadContentType("text/plain"))
	assert.NoError(t, err, "UploadURL one")
	if err != nil {
		return
	}
	assert.NoError(t, doRequest(http.MethodPut, uploadA, "one", uploadAHeaders), "upload one")

	uploadB, uploadBHeaders, err := profileB.UploadURL(Key("avatar"), WithUploadFilename("two.txt"), WithUploadContentType("text/plain"))
	assert.NoError(t, err, "UploadURL two")
	if err != nil {
		return
	}
	assert.NoError(t, doRequest(http.MethodPut, uploadB, "two", uploadBHeaders), "upload two")

	downloadA, err := profileA.DownloadURL(Key("avatar"))
	assert.NoError(t, err, "DownloadURL one")
	if err != nil {
		return
	}
	resp := fetch(t, downloadA.String(), nil)
	assert.Equal(t, http.StatusOK, resp.status, "unexpected status one")
	assert.Equal(t, "one", string(resp.body), "unexpected body one")
	assert.Contains(t, resp.headers.Get("Content-Disposition"), "one.txt", "unexpected disposition one")

	downloadB, err := profileB.DownloadURL(Key("avatar"))
	assert.NoError(t, err, "DownloadURL two")
	if err != nil {
		return
	}
	resp = fetch(t, downloadB.String(), nil)
	assert.Equal(t, http.StatusOK, resp.status, "unexpected status two")
	assert.Equal(t, "two", string(resp.body), "unexpected body two")
	assert.Contains(t, resp.headers.Get("Content-Disposition"), "two.txt", "unexpected disposition two")
}

func TestServeWorkspaceTokenCodecRejectsNamespaceTampering(t *testing.T) {
	raw := memoryWorkspaceTest()
	mux := http.NewServeMux()

	baseURL, err := ktest.StartURL(mux)
	assert.NoError(t, err, "StartURL")
	if err != nil {
		return
	}

	codec, err := NewTokenCodec(WithTokenRand(rand.New(rand.NewSource(26))))
	assert.NoError(t, err, "NewTokenCodec")
	if err != nil {
		return
	}

	ws, err := NewServeWorkspace(
		NewHeaderLayoutWorkspace(WrapLoaderWorkspace(raw), nil),
		mux.HandleFunc,
		baseURL,
		WithPrefix("/blobs/"),
		WithCodec(codec),
	)
	assert.NoError(t, err, "NewServeWorkspace")
	if err != nil {
		return
	}

	store, err := ws.Open("profiles", "one")
	assert.NoError(t, err, "Open profile one")
	if err != nil {
		return
	}

	uploadURL, uploadHeaders, err := store.UploadURL(Key("avatar"), WithUploadFilename("one.txt"), WithUploadContentType("text/plain"))
	assert.NoError(t, err, "UploadURL")
	if err != nil {
		return
	}
	assert.NoError(t, doRequest(http.MethodPut, uploadURL, "one", uploadHeaders), "upload")

	downloadURL, err := store.DownloadURL(Key("avatar"))
	assert.NoError(t, err, "DownloadURL")
	if err != nil {
		return
	}

	tamperedURL := *downloadURL
	tamperedURL.Path = strings.Replace(downloadURL.Path, "/one/", "/two/", 1)

	resp := fetch(t, tamperedURL.String(), nil)
	assert.Equal(t, http.StatusBadRequest, resp.status, "unexpected status")
	assert.NotEmpty(t, string(resp.body), "unexpected empty error")
}

func TestServeWorkspaceCloseLeavesOpenedStoresUsableButHandlersFailClosed(t *testing.T) {
	raw := memoryWorkspaceTest()
	mux := http.NewServeMux()

	baseURL, err := ktest.StartURL(mux)
	assert.NoError(t, err, "StartURL")
	if err != nil {
		return
	}

	ws, err := NewServeWorkspace(
		NewHeaderLayoutWorkspace(WrapLoaderWorkspace(raw), nil),
		mux.HandleFunc,
		baseURL,
		WithPrefix("/blobs/"),
	)
	assert.NoError(t, err, "NewServeWorkspace")
	if err != nil {
		return
	}

	store, err := ws.Open("profiles", "one")
	assert.NoError(t, err, "Open profile one")
	if err != nil {
		return
	}

	uploadURL, uploadHeaders, err := store.UploadURL(Key("avatar"), WithUploadFilename("one.txt"), WithUploadContentType("text/plain"))
	assert.NoError(t, err, "UploadURL")
	if err != nil {
		return
	}
	assert.NoError(t, doRequest(http.MethodPut, uploadURL, "one", uploadHeaders), "upload")

	downloadURL, err := store.DownloadURL(Key("avatar"))
	assert.NoError(t, err, "DownloadURL")
	if err != nil {
		return
	}

	assert.NoError(t, ws.Close(), "Close")

	list, err := store.List()
	assert.NoError(t, err)
	assert.Len(t, list, 1)

	stat, err := store.Stat(Key("avatar"))
	assert.NoError(t, err)
	assert.Equal(t, int64(3), stat.Size)

	_, err = ws.Open("profiles", "two")
	assert.ErrorIs(t, err, fs.ErrClosed)

	resp := fetch(t, downloadURL.String(), nil)
	assert.Equal(t, http.StatusInternalServerError, resp.status, "unexpected status")
	assert.Contains(t, string(resp.body), fs.ErrClosed.Error(), "unexpected handler error")

	assert.NoError(t, store.Delete(Key("avatar")))
	assert.NoError(t, store.Close())
}

func TestServeStoreDeleteKeepsSidecarMetadataWhenPayloadDeleteFails(t *testing.T) {
	raw := memoryLoaderTest()
	loader := &failingDeleteLoader{
		StreamLoader: WrapStreamingLoader(raw),
		err:          fmt.Errorf("delete failed"),
	}
	mux := http.NewServeMux()

	baseURL, err := ktest.StartURL(mux)
	assert.NoError(t, err, "StartURL")
	if err != nil {
		return
	}

	meta := &storeOnlyMetadata{}
	store, err := NewServeStore(
		mustSidecarLayout(t, loader, meta),
		mux.HandleFunc,
		baseURL,
		WithPrefix("/blobs/"),
	)
	assert.NoError(t, err, "NewServeStore")
	if err != nil {
		return
	}

	uploadURL, uploadHeaders, err := store.UploadURL(Key("avatar"), WithUploadFilename("one.txt"), WithUploadContentType("text/plain"))
	assert.NoError(t, err, "UploadURL")
	if err != nil {
		return
	}
	assert.NoError(t, doRequest(http.MethodPut, uploadURL, "one", uploadHeaders), "upload")

	err = store.Delete(Key("avatar"))
	assert.EqualError(t, err, "delete failed")
	_, ok := meta.values["avatar"]
	assert.True(t, ok, "sidecar metadata should remain when payload delete fails")

	stat, err := store.Stat(Key("avatar"))
	assert.NoError(t, err)
	assert.Equal(t, int64(len("one")), stat.Size)

	downloadURL, err := store.DownloadURL(Key("avatar"))
	assert.NoError(t, err)
	if err != nil {
		return
	}
	resp := fetch(t, downloadURL.String(), nil)
	assert.Equal(t, http.StatusOK, resp.status)
	assert.Equal(t, "one", string(resp.body))
	assert.Equal(t, "text/plain", resp.headers.Get("Content-Type"))
	assert.Contains(t, resp.headers.Get("Content-Disposition"), "one.txt")
}

func TestServeStoreTokenCodecIgnoresUnsignedQueryOverrides(t *testing.T) {
	dir := t.TempDir()
	loader, err := directory.OpenDir(dir)
	assert.NoError(t, err)
	if err != nil {
		return
	}

	mux := http.NewServeMux()
	baseURL, err := ktest.StartURL(mux)
	assert.NoError(t, err, "StartURL")
	if err != nil {
		return
	}

	rng := rand.New(rand.NewSource(6))
	codec, err := NewTokenCodec(WithTokenRand(rng))
	assert.NoError(t, err, "NewTokenCodec")
	if err != nil {
		return
	}

	store, err := NewServeStore(
		mustHeaderLayout(t, WrapStreamingLoader(loader)),
		mux.HandleFunc,
		baseURL,
		WithPrefix("/blobs/"),
		WithCodec(codec),
	)
	assert.NoError(t, err, "NewServeStore")
	if err != nil {
		return
	}

	uploadURL, uploadHeaders, err := store.UploadURL(Key("item"), WithUploadFilename("item.txt"), WithUploadContentType("text/plain"))
	assert.NoError(t, err, "UploadURL")
	if err != nil {
		return
	}
	assert.NoError(t, doRequest(http.MethodPut, uploadURL, "hello world", uploadHeaders), "upload")

	downloadURL, err := store.DownloadURL(Key("item"), WithDownloadFilename("signed.txt"), WithDownloadContentType("text/plain"))
	assert.NoError(t, err, "DownloadURL")
	if err != nil {
		return
	}

	query := downloadURL.Query()
	query.Set("filename", "unsigned.txt")
	query.Set("content-type", "application/octet-stream")
	query.Set("extra", "ignored")
	downloadURL.RawQuery = query.Encode()

	resp := fetch(t, downloadURL.String(), nil)
	assert.Equal(t, http.StatusOK, resp.status, "unexpected status")
	assert.Equal(t, "text/plain", resp.headers.Get("Content-Type"), "unexpected content-type")
	assert.Contains(t, resp.headers.Get("Content-Disposition"), "signed.txt", "unexpected content-disposition")
	assert.Equal(t, "hello world", string(resp.body), "unexpected body")
}

func TestServeStoreTokenCodecRejectsMissingTokenWithUnsignedQueryOverrides(t *testing.T) {
	dir := t.TempDir()
	loader, err := directory.OpenDir(dir)
	assert.NoError(t, err)
	if err != nil {
		return
	}

	mux := http.NewServeMux()
	baseURL, err := ktest.StartURL(mux)
	assert.NoError(t, err, "StartURL")
	if err != nil {
		return
	}

	rng := rand.New(rand.NewSource(16))
	codec, err := NewTokenCodec(WithTokenRand(rng))
	assert.NoError(t, err, "NewTokenCodec")
	if err != nil {
		return
	}

	store, err := NewServeStore(
		mustHeaderLayout(t, WrapStreamingLoader(loader)),
		mux.HandleFunc,
		baseURL,
		WithPrefix("/blobs/"),
		WithCodec(codec),
	)
	assert.NoError(t, err, "NewServeStore")
	if err != nil {
		return
	}

	uploadURL, uploadHeaders, err := store.UploadURL(Key("item"), WithUploadFilename("item.txt"), WithUploadContentType("text/plain"))
	assert.NoError(t, err, "UploadURL")
	if err != nil {
		return
	}
	assert.NoError(t, doRequest(http.MethodPut, uploadURL, "hello world", uploadHeaders), "upload")

	downloadURL, err := store.DownloadURL(Key("item"), WithDownloadFilename("signed.txt"), WithDownloadContentType("text/plain"))
	assert.NoError(t, err, "DownloadURL")
	if err != nil {
		return
	}

	query := downloadURL.Query()
	query.Del("token")
	query.Set("filename", "unsigned.txt")
	query.Set("content-type", "application/octet-stream")
	downloadURL.RawQuery = query.Encode()

	resp := fetch(t, downloadURL.String(), nil)
	assert.Equal(t, http.StatusBadRequest, resp.status, "unexpected status")
}

func TestServeStoreTokenParamsCodecBindsClearPathKey(t *testing.T) {
	dir := t.TempDir()
	loader, err := directory.OpenDir(dir)
	assert.NoError(t, err)
	if err != nil {
		return
	}

	mux := http.NewServeMux()
	baseURL, err := ktest.StartURL(mux)
	assert.NoError(t, err, "StartURL")
	if err != nil {
		return
	}

	rng := rand.New(rand.NewSource(7))
	codec, err := NewTokenParamsCodec(rng, "token")
	assert.NoError(t, err, "NewTokenParamsCodec")
	if err != nil {
		return
	}

	store, err := NewServeStore(
		mustHeaderLayout(t, WrapStreamingLoader(loader)),
		mux.HandleFunc,
		baseURL,
		WithPrefix("/blobs/"),
		WithCodec(codec),
	)
	assert.NoError(t, err, "NewServeStore")
	if err != nil {
		return
	}

	uploadURL, uploadHeaders, err := store.UploadURL(Key("item"), WithUploadFilename("item.txt"), WithUploadContentType("text/plain"))
	assert.NoError(t, err, "UploadURL")
	if err != nil {
		return
	}
	assert.NoError(t, doRequest(http.MethodPut, uploadURL, "hello world", uploadHeaders), "upload")

	downloadURL, err := store.DownloadURL(Key("item"), WithDownloadFilename("signed.txt"), WithDownloadContentType("text/plain"))
	assert.NoError(t, err, "DownloadURL")
	if err != nil {
		return
	}

	tamperedURL := *downloadURL
	tamperedURL.Path = "/blobs/other"

	resp := fetch(t, tamperedURL.String(), nil)
	assert.Equal(t, http.StatusBadRequest, resp.status, "unexpected status")
	assert.NotEmpty(t, string(resp.body), "unexpected empty error")
}

func TestServeStoreTokenCodecBindsTransferOperation(t *testing.T) {
	dir := t.TempDir()
	loader, err := directory.OpenDir(dir)
	assert.NoError(t, err)
	if err != nil {
		return
	}

	mux := http.NewServeMux()
	baseURL, err := ktest.StartURL(mux)
	assert.NoError(t, err, "StartURL")
	if err != nil {
		return
	}

	rng := rand.New(rand.NewSource(27))
	codec, err := NewTokenCodec(WithTokenRand(rng))
	assert.NoError(t, err, "NewTokenCodec")
	if err != nil {
		return
	}

	store, err := NewServeStore(
		mustHeaderLayout(t, WrapStreamingLoader(loader)),
		mux.HandleFunc,
		baseURL,
		WithPrefix("/blobs/"),
		WithCodec(codec),
	)
	assert.NoError(t, err, "NewServeStore")
	if err != nil {
		return
	}

	uploadURL, uploadHeaders, err := store.UploadURL(Key("item"), WithUploadFilename("item.txt"), WithUploadContentType("text/plain"))
	assert.NoError(t, err, "UploadURL")
	if err != nil {
		return
	}
	assert.NoError(t, doRequest(http.MethodPut, uploadURL, "hello world", uploadHeaders), "upload")

	downloadURL, err := store.DownloadURL(Key("item"))
	assert.NoError(t, err, "DownloadURL")
	if err != nil {
		return
	}

	var status int
	err = protocol.Do(http.MethodPut, downloadURL.String(), func(url string, resp *http.Response, err error) error {
		if err != nil {
			return err
		}
		status = resp.StatusCode
		return nil
	}, protocol.WithContent(strings.NewReader("bad payload")))
	assert.NoError(t, err, "PUT read URL")
	assert.Equal(t, http.StatusBadRequest, status)

	err = protocol.Do(http.MethodGet, uploadURL.String(), func(url string, resp *http.Response, err error) error {
		if err != nil {
			return err
		}
		status = resp.StatusCode
		return nil
	})
	assert.NoError(t, err, "GET write URL")
	assert.Equal(t, http.StatusBadRequest, status)
}

func TestServeStoreTokenParamsCodecRejectsMissingToken(t *testing.T) {
	dir := t.TempDir()
	loader, err := directory.OpenDir(dir)
	assert.NoError(t, err)
	if err != nil {
		return
	}

	mux := http.NewServeMux()
	baseURL, err := ktest.StartURL(mux)
	assert.NoError(t, err, "StartURL")
	if err != nil {
		return
	}

	rng := rand.New(rand.NewSource(17))
	codec, err := NewTokenParamsCodec(rng, "token")
	assert.NoError(t, err, "NewTokenParamsCodec")
	if err != nil {
		return
	}

	store, err := NewServeStore(
		mustHeaderLayout(t, WrapStreamingLoader(loader)),
		mux.HandleFunc,
		baseURL,
		WithPrefix("/blobs/"),
		WithCodec(codec),
	)
	assert.NoError(t, err, "NewServeStore")
	if err != nil {
		return
	}

	uploadURL, uploadHeaders, err := store.UploadURL(Key("item"), WithUploadFilename("item.txt"), WithUploadContentType("text/plain"))
	assert.NoError(t, err, "UploadURL")
	if err != nil {
		return
	}
	assert.NoError(t, doRequest(http.MethodPut, uploadURL, "hello world", uploadHeaders), "upload")

	downloadURL, err := store.DownloadURL(Key("item"), WithDownloadFilename("signed.txt"), WithDownloadContentType("text/plain"))
	assert.NoError(t, err, "DownloadURL")
	if err != nil {
		return
	}

	query := downloadURL.Query()
	query.Del("token")
	downloadURL.RawQuery = query.Encode()

	resp := fetch(t, downloadURL.String(), nil)
	assert.Equal(t, http.StatusBadRequest, resp.status, "unexpected status")
}

func ExampleServeStore() {
	dir, err := os.MkdirTemp("", "blob-serve")
	if err != nil {
		return
	}
	defer os.RemoveAll(dir)

	loader, err := directory.OpenDir(dir)
	if err != nil {
		return
	}

	mux := http.NewServeMux()
	server := httptest.NewServer(mux)
	defer server.Close()
	baseURL, err := url.Parse(server.URL)
	if err != nil {
		return
	}

	codec, err := NewTokenCodec(WithTokenRand(srand.Default))
	if err != nil {
		return
	}
	// Note:
	// WithTokenRand generates a fresh key at process start, and uses random
	// nonces per URL. Old URLs remain valid as long as the key stays the same,
	// so restarting without a persisted key will invalidate old URLs.

	layout, err := NewHeaderLayout(WrapStreamingLoader(loader), nil)
	if err != nil {
		return
	}
	_, _ = NewServeStore(layout, mux.HandleFunc, baseURL, WithPrefix("/blobs/"), WithCodec(codec))
	// No output: example is for documentation.
}

func ExampleServeStore_deterministicEncryption() {
	dir, err := os.MkdirTemp("", "blob-serve")
	if err != nil {
		return
	}
	defer os.RemoveAll(dir)

	loader, err := directory.OpenDir(dir)
	if err != nil {
		return
	}

	mux := http.NewServeMux()
	server := httptest.NewServer(mux)
	defer server.Close()
	baseURL, err := url.Parse(server.URL)
	if err != nil {
		return
	}

	// Deterministic encryption + persisted key example for stable URLs.
	flags := DefaultTokenCodecFlags()
	flags.Deterministic = true
	// flags.Register(flagSet, "blob-") // In production, register and parse flags.

	codec, err := NewTokenCodec(
		WithTokenRand(srand.Default),
		WithTokenFlags(flags),
	)
	if err != nil {
		return
	}

	layout, err := NewHeaderLayout(WrapStreamingLoader(loader), nil)
	if err != nil {
		return
	}
	_, _ = NewServeStore(layout, mux.HandleFunc, baseURL, WithPrefix("/blobs/"), WithCodec(codec))
	// No output: example is for documentation.
}

func TestTokenCodecPathOnlyRoundTrip(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	enc, err := BuildTokenEncoder(rng)
	assert.NoError(t, err)
	if err != nil {
		return
	}
	pathCodec, err := NewTokenPathCodec(nil, WithEncoder(enc))
	assert.NoError(t, err)
	if err != nil {
		return
	}
	codec, err := NewTokenCodec(WithTokenPathCodec(pathCodec))
	assert.NoError(t, err)
	if err != nil {
		return
	}

	params := url.Values{}
	params.Set("filename", "report.pdf")
	params.Set("content-type", "application/pdf")
	params.Set("custom", "value")

	encodedKey, encodedParams, err := codec.Encode("key/with spaces", params)
	assert.NoError(t, err)
	assert.Empty(t, encodedParams)

	decodedKey, decodedParams, err := codec.Decode(encodedKey, encodedParams)
	assert.NoError(t, err)
	assert.Equal(t, "key/with spaces", decodedKey)
	assert.Equal(t, params, decodedParams)
}

func TestTokenCodecPathOnlyKeepsQueryParams(t *testing.T) {
	rng := rand.New(rand.NewSource(2))
	enc, err := BuildTokenEncoder(rng)
	assert.NoError(t, err)
	if err != nil {
		return
	}
	pathCodec, err := NewTokenPathCodec(nil, WithEncoder(enc))
	assert.NoError(t, err)
	if err != nil {
		return
	}
	codec, err := NewTokenCodec(WithTokenPathCodec(pathCodec))
	assert.NoError(t, err)
	if err != nil {
		return
	}

	params := url.Values{}
	params.Set("filename", "report.pdf")

	encodedKey, _, err := codec.Encode("key", params)
	assert.NoError(t, err)

	extra := url.Values{"extra": []string{"1"}}
	decodedKey, decodedParams, err := codec.Decode(encodedKey, extra)
	assert.NoError(t, err)
	assert.Equal(t, "key", decodedKey)
	assert.Equal(t, "1", decodedParams.Get("extra"))
}

func TestTokenCodecPathOnlyDeterministicEncryption(t *testing.T) {
	rng := rand.New(rand.NewSource(3))
	enc, err := BuildTokenEncoder(rng, WithEncoderSetters(
		token.WithDeterministicEncryption(),
		token.WithGeneratedSymmetricKey(0),
	))
	assert.NoError(t, err)
	if err != nil {
		return
	}
	pathCodec, err := NewTokenPathCodec(nil, WithEncoder(enc))
	assert.NoError(t, err)
	if err != nil {
		return
	}
	codec, err := NewTokenCodec(WithTokenPathCodec(pathCodec))
	assert.NoError(t, err)
	if err != nil {
		return
	}

	params := url.Values{}
	params.Set("x", "1")

	encodedKey1, encodedParams1, err := codec.Encode("key", params)
	assert.NoError(t, err)
	encodedKey2, encodedParams2, err := codec.Encode("key", params)
	assert.NoError(t, err)

	assert.Equal(t, encodedKey1, encodedKey2)
	assert.Equal(t, encodedParams1, encodedParams2)
}

func TestTokenPathPayloadDeterministic(t *testing.T) {
	params := url.Values{}
	params.Set("b", "2")
	params.Add("a", "1")
	params.Add("a", "0")

	payload := tokenKeyParamsPayload{
		Key:    "key",
		Params: encodeTokenParams(params),
	}
	raw1, err := marshal.Json.Marshal(payload)
	assert.NoError(t, err)
	raw2, err := marshal.Json.Marshal(payload)
	assert.NoError(t, err)
	assert.Equal(t, raw1, raw2)
}

func TestTokenEncoderDeterministic(t *testing.T) {
	enc, err := BuildTokenEncoder(
		rand.New(rand.NewSource(4)),
		WithEncoderSetters(
			token.WithDeterministicEncryption(),
			token.WithGeneratedSymmetricKey(0),
		),
	)
	assert.NoError(t, err)
	if err != nil {
		return
	}
	data := []byte("payload")
	encoded1, err := enc.Encode(data)
	assert.NoError(t, err)
	encoded2, err := enc.Encode(data)
	assert.NoError(t, err)
	assert.Equal(t, encoded1, encoded2)
}

func TestTokenEncoderExplicitAESSIVGeneratedKeyOrdering(t *testing.T) {
	enc, err := BuildTokenEncoder(
		rand.New(rand.NewSource(5)),
		WithEncoderSetters(
			token.WithAlgorithm(token.AESSIV),
			token.WithGeneratedSymmetricKey(0),
		),
	)
	require.NoError(t, err)

	encoded1, err := enc.Encode([]byte("payload"))
	require.NoError(t, err)
	encoded2, err := enc.Encode([]byte("payload"))
	require.NoError(t, err)
	assert.Equal(t, encoded1, encoded2)
}

func doRequest(method string, u *url.URL, body string, headers ...http.Header) error {
	var mods []krequest.Modifier
	for _, header := range headers {
		for name, values := range header {
			for _, value := range values {
				mods = append(mods, krequest.AddHeader(name, value))
			}
		}
	}
	var status int
	err := protocol.Do(method, u.String(), func(url string, resp *http.Response, err error) error {
		if err != nil {
			return err
		}
		status = resp.StatusCode
		return nil
	}, protocol.WithContent(strings.NewReader(body)), protocol.WithRequestOptions(mods...))
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return fmt.Errorf("unexpected status: %d", status)
	}
	return nil
}

type fetchResponse struct {
	status  int
	headers http.Header
	body    []byte
}

func fetch(t *testing.T, url string, header http.Header) fetchResponse {
	t.Helper()
	result := fetchResponse{}
	mods := make([]krequest.Modifier, 0, len(header))
	for key, values := range header {
		for _, value := range values {
			mods = append(mods, krequest.AddHeader(key, value))
		}
	}
	err := protocol.Do(http.MethodGet, url, func(url string, resp *http.Response, err error) error {
		if err != nil {
			return err
		}
		result.status = resp.StatusCode
		result.headers = resp.Header.Clone()
		result.body, err = io.ReadAll(resp.Body)
		return err
	}, protocol.WithRequestOptions(mods...))
	assert.NoError(t, err, "do request")
	return result
}
