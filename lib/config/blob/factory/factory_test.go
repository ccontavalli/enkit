package factory

import (
	"flag"
	"io"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ccontavalli/enkit/lib/config"
	"github.com/ccontavalli/enkit/lib/config/blob"
	blobs3 "github.com/ccontavalli/enkit/lib/config/blob/s3"
	configfactory "github.com/ccontavalli/enkit/lib/config/factory"
	"github.com/ccontavalli/enkit/lib/config/memory"
	"github.com/ccontavalli/enkit/lib/kflags"
	"github.com/ccontavalli/enkit/lib/token"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func memoryWorkspaceTest(t testing.TB) *memory.Workspace {
	workspace, err := memory.NewMarshal(memory.WithRng(rand.New(rand.NewSource(1))))
	require.NoError(t, err)
	return workspace
}

func memoryLoaderTest() *memory.Loader {
	loader, err := memory.Open(memory.WithRng(rand.New(rand.NewSource(1))))
	if err != nil {
		panic(err)
	}
	return loader
}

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
	require.Equal(t, KeyCodecEscaped, flags.KeyCodec)
	require.NotNil(t, flags.SelfServe)
	require.NotNil(t, flags.ServeClient)
	require.NotNil(t, flags.Remote)
	require.NotNil(t, flags.Remote.S3)

	set := newCaptureFlagSet()
	flags.Register(set, "app-")

	assert.Contains(t, set.strings, "app-blob-backend")
	assert.Contains(t, set.strings, "app-blob-key-codec")
	assert.Contains(t, set.strings, "app-blob-selfserve-base-url")
	assert.Contains(t, set.strings, "app-blob-selfserve-prefix")
	assert.Contains(t, set.bools, "app-blob-selfserve-stat-list-delete")
	assert.Contains(t, set.strings, "app-blob-selfserve-stat-list-delete-prefix")
	assert.Contains(t, set.strings, "app-blob-selfserve-layout")
	assert.Contains(t, set.strings, "app-blob-selfserve-url-codec")
	assert.Contains(t, set.strings, "app-blob-serveclient-base-url")
	assert.Contains(t, set.strings, "app-blob-serveclient-stat-list-delete-base-url")
	assert.Contains(t, set.strings, "app-blob-serveclient-prefix")
	assert.Contains(t, set.strings, "app-blob-serveclient-stat-list-delete-prefix")
	assert.Contains(t, set.strings, "app-blob-serveclient-url-codec")
	assert.Contains(t, set.strings, "app-blob-serveclient-http-dialect")
	assert.Contains(t, set.durations, "app-blob-serveclient-http-timeout")
	assert.Contains(t, set.durations, "app-blob-serveclient-http-response-header-timeout")
	assert.Contains(t, set.durations, "app-blob-serveclient-http-retry-wait")
	assert.Contains(t, set.ints, "app-blob-serveclient-http-retry-at-most")
	assert.Contains(t, set.stringArrays, "app-blob-serveclient-http-header")
	assert.Contains(t, set.stringArrays, "app-blob-serveclient-http-cookie")
	assert.Contains(t, set.bools, "app-blob-serveclient-http-proxy-from-environment")
	assert.Contains(t, set.byteFiles, "app-blob-serveclient-tls-root-ca")
	assert.Contains(t, set.byteFiles, "app-blob-serveclient-tls-cert-data")
	assert.Contains(t, set.byteFiles, "app-blob-serveclient-tls-cert-key")
	assert.Contains(t, set.strings, "app-blob-selfserve-payload-config-store")
	assert.Contains(t, set.strings, "app-blob-selfserve-metadata-config-store")
	assert.Contains(t, set.strings, "app-blob-s3-bucket")
	assert.Contains(t, set.strings, "app-blob-selfserve-url-token-encryption-algorithm")
	assert.Contains(t, set.byteFiles, "app-blob-selfserve-url-token-encryption-key")
	assert.Contains(t, set.byteFiles, "app-blob-selfserve-encryption-keyset")
	assert.Contains(t, set.bools, "app-blob-selfserve-url-token-deterministic-encryption")
	assert.NotContains(t, set.bools, "app-blob-selfserve-encryption")
}

func TestSelfServeStatListDeleteFlags(t *testing.T) {
	stringPointer := func(value string) *string { return &value }
	tests := []struct {
		name    string
		enabled bool
		prefix  string
		want    *string
	}{
		{name: "disabled"},
		{name: "common prefix", enabled: true, want: stringPointer("")},
		{name: "custom prefix enables", prefix: "/management/", want: stringPointer("/management/")},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			flags := DefaultSelfServeFlags()
			flags.StatListDelete = test.enabled
			flags.StatListDeletePrefix = test.prefix
			opts := defaultSelfServeOptions()

			err := FromSelfServeFlags(flags)(&opts)

			require.NoError(t, err)
			assert.Equal(t, test.want, opts.StatListDeletePrefix)
		})
	}
}

func TestServeClientStatListDeletePrefixFlags(t *testing.T) {
	flags := DefaultServeClientFlags()
	flags.StatListDeletePrefix = "/management/"
	opts := defaultServeClientOptions()

	err := FromServeClientFlags(flags)(&opts)

	require.NoError(t, err)
	assert.Equal(t, "/management/", opts.StatListDeletePrefix)
}

func TestServeClientRequestFlags(t *testing.T) {
	flags := DefaultServeClientFlags()
	flags.Request.Headers = []string{"X-Configured: value"}
	flags.Request.Cookies = []string{"session=cookie"}
	opts := defaultServeClientOptions()

	err := FromServeClientFlags(flags)(&opts)
	require.NoError(t, err)
	req, err := http.NewRequest(http.MethodGet, "http://example.test", nil)
	require.NoError(t, err)
	require.NoError(t, opts.RequestOptions.Apply(req))
	assert.Equal(t, "value", req.Header.Get("X-Configured"))
	assert.Equal(t, "session=cookie", req.Header.Get("Cookie"))
}

func TestServeClientRejectsInvalidRequestFlags(t *testing.T) {
	flags := DefaultServeClientFlags()
	flags.Request.Headers = []string{"invalid"}
	opts := defaultServeClientOptions()

	err := FromServeClientFlags(flags)(&opts)
	require.Error(t, err)
	assert.Empty(t, opts.RequestOptions)
}

func TestNewSelfServeWorkspaceStatListDeleteRegistration(t *testing.T) {
	tests := []struct {
		name string
		mods []SelfServeModifier
		want []string
	}{
		{name: "disabled by default", want: []string{"/public/"}},
		{name: "common prefix", mods: []SelfServeModifier{WithSelfServeStatListDelete(true)}, want: []string{"/public/"}},
		{name: "custom prefix", mods: []SelfServeModifier{WithSelfServeStatListDeletePrefix("/management/")}, want: []string{"/public/", "/management/"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var registered []string
			mods := []SelfServeModifier{
				WithSelfServeBaseURL("https://example.test"),
				WithSelfServePrefix("/public/"),
				WithSelfServeObjectWorkspace(blob.NewHeaderLayoutWorkspace(blob.WrapLoaderWorkspace(memoryWorkspaceTest(t)), nil)),
			}
			mods = append(mods, test.mods...)

			workspace, err := NewSelfServeWorkspace(
				testRng(),
				func(prefix string, _ func(http.ResponseWriter, *http.Request)) {
					registered = append(registered, prefix)
				},
				mods...,
			)

			require.NoError(t, err)
			t.Cleanup(func() { _ = workspace.Close() })
			assert.Equal(t, test.want, registered)
		})
	}
}

func TestNewWorkspaceServeClientUsesHTTP(t *testing.T) {
	mux := http.NewServeMux()
	server := httptest.NewServer(mux)
	defer server.Close()
	baseURL, err := url.Parse(server.URL)
	require.NoError(t, err)
	serve, err := blob.NewServeWorkspace(
		blob.NewHeaderLayoutWorkspace(blob.WrapLoaderWorkspace(memoryWorkspaceTest(t)), nil),
		mux.HandleFunc,
		baseURL,
		blob.WithStatListDelete(true),
	)
	require.NoError(t, err)
	defer serve.Close()

	flags := DefaultFlags()
	flags.Backend = BackendServeClient
	flags.ServeClient.BaseURL = server.URL
	workspace, err := NewWorkspace(testRng(), nil, FromFlags(flags))
	require.NoError(t, err)
	defer workspace.Close()
	store, err := workspace.Open("app", "objects")
	require.NoError(t, err)
	upload, headers, err := store.UploadURL(blob.Key("item"))
	require.NoError(t, err)
	resp, err := http.DefaultClient.Do(mustRequest(t, http.MethodPut, upload.String(), strings.NewReader("payload"), headers))
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	require.Equal(t, http.StatusOK, resp.StatusCode)

	stat, err := store.Stat(blob.Key("item"))
	require.NoError(t, err)
	assert.Equal(t, int64(len("payload")), stat.Size)
	descs, err := store.List()
	require.NoError(t, err)
	require.Len(t, descs, 1)
	assert.Equal(t, "item", descs[0].Key())
	require.NoError(t, store.Delete(blob.Key("item")))
}

func TestNewWorkspaceServeClientUsesConfiguredRetries(t *testing.T) {
	mux := http.NewServeMux()
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		mux.ServeHTTP(w, r)
	}))
	defer server.Close()
	baseURL, err := url.Parse(server.URL)
	require.NoError(t, err)
	serve, err := blob.NewServeWorkspace(
		blob.NewHeaderLayoutWorkspace(blob.WrapLoaderWorkspace(memoryWorkspaceTest(t)), nil),
		mux.HandleFunc,
		baseURL,
		blob.WithStatListDelete(true),
	)
	require.NoError(t, err)
	defer serve.Close()
	flags := DefaultFlags()
	flags.Backend = BackendServeClient
	flags.ServeClient.BaseURL = server.URL
	flags.ServeClient.Client.Retry.AtMost = 2
	flags.ServeClient.Client.Retry.Wait = 0
	flags.ServeClient.Client.Retry.Fuzzy = 0
	workspace, err := NewWorkspace(testRng(), nil, FromFlags(flags))
	require.NoError(t, err)
	defer workspace.Close()
	store, err := workspace.Open("app")
	require.NoError(t, err)

	descs, err := store.List()

	require.NoError(t, err)
	assert.Empty(t, descs)
	assert.Equal(t, int32(2), attempts.Load())
}

func TestKeyCodecSelection(t *testing.T) {
	escaped, err := KeyCodecByName(KeyCodecEscaped)
	require.NoError(t, err)
	value, err := escaped.Encode("path/image%name")
	require.NoError(t, err)
	assert.Equal(t, "path%2Fimage%25name", value)

	raw, err := KeyCodecByName(KeyCodecRaw)
	require.NoError(t, err)
	value, err = raw.Encode("path/image%name")
	require.NoError(t, err)
	assert.Equal(t, "path/image%name", value)

	_, err = KeyCodecByName("unknown")
	require.EqualError(t, err, "unknown blob key codec: unknown")
}

func TestWithKeyCodecConfiguresBackendOptions(t *testing.T) {
	opts := Options{Backend: BackendSelfServe}
	require.NoError(t, WithKeyCodec(config.IdentityKeyCodec{})(&opts))

	selfServe := defaultSelfServeOptions()
	require.NoError(t, SelfServeModifiers(opts.SelfServe).Apply(&selfServe))
	encoded, err := selfServe.KeyCodec.Encode("path/image")
	require.NoError(t, err)
	assert.Equal(t, "path/image", encoded)

	remote := RemoteOptions{KeyCodec: config.DefaultKeyCodec()}
	require.NoError(t, RemoteModifiers(opts.Remote).Apply(&remote))
	encoded, err = remote.KeyCodec.Encode("path/image")
	require.NoError(t, err)
	assert.Equal(t, "path/image", encoded)
}

func TestBackendKeyCodecCanOverrideCommonCodec(t *testing.T) {
	opts := Options{Backend: BackendSelfServe}
	require.NoError(t, Modifiers{
		WithKeyCodec(config.IdentityKeyCodec{}),
		WithSelfServeOptions(WithSelfServeKeyCodec(config.DefaultKeyCodec())),
	}.Apply(&opts))

	selfServe := defaultSelfServeOptions()
	require.NoError(t, SelfServeModifiers(opts.SelfServe).Apply(&selfServe))
	encoded, err := selfServe.KeyCodec.Encode("path/image")
	require.NoError(t, err)
	assert.Equal(t, "path%2Fimage", encoded)

	remote := RemoteOptions{KeyCodec: config.DefaultKeyCodec()}
	require.NoError(t, RemoteModifiers(opts.Remote).Apply(&remote))
	encoded, err = remote.KeyCodec.Encode("path/image")
	require.NoError(t, err)
	assert.Equal(t, "path/image", encoded)
}

func TestS3KeyCodecOptionOverridesRemoteDefault(t *testing.T) {
	workspace, err := NewRemoteWorkspace(
		testRng(),
		BackendS3,
		WithRemoteKeyCodec(config.DefaultKeyCodec()),
		WithS3Options(
			blobs3.WithBucket("bucket"),
			blobs3.WithRegion("us-east-1"),
			blobs3.WithEndpoint("https://s3.example.com"),
			blobs3.WithPathStyle(true),
			blobs3.WithCredentials("access", "secret", ""),
			blobs3.WithKeyCodec(config.IdentityKeyCodec{}),
		),
	)
	require.NoError(t, err)
	defer workspace.Close()

	store, err := workspace.Open("app")
	require.NoError(t, err)
	upload, _, err := store.UploadURL(blob.Key("path/key%"))
	require.NoError(t, err)

	assert.Contains(t, upload.EscapedPath(), "/app/path/key%25")
	assert.NotContains(t, upload.EscapedPath(), "path%252Fkey%2525")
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

func TestNewWorkspaceServeClientRequiresBaseURL(t *testing.T) {
	flags := DefaultFlags()
	flags.Backend = BackendServeClient

	_, err := NewWorkspace(testRng(), nil, FromFlags(flags))

	require.EqualError(t, err, "serve client base URL is required")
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

	upload, uploadHeaders, err := store.UploadURL(blob.Key("report.txt"), blob.WithUploadContentType("text/plain"))
	require.NoError(t, err)
	resp, err := http.DefaultClient.Do(mustRequest(t, http.MethodPut, upload.String(), strings.NewReader("hello blob"), uploadHeaders))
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

func TestNewSelfServeObjectWorkspaceUsesFactoryAssembly(t *testing.T) {
	tmpDir := t.TempDir()
	flags := DefaultSelfServeFlags()
	flags.Layout = LayoutHeader
	flags.StreamStore.StoreType = "directory"
	flags.StreamStore.Directory.Path = tmpDir

	workspace, err := NewSelfServeObjectWorkspace(
		testRng(),
		FromSelfServeFlags(flags),
		WithSelfServeKeyCodec(config.DefaultKeyCodec()),
	)
	require.NoError(t, err)
	defer workspace.Close()

	layout, err := workspace.Open("app", "namespace")
	require.NoError(t, err)
	defer layout.Close()

	writer, err := layout.Writer("nested/key%")
	require.NoError(t, err)
	_, err = writer.Payload().Write([]byte("payload"))
	require.NoError(t, err)
	require.NoError(t, writer.Commit())

	reader, err := layout.Reader("nested/key%")
	require.NoError(t, err)
	defer reader.Close()
	payload, err := io.ReadAll(reader.Payload())
	require.NoError(t, err)
	assert.Equal(t, []byte("payload"), payload)
	assert.FileExists(t, filepath.Join(tmpDir, "app", "namespace", "nested%2Fkey%25"))
}

func TestCommonRawKeyCodecReachesSelfServeBackend(t *testing.T) {
	tmpDir := t.TempDir()
	mux := http.NewServeMux()
	server := httptest.NewServer(mux)
	defer server.Close()

	flags := DefaultFlags()
	flags.KeyCodec = KeyCodecRaw
	flags.SelfServe.BaseURL = server.URL
	flags.SelfServe.Layout = LayoutHeader
	flags.SelfServe.StreamStore.StoreType = "directory"
	flags.SelfServe.StreamStore.Directory.Path = tmpDir

	workspace, err := NewWorkspace(testRng(), mux.HandleFunc, FromFlags(flags))
	require.NoError(t, err)
	defer workspace.Close()
	store, err := workspace.Open("app", "namespace")
	require.NoError(t, err)
	upload, uploadHeaders, err := store.UploadURL(blob.Key("legacy%name"))
	require.NoError(t, err)
	resp, err := http.DefaultClient.Do(mustRequest(t, http.MethodPut, upload.String(), strings.NewReader("payload"), uploadHeaders))
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.NoError(t, resp.Body.Close())

	_, err = os.Stat(filepath.Join(tmpDir, "app", "namespace", "legacy%name"))
	require.NoError(t, err)
}

func TestSelfServePayloadStoreKeyCodecOverrideWins(t *testing.T) {
	tmpDir := t.TempDir()
	mux := http.NewServeMux()
	server := httptest.NewServer(mux)
	defer server.Close()

	flags := configfactory.DefaultFlags()
	flags.StoreType = "directory"
	flags.Directory.Path = tmpDir

	workspace, err := NewSelfServeWorkspace(
		testRng(),
		mux.HandleFunc,
		WithSelfServeBaseURL(server.URL),
		WithSelfServePayloadStore(
			configfactory.FromFlags(flags),
			configfactory.WithKeyCodec(config.IdentityKeyCodec{}),
		),
	)
	require.NoError(t, err)
	defer workspace.Close()

	store, err := workspace.Open("app")
	require.NoError(t, err)
	upload, uploadHeaders, err := store.UploadURL(blob.Key("legacy%name"))
	require.NoError(t, err)
	resp, err := http.DefaultClient.Do(mustRequest(t, http.MethodPut, upload.String(), strings.NewReader("payload"), uploadHeaders))
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.NoError(t, resp.Body.Close())

	_, err = os.Stat(filepath.Join(tmpDir, "app", "legacy%name"))
	require.NoError(t, err)
	_, err = os.Stat(filepath.Join(tmpDir, "app", "legacy%25name"))
	assert.True(t, os.IsNotExist(err), "payload-store codec override should keep raw filename")
}

func TestNewSelfServeWorkspaceWithoutFlags(t *testing.T) {
	mux := http.NewServeMux()
	server := httptest.NewServer(mux)
	defer server.Close()

	workspace, err := NewSelfServeWorkspace(
		testRng(),
		mux.HandleFunc,
		WithSelfServeBaseURL(server.URL),
		WithSelfServePayloadWorkspace(blob.WrapLoaderWorkspace(memoryWorkspaceTest(t))),
	)
	require.NoError(t, err)
	defer workspace.Close()

	store, err := workspace.Open("app")
	require.NoError(t, err)
	upload, uploadHeaders, err := store.UploadURL(blob.Key("programmatic.txt"))
	require.NoError(t, err)
	resp, err := http.DefaultClient.Do(mustRequest(t, http.MethodPut, upload.String(), strings.NewReader("no flags"), uploadHeaders))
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

	upload, uploadHeaders, err := store.UploadURL(blob.Key("report.txt"))
	require.NoError(t, err)
	values := upload.Query()
	values.Set("token", values.Get("token")+"tampered")
	upload.RawQuery = values.Encode()

	resp, err := http.DefaultClient.Do(mustRequest(t, http.MethodPut, upload.String(), strings.NewReader("hello blob"), uploadHeaders))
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
	upload, uploadHeaders, err := store.UploadURL(blob.Key("private/secret%.bin"), blob.WithUploadContentType("application/octet-stream"))
	require.NoError(t, err)
	resp, err := http.DefaultClient.Do(mustRequest(t, http.MethodPut, upload.String(), strings.NewReader("secret payload"), uploadHeaders))
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.NoError(t, resp.Body.Close())

	raw, err := os.ReadFile(filepath.Join(tmpDir, "app", "private%2Fsecret%25.bin"))
	require.NoError(t, err)
	assert.Contains(t, string(raw[:16]), "ENKTBLOB")
	assert.NotContains(t, string(raw), "secret payload")

	download, err := store.DownloadURL(blob.Key("private/secret%.bin"))
	require.NoError(t, err)
	resp, err = http.Get(download.String())
	require.NoError(t, err)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	assert.Equal(t, "secret payload", string(body))
}

func TestSelfServeEncryptedStreamEncodesKeyOnce(t *testing.T) {
	tmpDir := t.TempDir()
	mux := http.NewServeMux()
	server := httptest.NewServer(mux)
	defer server.Close()

	keyset, err := token.GenerateStreamingKeyset(token.DefaultStreamKeyTemplate())
	require.NoError(t, err)

	flags := DefaultSelfServeFlags()
	flags.BaseURL = server.URL
	flags.Layout = LayoutStream
	flags.StreamStore.StoreType = "directory"
	flags.StreamStore.Directory.Path = tmpDir
	flags.Encryption.Keyset = keyset

	workspace, err := NewSelfServeWorkspace(testRng(), mux.HandleFunc, FromSelfServeFlags(flags))
	require.NoError(t, err)
	defer workspace.Close()

	store, err := workspace.Open("app")
	require.NoError(t, err)
	key := blob.Key("private/stream%.bin")
	upload, uploadHeaders, err := store.UploadURL(key)
	require.NoError(t, err)
	resp, err := http.DefaultClient.Do(mustRequest(t, http.MethodPut, upload.String(), strings.NewReader("stream payload"), uploadHeaders))
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.NoError(t, resp.Body.Close())

	_, err = os.Stat(filepath.Join(tmpDir, "app", "private%2Fstream%25.bin"))
	require.NoError(t, err)
	_, err = os.Stat(filepath.Join(tmpDir, "app", "private%252Fstream%2525.bin"))
	assert.True(t, os.IsNotExist(err), "key must not be encoded twice")

	download, err := store.DownloadURL(key)
	require.NoError(t, err)
	resp, err = http.Get(download.String())
	require.NoError(t, err)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	assert.Equal(t, "stream payload", string(body))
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
	upload, uploadHeaders, err := store.UploadURL(blob.Key("sidecar.txt"), blob.WithUploadContentType("text/plain"))
	require.NoError(t, err)
	resp, err := http.DefaultClient.Do(mustRequest(t, http.MethodPut, upload.String(), strings.NewReader("with metadata"), uploadHeaders))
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

func TestCommonRawKeyCodecReachesSidecarMetadata(t *testing.T) {
	tmpDir := t.TempDir()
	mux := http.NewServeMux()
	server := httptest.NewServer(mux)
	defer server.Close()

	flags := DefaultFlags()
	flags.KeyCodec = KeyCodecRaw
	flags.SelfServe.BaseURL = server.URL
	flags.SelfServe.Layout = LayoutSidecar
	flags.SelfServe.StreamStore.StoreType = "directory"
	flags.SelfServe.StreamStore.Directory.Path = tmpDir
	flags.SelfServe.MetadataStore.StoreType = "directory:json"
	flags.SelfServe.MetadataStore.Directory.Path = tmpDir

	workspace, err := NewWorkspace(testRng(), mux.HandleFunc, FromFlags(flags))
	require.NoError(t, err)
	defer workspace.Close()

	store, err := workspace.Open("app")
	require.NoError(t, err)
	upload, uploadHeaders, err := store.UploadURL(blob.Key("legacy%name"), blob.WithUploadContentType("text/plain"))
	require.NoError(t, err)
	resp, err := http.DefaultClient.Do(mustRequest(t, http.MethodPut, upload.String(), strings.NewReader("payload"), uploadHeaders))
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.NoError(t, resp.Body.Close())

	_, err = os.Stat(filepath.Join(tmpDir, "app", "legacy%name"))
	require.NoError(t, err)
	_, err = os.Stat(filepath.Join(tmpDir, "app", blob.DefaultLayoutServeSidecarMetadataNamespace, "legacy%name.json"))
	require.NoError(t, err)
	_, err = os.Stat(filepath.Join(tmpDir, "app", blob.DefaultLayoutServeSidecarMetadataNamespace, "legacy%25name.json"))
	assert.True(t, os.IsNotExist(err), "sidecar metadata should use the configured key codec")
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

func TestOfflineFactoryClosesPayloadOnAssemblyFailure(t *testing.T) {
	payload := &closeTrackingStreamWorkspace{}
	_, err := NewSelfServeObjectWorkspace(
		testRng(),
		func(opts *SelfServeOptions) error {
			opts.Payload = payload
			opts.Layout = blob.ServeLayout("invalid")
			return nil
		},
	)
	require.Error(t, err)
	assert.True(t, payload.closed)
}

func TestOfflineFactoryClosesPayloadWhenMetadataConstructionFails(t *testing.T) {
	payload := &closeTrackingStreamWorkspace{}
	invalidMetadata := configfactory.DefaultFlags()
	invalidMetadata.StoreType = "invalid"
	_, err := NewSelfServeObjectWorkspace(
		testRng(),
		func(opts *SelfServeOptions) error {
			opts.Payload = payload
			opts.Layout = blob.ServeLayoutSidecar
			opts.MetadataStore = []configfactory.Modifier{configfactory.FromFlags(invalidMetadata)}
			return nil
		},
	)
	require.Error(t, err)
	assert.True(t, payload.closed)
}

type closeTrackingStreamWorkspace struct {
	closed bool
}

func (*closeTrackingStreamWorkspace) Open(string, ...string) (blob.StreamLoader, error) {
	return blob.WrapStreamingLoader(memoryLoaderTest()), nil
}

func (w *closeTrackingStreamWorkspace) Close() error {
	w.closed = true
	return nil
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
