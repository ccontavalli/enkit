package cryptstore

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/ccontavalli/enkit/lib/config"
	"github.com/ccontavalli/enkit/lib/config/blob"
	"github.com/ccontavalli/enkit/lib/config/directory"
	"github.com/ccontavalli/enkit/lib/khttp/ktest"
	"github.com/ccontavalli/enkit/lib/token"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type testStoreOnlyMetadata struct {
	values map[string][]byte
}

func (m *testStoreOnlyMetadata) List(mods ...config.ListModifier) ([]config.Descriptor, error) {
	descs := make([]config.Descriptor, 0, len(m.values))
	for key := range m.values {
		descs = append(descs, config.Key(key))
	}
	return descs, nil
}

func (m *testStoreOnlyMetadata) Marshal(desc config.Descriptor, value interface{}) (config.Descriptor, error) {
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

func (m *testStoreOnlyMetadata) Unmarshal(desc config.Descriptor, value interface{}) (config.Descriptor, error) {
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

func (m *testStoreOnlyMetadata) Delete(desc config.Descriptor) error {
	if m.values != nil {
		delete(m.values, desc.Key())
	}
	return nil
}

func (m *testStoreOnlyMetadata) Close() error { return nil }

func mustStreamEncoder(t *testing.T) token.StreamEncoder {
	t.Helper()
	keyset, err := token.GenerateStreamingKeyset(token.DefaultStreamKeyTemplate())
	require.NoError(t, err)
	encoder, err := token.NewStreamingEncoderFromKeyset(keyset)
	require.NoError(t, err)
	return encoder
}

func TestStreamLoaderWrapEncryptsAtRest(t *testing.T) {
	raw := memoryLoaderTest(t)
	wrapped, err := NewStreamLoader(blob.WrapStreamingLoader(raw), WithStreamEncoder(mustStreamEncoder(t)))
	require.NoError(t, err)

	writer, err := wrapped.Writer("a/b")
	require.NoError(t, err)
	_, err = writer.Write([]byte("top-secret"))
	require.NoError(t, err)
	require.NoError(t, writer.Commit())

	_, stored, err := raw.Read(config.Key("a/b"))
	require.NoError(t, err)
	assert.NotContains(t, string(stored), "top-secret")

	reader, err := wrapped.Reader("a/b")
	require.NoError(t, err)
	plain, err := io.ReadAll(reader)
	require.NoError(t, err)
	require.NoError(t, reader.Close())
	assert.Equal(t, "top-secret", string(plain))
}

func TestEncryptedStreamLayoutAbortPreservesExistingObject(t *testing.T) {
	raw := memoryLoaderTest(t)
	encrypted, err := NewStreamLoader(blob.WrapStreamingLoader(raw), WithStreamEncoder(mustStreamEncoder(t)))
	require.NoError(t, err)
	layout, err := blob.NewStreamLayout(encrypted)
	require.NoError(t, err)

	initial, err := layout.Writer("item")
	require.NoError(t, err)
	_, err = initial.Payload().Write([]byte("original"))
	require.NoError(t, err)
	require.NoError(t, initial.Commit())

	replacement, err := layout.Writer("item")
	require.NoError(t, err)
	_, err = replacement.Payload().Write([]byte("replacement"))
	require.NoError(t, err)
	require.NoError(t, replacement.Abort())

	reader, err := layout.Reader("item")
	require.NoError(t, err)
	data, err := io.ReadAll(reader.Payload())
	require.NoError(t, err)
	require.NoError(t, reader.Close())
	assert.Equal(t, "original", string(data))
}

func TestStreamLoaderWrapPreservesListWithCustomKeyCodec(t *testing.T) {
	raw := memoryLoaderTest(t)
	wrapped, err := NewStreamLoader(blob.WrapStreamingLoader(raw), WithKeyCodec(reverseKeyCodec{}), WithStreamEncoder(mustStreamEncoder(t)))
	require.NoError(t, err)

	for _, key := range []string{"a", "b", "c"} {
		writer, err := wrapped.Writer(key)
		require.NoError(t, err)
		_, err = writer.Write([]byte("payload-" + key))
		require.NoError(t, err)
		require.NoError(t, writer.Commit())
	}

	keys, err := wrapped.List(config.WithStartFrom(config.Key("b")), config.WithLimit(1))
	require.NoError(t, err)
	assert.Equal(t, []string{"b"}, keys)
}

func TestStreamWorkspaceWrapOpensEncryptedNamespaces(t *testing.T) {
	raw := blob.WrapLoaderWorkspace(memoryWorkspaceTest(t))
	wrapped, err := NewStreamWorkspace(raw, WithStreamEncoder(mustStreamEncoder(t)))
	require.NoError(t, err)

	loader, err := wrapped.Open("profiles", "1234")
	require.NoError(t, err)

	writer, err := loader.Writer("avatar")
	require.NoError(t, err)
	_, err = writer.Write([]byte("profile-bytes"))
	require.NoError(t, err)
	require.NoError(t, writer.Commit())

	reader, err := loader.Reader("avatar")
	require.NoError(t, err)
	plain, err := io.ReadAll(reader)
	require.NoError(t, err)
	require.NoError(t, reader.Close())
	assert.Equal(t, "profile-bytes", string(plain))
}

func TestServeStoreWithEncryptedStreamLoader(t *testing.T) {
	dir := t.TempDir()
	raw, err := directory.OpenDir(dir)
	require.NoError(t, err)

	payload, err := NewStreamLoader(blob.WrapStreamingLoader(raw), WithStreamEncoder(mustStreamEncoder(t)))
	require.NoError(t, err)

	mux := http.NewServeMux()
	baseURL, err := ktest.StartURL(mux)
	require.NoError(t, err)

	layout, err := blob.NewSidecarLayout(payload, &testStoreOnlyMetadata{})
	require.NoError(t, err)
	store, err := blob.NewServeStore(layout, mux.HandleFunc, baseURL, blob.WithPrefix("/blobs/"))
	require.NoError(t, err)

	uploadURL, uploadHeaders, err := store.UploadURL(blob.Key("item"), blob.WithUploadFilename("item.txt"), blob.WithUploadContentType("text/plain"))
	require.NoError(t, err)
	require.NoError(t, doRequest(http.MethodPut, uploadURL, "hello world", uploadHeaders))

	_, stored, err := raw.Read(config.Key("item"))
	require.NoError(t, err)
	assert.NotContains(t, string(stored), "hello world")

	downloadURL, err := store.DownloadURL(blob.Key("item"))
	require.NoError(t, err)
	resp, err := http.Get(downloadURL.String())
	require.NoError(t, err)
	defer resp.Body.Close()
	plain, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, "hello world", string(plain))
}

func TestHeaderLayoutWithPayloadCodecKeepsMetadataHeaderCleartext(t *testing.T) {
	dir := t.TempDir()
	raw, err := directory.OpenDir(dir)
	require.NoError(t, err)

	codec, err := NewPayloadCodec(WithStreamEncoder(mustStreamEncoder(t)))
	require.NoError(t, err)
	layout, err := blob.NewHeaderLayout(blob.WrapStreamingLoader(raw), codec)
	require.NoError(t, err)

	mux := http.NewServeMux()
	baseURL, err := ktest.StartURL(mux)
	require.NoError(t, err)
	store, err := blob.NewServeStore(layout, mux.HandleFunc, baseURL, blob.WithPrefix("/blobs/"))
	require.NoError(t, err)

	uploadURL, uploadHeaders, err := store.UploadURL(blob.Key("item"), blob.WithUploadFilename("item.txt"), blob.WithUploadContentType("text/plain"))
	require.NoError(t, err)
	require.NoError(t, doRequest(http.MethodPut, uploadURL, "hello world", uploadHeaders))

	_, stored, err := raw.Read(config.Key("item"))
	require.NoError(t, err)
	assert.Contains(t, string(stored[:16]), "ENKTBLOB")
	assert.NotContains(t, string(stored), "hello world")

	downloadURL, err := store.DownloadURL(blob.Key("item"))
	require.NoError(t, err)
	resp, err := http.Get(downloadURL.String())
	require.NoError(t, err)
	defer resp.Body.Close()
	plain, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, "hello world", string(plain))
	assert.Equal(t, "text/plain", resp.Header.Get("Content-Type"))
	assert.Contains(t, resp.Header.Get("Content-Disposition"), "item.txt")
}

func doRequest(method string, target *url.URL, body string, headers ...http.Header) error {
	req, err := http.NewRequest(method, target.String(), strings.NewReader(body))
	if err != nil {
		return err
	}
	for _, header := range headers {
		for name, values := range header {
			req.Header[name] = append([]string(nil), values...)
		}
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("unexpected status: %d", resp.StatusCode)
	}
	return nil
}

func TestWrapStreamLoaderReturnsErrorInsteadOfPanicking(t *testing.T) {
	wrapped, err := WrapStreamLoader(nil, WithStreamEncoder(mustStreamEncoder(t)))
	require.Error(t, err)
	assert.Nil(t, wrapped)
}

func TestWrapStreamWorkspaceReturnsErrorInsteadOfPanicking(t *testing.T) {
	wrapped, err := WrapStreamWorkspace(nil, WithStreamEncoder(mustStreamEncoder(t)))
	require.Error(t, err)
	assert.Nil(t, wrapped)
}
