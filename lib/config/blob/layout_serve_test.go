package blob

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ccontavalli/enkit/lib/config"
	"github.com/ccontavalli/enkit/lib/config/directory"
	"github.com/ccontavalli/enkit/lib/config/marshal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewLayoutServeWorkspaceHeaderUploadDownload(t *testing.T) {
	mux := http.NewServeMux()
	server := httptest.NewServer(mux)
	defer server.Close()

	baseURL := mustParseURL(t, server.URL)
	workspace, err := NewLayoutServeWorkspace(
		mux.HandleFunc,
		baseURL,
		WithLayoutServePayloadWorkspace(WrapLoaderWorkspace(memoryWorkspaceTest())),
	)
	require.NoError(t, err)
	defer workspace.Close()

	store, err := workspace.Open("app", "ns")
	require.NoError(t, err)

	upload, uploadHeaders, err := store.UploadURL(Key("report.txt"), WithUploadContentType("text/plain"))
	require.NoError(t, err)
	resp, err := http.DefaultClient.Do(mustRequest(t, http.MethodPut, upload.String(), strings.NewReader("hello blob"), uploadHeaders))
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.NoError(t, resp.Body.Close())

	download, err := store.DownloadURL(Key("report.txt"))
	require.NoError(t, err)
	resp, err = http.Get(download.String())
	require.NoError(t, err)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, "hello blob", string(body))
	assert.Equal(t, "text/plain", resp.Header.Get("Content-Type"))
}

func TestNewLayoutServeWorkspaceSidecarUsesMetadataNamespace(t *testing.T) {
	payloadRaw := memoryWorkspaceTest()
	metadataRaw := memoryWorkspaceTest()
	metadata := config.NewSimple(metadataRaw, marshal.Json)

	mux := http.NewServeMux()
	server := httptest.NewServer(mux)
	defer server.Close()

	workspace, err := NewLayoutServeWorkspace(
		mux.HandleFunc,
		mustParseURL(t, server.URL),
		WithLayoutServeLayout(ServeLayoutSidecar),
		WithLayoutServePayloadWorkspace(WrapLoaderWorkspace(payloadRaw)),
		WithLayoutServeMetadataWorkspace(metadata),
	)
	require.NoError(t, err)
	defer workspace.Close()

	store, err := workspace.Open("app")
	require.NoError(t, err)
	upload, uploadHeaders, err := store.UploadURL(Key("sidecar.txt"), WithUploadContentType("text/plain"))
	require.NoError(t, err)
	resp, err := http.DefaultClient.Do(mustRequest(t, http.MethodPut, upload.String(), strings.NewReader("with metadata"), uploadHeaders))
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.NoError(t, resp.Body.Close())

	stat, err := store.Stat(Key("sidecar.txt"))
	require.NoError(t, err)
	assert.Equal(t, int64(len("with metadata")), stat.Size)

	payload, err := payloadRaw.Open("app")
	require.NoError(t, err)
	keys, err := payload.List()
	require.NoError(t, err)
	assert.Equal(t, []string{"sidecar.txt"}, keys)

	metadataStore, err := metadata.Open("app", DefaultLayoutServeSidecarMetadataNamespace)
	require.NoError(t, err)
	var state serveObjectMetadata
	_, err = metadataStore.Unmarshal(Key("sidecar.txt"), &state)
	require.NoError(t, err)
	assert.Equal(t, int64(len("with metadata")), state.Stat.Size)

	rootMetadata, err := metadata.Open("app")
	require.NoError(t, err)
	_, err = rootMetadata.Unmarshal(Key("sidecar.txt"), &state)
	assert.Error(t, err)
}

func TestNewLayoutServeWorkspaceRequiresPayloadOrObjectWorkspace(t *testing.T) {
	_, err := NewLayoutServeWorkspace(
		func(string, func(http.ResponseWriter, *http.Request)) {},
		mustParseURL(t, "http://example.com"),
	)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "payload workspace is required")
}

func TestNewLayoutServeWorkspaceStatListDeleteRegistration(t *testing.T) {
	tests := []struct {
		name string
		mods []LayoutServeOption
		want []string
	}{
		{name: "disabled by default", want: []string{"/public/"}},
		{name: "common prefix", mods: []LayoutServeOption{WithLayoutServeStatListDelete(true)}, want: []string{"/public/"}},
		{name: "custom prefix", mods: []LayoutServeOption{WithLayoutServeStatListDeletePrefix("/management/")}, want: []string{"/public/", "/management/"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var registered []string
			mods := []LayoutServeOption{
				WithLayoutServePrefix("/public/"),
				WithLayoutServeObjectWorkspace(NewHeaderLayoutWorkspace(WrapLoaderWorkspace(memoryWorkspaceTest()), nil)),
			}
			mods = append(mods, test.mods...)

			workspace, err := NewLayoutServeWorkspace(
				func(prefix string, _ func(http.ResponseWriter, *http.Request)) {
					registered = append(registered, prefix)
				},
				mustParseURL(t, "https://example.test"),
				mods...,
			)

			require.NoError(t, err)
			t.Cleanup(func() { _ = workspace.Close() })
			assert.Equal(t, test.want, registered)
		})
	}
}

func ExampleNewLayoutServeWorkspace() {
	mux := http.NewServeMux()
	server := httptest.NewServer(mux)
	defer server.Close()

	baseURL, err := url.Parse(server.URL)
	if err != nil {
		panic(err)
	}
	workspace, err := NewLayoutServeWorkspace(
		mux.HandleFunc,
		baseURL,
		WithLayoutServePayloadWorkspace(WrapLoaderWorkspace(memoryWorkspaceTest())),
	)
	if err != nil {
		panic(err)
	}
	defer workspace.Close()

	store, err := workspace.Open("app", "reports")
	if err != nil {
		panic(err)
	}
	upload, uploadHeaders, err := store.UploadURL(Key("summary.txt"), WithUploadContentType("text/plain"))
	if err != nil {
		panic(err)
	}
	req, err := http.NewRequest(http.MethodPut, upload.String(), strings.NewReader("hello header"))
	if err != nil {
		panic(err)
	}
	req.Header = uploadHeaders
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		panic(err)
	}
	if err := resp.Body.Close(); err != nil {
		panic(err)
	}

	download, err := store.DownloadURL(Key("summary.txt"))
	if err != nil {
		panic(err)
	}
	resp, err = http.Get(download.String())
	if err != nil {
		panic(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		panic(err)
	}

	fmt.Println("payload:", string(body))
	fmt.Println("content type:", resp.Header.Get("Content-Type"))

	// Output:
	// payload: hello header
	// content type: text/plain
}

func ExampleWrapLoaderWorkspace() {
	root, err := os.MkdirTemp("", "blob-streams")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(root)

	workspace := WrapLoaderWorkspace(directory.New(root))
	defer workspace.Close()
	loader, err := workspace.Open("gallery", "photos", "originals")
	if err != nil {
		panic(err)
	}
	defer loader.Close()
	writer, err := loader.Writer("2026/trip/photo.jpg")
	if err != nil {
		panic(err)
	}
	if _, err := writer.Write([]byte("image")); err != nil {
		_ = writer.Abort()
		panic(err)
	}
	if err := writer.Commit(); err != nil {
		panic(err)
	}

	keys, err := loader.List()
	if err != nil {
		panic(err)
	}
	entries, err := os.ReadDir(filepath.Join(root, "gallery", "photos", "originals"))
	if err != nil {
		panic(err)
	}
	fmt.Println("logical:", keys[0])
	fmt.Println("physical:", entries[0].Name())

	// Output:
	// logical: 2026/trip/photo.jpg
	// physical: 2026%2Ftrip%2Fphoto.jpg
}

func ExampleNewLayoutServeWorkspace_sidecar() {
	mux := http.NewServeMux()
	server := httptest.NewServer(mux)
	defer server.Close()

	baseURL, err := url.Parse(server.URL)
	if err != nil {
		panic(err)
	}
	payload := memoryWorkspaceTest()
	metadata := config.NewSimple(memoryWorkspaceTest(), marshal.Json)
	workspace, err := NewLayoutServeWorkspace(
		mux.HandleFunc,
		baseURL,
		WithLayoutServeLayout(ServeLayoutSidecar),
		WithLayoutServePayloadWorkspace(WrapLoaderWorkspace(payload)),
		WithLayoutServeMetadataWorkspace(metadata),
	)
	if err != nil {
		panic(err)
	}
	defer workspace.Close()

	store, err := workspace.Open("app")
	if err != nil {
		panic(err)
	}
	upload, uploadHeaders, err := store.UploadURL(Key("sidecar.txt"), WithUploadContentType("text/plain"))
	if err != nil {
		panic(err)
	}
	req, err := http.NewRequest(http.MethodPut, upload.String(), strings.NewReader("hello sidecar"))
	if err != nil {
		panic(err)
	}
	req.Header = uploadHeaders
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		panic(err)
	}
	if err := resp.Body.Close(); err != nil {
		panic(err)
	}

	descs, err := store.List()
	if err != nil {
		panic(err)
	}
	stat, err := store.Stat(Key("sidecar.txt"))
	if err != nil {
		panic(err)
	}

	fmt.Println("objects:", len(descs))
	fmt.Println("size:", stat.Size)

	// Output:
	// objects: 1
	// size: 13
}

func mustParseURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	parsed, err := url.Parse(raw)
	require.NoError(t, err)
	return parsed
}

func mustRequest(t *testing.T, method string, url string, body io.Reader, headers ...http.Header) *http.Request {
	t.Helper()
	req, err := http.NewRequest(method, url, body)
	require.NoError(t, err)
	for _, header := range headers {
		for name, values := range header {
			req.Header[name] = append([]string(nil), values...)
		}
	}
	return req
}
