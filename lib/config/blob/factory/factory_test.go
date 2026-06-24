package factory

import (
	"flag"
	"io"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ccontavalli/enkit/lib/config/blob"
	"github.com/ccontavalli/enkit/lib/config/memory"
	"github.com/ccontavalli/enkit/lib/kflags"
	"github.com/ccontavalli/enkit/lib/token"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type captureFlagSet struct {
	bools        map[string]*bool
	durations    map[string]*time.Duration
	strings      map[string]*string
	stringArrays map[string]*[]string
	byteFiles    map[string]*[]byte
	ints         map[string]*int
}

func newCaptureFlagSet() *captureFlagSet {
	return &captureFlagSet{
		bools:        map[string]*bool{},
		durations:    map[string]*time.Duration{},
		strings:      map[string]*string{},
		stringArrays: map[string]*[]string{},
		byteFiles:    map[string]*[]byte{},
		ints:         map[string]*int{},
	}
}

func (c *captureFlagSet) BoolVar(target *bool, name string, value bool, usage string) {
	*target = value
	c.bools[name] = target
}

func (c *captureFlagSet) DurationVar(target *time.Duration, name string, value time.Duration, usage string) {
	*target = value
	c.durations[name] = target
}

func (c *captureFlagSet) StringVar(target *string, name string, value string, usage string) {
	*target = value
	c.strings[name] = target
}

func (c *captureFlagSet) StringArrayVar(target *[]string, name string, value []string, usage string) {
	copy := append([]string{}, value...)
	*target = copy
	c.stringArrays[name] = target
}

func (c *captureFlagSet) ByteFileVar(target *[]byte, name string, defaultFile string, usage string, mods ...kflags.ByteFileModifier) {
	*target = []byte{}
	c.byteFiles[name] = target
}

func (c *captureFlagSet) IntVar(target *int, name string, value int, usage string) {
	*target = value
	c.ints[name] = target
}

func testRng() *rand.Rand {
	return rand.New(rand.NewSource(1234))
}

func TestDefaultFlagsAndRegister(t *testing.T) {
	flags := DefaultFlags()
	require.Equal(t, BackendSelfServe, flags.Backend)
	require.NotNil(t, flags.SelfServe)
	require.NotNil(t, flags.Remote)
	require.NotNil(t, flags.Remote.S3)

	set := newCaptureFlagSet()
	flags.Register(set, "app-")

	assert.Contains(t, set.strings, "app-blob-backend")
	assert.Contains(t, set.strings, "app-blob-selfserve-base-url")
	assert.Contains(t, set.strings, "app-blob-selfserve-prefix")
	assert.Contains(t, set.strings, "app-blob-selfserve-layout")
	assert.Contains(t, set.strings, "app-blob-selfserve-url-codec")
	assert.Contains(t, set.strings, "app-blob-selfserve-payload-config-store")
	assert.Contains(t, set.strings, "app-blob-selfserve-metadata-config-store")
	assert.Contains(t, set.strings, "app-blob-s3-bucket")
	assert.Contains(t, set.byteFiles, "app-blob-selfserve-url-token-encryption-key")
	assert.Contains(t, set.byteFiles, "app-blob-selfserve-encryption-keyset")
	assert.NotContains(t, set.bools, "app-blob-selfserve-encryption")
}

func TestEncryptionRegisterPreservesPreloadedKeyset(t *testing.T) {
	flags := &EncryptionFlags{Keyset: []byte("embedded-keyset")}
	set := &kflags.GoFlagSet{FlagSet: flag.NewFlagSet("test", flag.PanicOnError)}

	flags.Register(set, "")

	assert.Equal(t, []byte("embedded-keyset"), flags.Keyset)
}

func TestNewWorkspaceS3UsesRemoteFlags(t *testing.T) {
	flags := DefaultFlags()
	flags.Backend = BackendS3

	_, err := NewWorkspace(testRng(), nil, FromFlags(flags))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "bucket is required")
}

func TestNewSelfServeHeaderWorkspaceUploadDownload(t *testing.T) {
	mux := http.NewServeMux()
	server := httptest.NewServer(mux)
	defer server.Close()

	flags := DefaultSelfServeFlags()
	flags.BaseURL = server.URL
	flags.StreamStore.StoreType = "memory"

	workspace, err := NewSelfServeWorkspace(testRng(), mux.HandleFunc, FromSelfServeFlags(flags))
	require.NoError(t, err)
	defer workspace.Close()

	store, err := workspace.Open("app", "ns")
	require.NoError(t, err)

	upload, err := store.UploadURL(blob.Key("report.txt"), blob.WithContentType("text/plain"))
	require.NoError(t, err)
	resp, err := http.DefaultClient.Do(mustRequest(t, http.MethodPut, upload.String(), strings.NewReader("hello blob")))
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.NoError(t, resp.Body.Close())

	download, err := store.DownloadURL(blob.Key("report.txt"))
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

func TestNewSelfServeWorkspaceWithoutFlags(t *testing.T) {
	mux := http.NewServeMux()
	server := httptest.NewServer(mux)
	defer server.Close()

	workspace, err := NewSelfServeWorkspace(
		testRng(),
		mux.HandleFunc,
		WithSelfServeBaseURL(server.URL),
		WithSelfServePayloadWorkspace(blob.WrapLoaderWorkspace(memory.NewMarshal())),
	)
	require.NoError(t, err)
	defer workspace.Close()

	store, err := workspace.Open("app")
	require.NoError(t, err)
	upload, err := store.UploadURL(blob.Key("programmatic.txt"))
	require.NoError(t, err)
	resp, err := http.DefaultClient.Do(mustRequest(t, http.MethodPut, upload.String(), strings.NewReader("no flags")))
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.NoError(t, resp.Body.Close())
}

func TestSelfServeTokenURLRejectsTampering(t *testing.T) {
	mux := http.NewServeMux()
	server := httptest.NewServer(mux)
	defer server.Close()

	flags := DefaultSelfServeFlags()
	flags.BaseURL = server.URL
	flags.StreamStore.StoreType = "memory"
	flags.URLCodec = URLCodecToken

	workspace, err := NewSelfServeWorkspace(testRng(), mux.HandleFunc, FromSelfServeFlags(flags))
	require.NoError(t, err)
	defer workspace.Close()

	store, err := workspace.Open("app")
	require.NoError(t, err)

	upload, err := store.UploadURL(blob.Key("report.txt"))
	require.NoError(t, err)
	values := upload.Query()
	values.Set("token", values.Get("token")+"tampered")
	upload.RawQuery = values.Encode()

	resp, err := http.DefaultClient.Do(mustRequest(t, http.MethodPut, upload.String(), strings.NewReader("hello blob")))
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
}

func TestSelfServeEncryptedHeaderStoresEncryptedPayload(t *testing.T) {
	tmpDir := t.TempDir()
	mux := http.NewServeMux()
	server := httptest.NewServer(mux)
	defer server.Close()

	keyset, err := token.GenerateStreamingKeyset(token.DefaultStreamKeyTemplate())
	require.NoError(t, err)

	flags := DefaultSelfServeFlags()
	flags.BaseURL = server.URL
	flags.StreamStore.StoreType = "directory"
	flags.StreamStore.Directory.Path = tmpDir
	flags.Encryption.Keyset = keyset

	workspace, err := NewSelfServeWorkspace(testRng(), mux.HandleFunc, FromSelfServeFlags(flags))
	require.NoError(t, err)
	defer workspace.Close()

	store, err := workspace.Open("app")
	require.NoError(t, err)
	upload, err := store.UploadURL(blob.Key("secret.bin"), blob.WithContentType("application/octet-stream"))
	require.NoError(t, err)
	resp, err := http.DefaultClient.Do(mustRequest(t, http.MethodPut, upload.String(), strings.NewReader("secret payload")))
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.NoError(t, resp.Body.Close())

	raw, err := os.ReadFile(filepath.Join(tmpDir, "app", "secret.bin"))
	require.NoError(t, err)
	assert.Contains(t, string(raw[:16]), "ENKTBLOB")
	assert.NotContains(t, string(raw), "secret payload")

	download, err := store.DownloadURL(blob.Key("secret.bin"))
	require.NoError(t, err)
	resp, err = http.Get(download.String())
	require.NoError(t, err)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	assert.Equal(t, "secret payload", string(body))
}

func TestSelfServeSidecarLayoutUsesMetadataStore(t *testing.T) {
	tmpDir := t.TempDir()
	mux := http.NewServeMux()
	server := httptest.NewServer(mux)
	defer server.Close()

	flags := DefaultSelfServeFlags()
	flags.BaseURL = server.URL
	flags.Layout = LayoutSidecar
	flags.StreamStore.StoreType = "directory"
	flags.StreamStore.Directory.Path = tmpDir
	flags.MetadataStore.StoreType = "directory:json"
	flags.MetadataStore.Directory.Path = tmpDir

	workspace, err := NewSelfServeWorkspace(testRng(), mux.HandleFunc, FromSelfServeFlags(flags))
	require.NoError(t, err)
	defer workspace.Close()

	store, err := workspace.Open("app")
	require.NoError(t, err)
	upload, err := store.UploadURL(blob.Key("sidecar.txt"), blob.WithContentType("text/plain"))
	require.NoError(t, err)
	resp, err := http.DefaultClient.Do(mustRequest(t, http.MethodPut, upload.String(), strings.NewReader("with metadata")))
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.NoError(t, resp.Body.Close())

	descs, err := store.List()
	require.NoError(t, err)
	require.Len(t, descs, 1)
	assert.Equal(t, "sidecar.txt", descs[0].Key())

	stat, err := store.Stat(blob.Key("sidecar.txt"))
	require.NoError(t, err)
	assert.Equal(t, int64(len("with metadata")), stat.Size)
	assert.NotEmpty(t, stat.Checksum)

	_, err = os.Stat(filepath.Join(tmpDir, "app", "sidecar.txt"))
	require.NoError(t, err)
	_, err = os.Stat(filepath.Join(tmpDir, "app", blob.DefaultLayoutServeSidecarMetadataNamespace, "sidecar.txt.json"))
	require.NoError(t, err)
	_, err = os.Stat(filepath.Join(tmpDir, "app", "sidecar.txt.json"))
	assert.True(t, os.IsNotExist(err), "sidecar metadata should not be stored beside payloads")
}

func TestSelfServeErrors(t *testing.T) {
	_, err := NewSelfServeWorkspace(testRng(), nil, FromSelfServeFlags(DefaultSelfServeFlags()))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "register function is required")

	_, err = NewSelfServeWorkspace(testRng(), func(string, func(http.ResponseWriter, *http.Request)) {})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "base URL is required")

	_, err = NewSelfServeWorkspace(
		testRng(),
		func(string, func(http.ResponseWriter, *http.Request)) {},
		WithSelfServeBaseURL("http://example.com"),
		WithSelfServeLayout("unknown"),
	)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown self-served blob layout")

	_, err = NewSelfServeWorkspace(
		testRng(),
		func(string, func(http.ResponseWriter, *http.Request)) {},
		WithSelfServeBaseURL("http://example.com"),
		WithSelfServeURLCodecName("unknown"),
	)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown self-served blob URL codec")

	_, err = NewSelfServeWorkspace(
		testRng(),
		func(string, func(http.ResponseWriter, *http.Request)) {},
		WithSelfServeBaseURL("http://example.com"),
		WithSelfServeEncryption(nil),
	)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "encryption keyset is required")
}

func mustRequest(t *testing.T, method string, url string, body io.Reader) *http.Request {
	t.Helper()
	req, err := http.NewRequest(method, url, body)
	require.NoError(t, err)
	return req
}
