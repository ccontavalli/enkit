package blob

import (
	"crypto/sha256"
	"encoding/base64"
	"errors"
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

	"github.com/ccontavalli/enkit/lib/khttp/krequest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestServeClientRequestOptionsApplyToManagementRequests(t *testing.T) {
	type received struct {
		method string
		header string
		cookie string
		accept string
	}
	requests := make(chan received, 3)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		requests <- received{
			method: req.Method,
			header: req.Header.Get("X-Configured"),
			cookie: req.Header.Get("Cookie"),
			accept: req.Header.Get("Accept"),
		}
		switch req.Method {
		case http.MethodGet:
			w.Header().Set("Content-Type", "application/x-ndjson")
			_, _ = io.WriteString(w, "{\"end\":true}\n")
		case http.MethodHead:
			w.Header().Set("Content-Length", "0")
		case http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	t.Cleanup(server.Close)
	baseURL, err := url.Parse(server.URL)
	require.NoError(t, err)
	client, err := NewServeClientWorkspace(
		baseURL,
		WithHTTPClient(server.Client()),
		WithRequestOptions(
			krequest.AddHeader("X-Configured", "value"),
			krequest.WithCookie(&http.Cookie{Name: "session", Value: "cookie"}),
		),
	)
	require.NoError(t, err)
	store, err := client.Open("app")
	require.NoError(t, err)

	_, err = store.List()
	require.NoError(t, err)
	_, err = store.Stat(Key("item"))
	require.NoError(t, err)
	require.NoError(t, store.Delete(Key("item")))

	for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodDelete} {
		request := <-requests
		require.Equal(t, method, request.method)
		require.Equal(t, "value", request.header)
		require.Equal(t, "session=cookie", request.cookie)
		if method == http.MethodGet {
			require.Equal(t, "application/x-ndjson", request.accept)
		}
	}
}

func newServeClientTest(t *testing.T, workspace ObjectWorkspace, mods ...ServeOption) (*ServeWorkspace, *ServeClientWorkspace) {
	t.Helper()
	mux := http.NewServeMux()
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	baseURL, err := url.Parse(server.URL)
	require.NoError(t, err)
	serveMods := []ServeOption{WithStatListDelete(true)}
	serveMods = append(serveMods, mods...)
	serve, err := NewServeWorkspace(workspace, mux.HandleFunc, baseURL, serveMods...)
	require.NoError(t, err)
	t.Cleanup(func() { _ = serve.Close() })
	client, err := serve.Client(WithHTTPClient(server.Client()))
	require.NoError(t, err)
	t.Cleanup(func() { _ = client.Close() })
	return serve, client
}

func uploadServeClientObject(t *testing.T, store Store, key, value string) {
	t.Helper()
	target, headers, err := store.UploadURL(Key(key), WithUploadContentType("text/plain"))
	require.NoError(t, err)
	req, err := http.NewRequest(http.MethodPut, target.String(), strings.NewReader(value))
	require.NoError(t, err)
	req.Header = headers
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	require.Equal(t, http.StatusOK, resp.StatusCode)
}

func TestServeClientRemoteOperations(t *testing.T) {
	_, client := newServeClientTest(t, NewHeaderLayoutWorkspace(WrapLoaderWorkspace(memoryWorkspaceTest()), nil))
	store, err := client.Open("app/name", "namespace/name")
	require.NoError(t, err)

	uploadServeClientObject(t, store, "path/item%", "hello")
	uploadServeClientObject(t, store, "second", "world")

	var streamed []string
	descs, err := store.List(WithKey(func(desc Descriptor, _ []byte) error {
		streamed = append(streamed, desc.Key())
		return nil
	}))
	require.NoError(t, err)
	assert.Empty(t, descs)
	assert.ElementsMatch(t, []string{"path/item%", "second"}, streamed)

	descs, err = store.List()
	require.NoError(t, err)
	require.Len(t, descs, 2)

	stat, err := store.Stat(Key("path/item%"))
	require.NoError(t, err)
	sum := sha256.Sum256([]byte("hello"))
	assert.Equal(t, Stat{
		Size:              5,
		LastModified:      stat.LastModified,
		Checksum:          base64.StdEncoding.EncodeToString(sum[:]),
		ChecksumAlgorithm: "sha256",
	}, stat)
	assert.False(t, stat.LastModified.IsZero())

	download, err := store.DownloadURL(Key("path/item%"))
	require.NoError(t, err)
	resp, err := http.Get(download.String())
	require.NoError(t, err)
	body, readErr := io.ReadAll(resp.Body)
	require.NoError(t, errors.Join(readErr, resp.Body.Close()))
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, "hello", string(body))

	require.NoError(t, store.Delete(Key("path/item%")))
	_, err = store.Stat(Key("path/item%"))
	assert.ErrorIs(t, err, os.ErrNotExist)
	err = store.Delete(Key("path/item%"))
	assert.ErrorIs(t, err, os.ErrNotExist)
}

func TestNewServeWorkspaceDefaultsToUploadDownload(t *testing.T) {
	mux := http.NewServeMux()
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	baseURL, err := url.Parse(server.URL)
	require.NoError(t, err)
	serve, err := NewServeWorkspace(
		NewHeaderLayoutWorkspace(WrapLoaderWorkspace(memoryWorkspaceTest()), nil),
		mux.HandleFunc,
		baseURL,
	)
	require.NoError(t, err)
	t.Cleanup(func() { _ = serve.Close() })
	client, err := serve.Client(WithHTTPClient(server.Client()))
	require.NoError(t, err)
	t.Cleanup(func() { _ = client.Close() })
	store, err := client.Open("app")
	require.NoError(t, err)
	uploadServeClientObject(t, store, "item", "payload")

	_, err = store.List()
	assert.ErrorContains(t, err, "400 Bad Request")
	_, err = store.Stat(Key("item"))
	assert.ErrorContains(t, err, "400 Bad Request")
	assert.ErrorContains(t, store.Delete(Key("item")), "400 Bad Request")

	local, err := serve.Open("app")
	require.NoError(t, err)
	t.Cleanup(func() { _ = local.Close() })
	_, err = local.Stat(Key("item"))
	assert.NoError(t, err, "the rejected remote Delete must not remove the object")
}

func TestServeWorkspaceCustomStatListDeletePrefix(t *testing.T) {
	mux := http.NewServeMux()
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	baseURL, err := url.Parse(server.URL)
	require.NoError(t, err)
	serve, err := NewServeWorkspace(
		NewHeaderLayoutWorkspace(WrapLoaderWorkspace(memoryWorkspaceTest()), nil),
		mux.HandleFunc,
		baseURL,
		WithPrefix("/public/"),
		WithStatListDeletePrefix("/management/"),
	)
	require.NoError(t, err)
	t.Cleanup(func() { _ = serve.Close() })
	client, err := serve.Client(WithHTTPClient(server.Client()))
	require.NoError(t, err)
	t.Cleanup(func() { _ = client.Close() })
	store, err := client.Open("app", "objects")
	require.NoError(t, err)
	remote := store.(*ServeClientStore)
	assert.Equal(t, "/public/app/objects/", remote.uploadDownloadPrefix)
	assert.Equal(t, "/management/app/objects/", remote.statListDeletePrefix)
	upload, _, err := store.UploadURL(Key("item"))
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(upload.Path, remote.uploadDownloadPrefix))
	uploadServeClientObject(t, store, "item", "payload")

	descs, err := store.List()
	require.NoError(t, err)
	assert.Equal(t, []Descriptor{Key("item")}, descs)
	_, err = store.Stat(Key("item"))
	require.NoError(t, err)
	require.NoError(t, store.Delete(Key("item")))
}

func TestServeClientListStopsAtCallbackError(t *testing.T) {
	_, client := newServeClientTest(t, NewHeaderLayoutWorkspace(WrapLoaderWorkspace(memoryWorkspaceTest()), nil))
	store, err := client.Open("app")
	require.NoError(t, err)
	uploadServeClientObject(t, store, "one", "1")
	uploadServeClientObject(t, store, "two", "2")
	want := errors.New("stop")
	calls := 0

	descs, err := store.List(WithKey(func(Descriptor, []byte) error {
		calls++
		return want
	}))

	assert.ErrorIs(t, err, want)
	assert.Nil(t, descs)
	assert.Equal(t, 1, calls)
}

func TestServeClientListDetectsTruncatedResponseAfterPartialDelivery(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/x-ndjson")
		_, _ = io.WriteString(w, `{"key_base64":"a2V5"}`+"\n")
	}))
	defer server.Close()
	baseURL, err := url.Parse(server.URL)
	require.NoError(t, err)
	client, err := NewServeClientWorkspace(baseURL, WithHTTPClient(server.Client()))
	require.NoError(t, err)
	store, err := client.Open("app")
	require.NoError(t, err)
	var keys []string

	descs, err := store.List(WithKey(func(desc Descriptor, _ []byte) error {
		keys = append(keys, desc.Key())
		return nil
	}))

	assert.ErrorIs(t, err, io.ErrUnexpectedEOF)
	assert.Nil(t, descs)
	assert.Equal(t, []string{"key"}, keys)
}

func TestNewServeClientWorkspaceAppliesHTTPClientOptions(t *testing.T) {
	baseURL, err := url.Parse("https://example.test")
	require.NoError(t, err)
	want := errors.New("client option failed")

	client, err := NewServeClientWorkspace(baseURL, WithHTTPClientOptions(func(*http.Client) error {
		return want
	}))

	assert.Nil(t, client)
	assert.ErrorIs(t, err, want)
}

func TestNewServeClientWorkspaceExplicitHTTPClientTakesPrecedence(t *testing.T) {
	baseURL, err := url.Parse("https://example.test")
	require.NoError(t, err)
	explicit := &http.Client{}

	client, err := NewServeClientWorkspace(
		baseURL,
		WithHTTPClientOptions(func(*http.Client) error {
			return errors.New("must not be applied")
		}),
		WithHTTPClient(explicit),
	)

	require.NoError(t, err)
	assert.Same(t, explicit, client.httpClient)
}

func TestServeClientStatReportsUnsupportedLayout(t *testing.T) {
	_, client := newServeClientTest(t, NewStreamLayoutWorkspace(WrapLoaderWorkspace(memoryWorkspaceTest())))
	store, err := client.Open("app")
	require.NoError(t, err)
	uploadServeClientObject(t, store, "item", "payload")

	_, err = store.Stat(Key("item"))

	assert.ErrorIs(t, err, ErrMetadataUnsupported)
}

func TestServeClientStatAllowsMissingChecksum(t *testing.T) {
	modified := time.Unix(123, 0).UTC()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "42")
		w.Header().Set("Last-Modified", modified.Format(http.TimeFormat))
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(server.Close)
	baseURL, err := url.Parse(server.URL)
	require.NoError(t, err)
	client, err := NewServeClientWorkspace(baseURL, WithHTTPClient(server.Client()))
	require.NoError(t, err)
	store, err := client.Open("app")
	require.NoError(t, err)

	stat, err := store.Stat(Key("item"))

	require.NoError(t, err)
	assert.Equal(t, Stat{Size: 42, LastModified: modified}, stat)
}

func TestParseRepresentationDigest(t *testing.T) {
	checksum, algorithm, err := parseRepresentationDigest("")
	require.NoError(t, err)
	assert.Empty(t, checksum)
	assert.Empty(t, algorithm)

	checksum, algorithm, err = parseRepresentationDigest("sha-256=:YWJj:")
	require.NoError(t, err)
	assert.Equal(t, "YWJj", checksum)
	assert.Equal(t, "sha256", algorithm)

	for _, malformed := range []string{
		"sha-256=not-a-byte-sequence",
		"sha-256=:not-base64!:",
		"sha-256=::",
	} {
		_, _, err := parseRepresentationDigest(malformed)
		assert.Error(t, err, malformed)
	}
}

func TestServeClientTokenCodecSupportsDirectOperations(t *testing.T) {
	codec, err := NewTokenCodec(WithTokenRand(rand.New(rand.NewSource(42))))
	require.NoError(t, err)
	_, client := newServeClientTest(
		t,
		NewHeaderLayoutWorkspace(WrapLoaderWorkspace(memoryWorkspaceTest()), nil),
		WithCodec(codec),
	)
	store, err := client.Open("app", "objects")
	require.NoError(t, err)
	uploadServeClientObject(t, store, "item", "payload")

	descs, err := store.List()
	require.NoError(t, err)
	require.Len(t, descs, 1)
	_, err = store.Stat(descs[0])
	require.NoError(t, err)
	require.NoError(t, store.Delete(descs[0]))
}

func TestServeClientSplitOperationRouters(t *testing.T) {
	publicMux := http.NewServeMux()
	publicServer := httptest.NewServer(publicMux)
	t.Cleanup(publicServer.Close)
	privateMux := http.NewServeMux()
	privateServer := httptest.NewServer(privateMux)
	t.Cleanup(privateServer.Close)
	publicURL, err := url.Parse(publicServer.URL)
	require.NoError(t, err)
	privateURL, err := url.Parse(privateServer.URL)
	require.NoError(t, err)
	codec, err := NewTokenCodec(WithTokenRand(rand.New(rand.NewSource(42))))
	require.NoError(t, err)
	serve, err := BuildServeWorkspace(
		NewHeaderLayoutWorkspace(WrapLoaderWorkspace(memoryWorkspaceTest()), nil),
		publicURL,
		WithPrefix("/public-blobs/"),
		WithStatListDeletePrefix("/private-blobs/"),
		WithCodec(codec),
	)
	require.NoError(t, err)
	t.Cleanup(func() { _ = serve.Close() })
	require.NoError(t, serve.RegisterUploadDownload(publicMux.HandleFunc))
	require.NoError(t, serve.RegisterStatListDelete(privateMux.HandleFunc))
	client, err := serve.Client(
		WithHTTPClient(publicServer.Client()),
		WithStatListDeleteBaseURL(privateURL),
	)
	require.NoError(t, err)
	t.Cleanup(func() { _ = client.Close() })
	store, err := client.Open("app")
	require.NoError(t, err)
	remote := store.(*ServeClientStore)

	uploadServeClientObject(t, store, "item", "payload")
	descs, err := store.List()
	require.NoError(t, err)
	require.Equal(t, []Descriptor{Key("item")}, descs)
	_, err = store.Stat(Key("item"))
	require.NoError(t, err)

	statOnPublic, err := buildTransferURL(publicURL, remote.statListDeletePrefix, codec, transferStat, "item", nil)
	require.NoError(t, err)
	resp, err := publicServer.Client().Do(&http.Request{Method: http.MethodHead, URL: statOnPublic})
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	assert.Equal(t, http.StatusNotFound, resp.StatusCode)

	readOnPrivate, err := buildTransferURL(privateURL, remote.uploadDownloadPrefix, codec, transferRead, "item", nil)
	require.NoError(t, err)
	resp, err = privateServer.Client().Get(readOnPrivate.String())
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	assert.Equal(t, http.StatusNotFound, resp.StatusCode)

	require.NoError(t, store.Delete(Key("item")))
}

func TestServeClientWorkspaceCloseDoesNotCloseOpenedStore(t *testing.T) {
	_, client := newServeClientTest(t, NewHeaderLayoutWorkspace(WrapLoaderWorkspace(memoryWorkspaceTest()), nil))
	store, err := client.Open("app")
	require.NoError(t, err)
	uploadServeClientObject(t, store, "item", "payload")
	require.NoError(t, client.Close())

	_, err = client.Open("other")
	assert.ErrorIs(t, err, fs.ErrClosed)
	descs, err := store.List()
	require.NoError(t, err)
	assert.Len(t, descs, 1)
}
