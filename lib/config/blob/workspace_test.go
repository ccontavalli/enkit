package blob

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/ccontavalli/enkit/lib/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var _ StreamWorkspace = (*loaderWorkspaceAdapter)(nil)
var _ Store = (*prefixedStore)(nil)
var _ StreamLoader = (*prefixedStreamLoader)(nil)

func writeConfigOK(t testing.TB, loader config.Loader, desc config.Descriptor, data []byte) config.Descriptor {
	written, err := loader.Write(desc, data)
	require.NoError(t, err)
	return written
}

type workspaceTestStore struct {
	list        []Descriptor
	lastURLKey  string
	lastStatKey string
	lastDelKey  string
	closeErr    error
	closeCount  int
}

func (t *workspaceTestStore) List(mods ...ListModifier) ([]Descriptor, error) {
	opts := &ListOptions{}
	if err := ListModifiers(mods).Apply(opts); err != nil {
		return nil, err
	}
	return opts.Finalize(t.list)
}

func (t *workspaceTestStore) Stat(desc Descriptor) (Stat, error) {
	t.lastStatKey = desc.Key()
	return Stat{Size: 5, LastModified: time.Unix(123, 0), Checksum: "checksum", ChecksumAlgorithm: "sha256"}, nil
}

func (t *workspaceTestStore) DownloadURL(desc Descriptor, _ ...DownloadModifier) (*url.URL, error) {
	t.lastURLKey = desc.Key()
	return &url.URL{Path: "/" + desc.Key()}, nil
}

func (t *workspaceTestStore) UploadURL(desc Descriptor, _ ...UploadModifier) (*url.URL, http.Header, error) {
	t.lastURLKey = desc.Key()
	return &url.URL{Path: "/" + desc.Key()}, nil, nil
}

func (t *workspaceTestStore) Delete(desc Descriptor) error {
	t.lastDelKey = desc.Key()
	return nil
}

func (t *workspaceTestStore) Close() error {
	t.closeCount++
	return t.closeErr
}

type loaderOnly struct{}

func (loaderOnly) List(mods ...config.ListModifier) ([]string, error) { return nil, nil }
func (loaderOnly) Read(desc config.Descriptor) (config.Descriptor, []byte, error) {
	return desc, nil, nil
}
func (loaderOnly) Write(desc config.Descriptor, _ []byte) (config.Descriptor, error) {
	return desc, nil
}
func (loaderOnly) Delete(config.Descriptor) error { return nil }
func (loaderOnly) Close() error                   { return nil }

type recordingStreamLoader struct {
	StreamLoader
	opts config.ListOptions
}

func (l *recordingStreamLoader) List(mods ...config.ListModifier) ([]string, error) {
	l.opts = config.ListOptions{}
	if err := config.ListModifiers(mods).Apply(&l.opts); err != nil {
		return nil, err
	}
	return l.StreamLoader.List(mods...)
}

type loaderOnlyWorkspace struct{}

func (loaderOnlyWorkspace) Open(name string, namespace ...string) (config.Loader, error) {
	return loaderOnly{}, nil
}
func (loaderOnlyWorkspace) Explore(name string, namespace ...string) (config.Explorer, error) {
	return nil, errors.New("unexpected Explore call")
}
func (loaderOnlyWorkspace) ParsePath(path string) (config.ParsedPath, error) {
	return config.DefaultParsePath(path)
}
func (loaderOnlyWorkspace) Close() error { return nil }

type scopeOpenStore struct {
	closeErr    error
	closeCount  int
	lastURLKey  string
	lastStatKey string
}

func (s *scopeOpenStore) List(...ListModifier) ([]Descriptor, error) { return nil, nil }
func (s *scopeOpenStore) Stat(desc Descriptor) (Stat, error) {
	s.lastStatKey = desc.Key()
	return Stat{Size: 5, LastModified: time.Unix(123, 0), Checksum: "checksum", ChecksumAlgorithm: "sha256"}, nil
}
func (s *scopeOpenStore) DownloadURL(desc Descriptor, _ ...DownloadModifier) (*url.URL, error) {
	s.lastURLKey = desc.Key()
	return &url.URL{Path: "/" + desc.Key()}, nil
}
func (s *scopeOpenStore) UploadURL(desc Descriptor, _ ...UploadModifier) (*url.URL, http.Header, error) {
	s.lastURLKey = desc.Key()
	return &url.URL{Path: "/" + desc.Key()}, nil, nil
}
func (s *scopeOpenStore) Delete(desc Descriptor) error { return nil }
func (s *scopeOpenStore) Close() error {
	s.closeCount++
	return s.closeErr
}

type scopeWorkspace struct {
	store    Store
	openErr  error
	openName string
	openNS   []string
}

func (w *scopeWorkspace) Open(name string, namespace ...string) (Store, error) {
	w.openName = name
	w.openNS = append([]string(nil), namespace...)
	if w.openErr != nil {
		return nil, w.openErr
	}
	return w.store, nil
}
func (w *scopeWorkspace) Close() error { return nil }

func TestPrefixStoreTreatsPrefixAndKeyAsLogicalData(t *testing.T) {
	root := &workspaceTestStore{
		list: []Descriptor{
			Key("profiles/1234/avatar"),
			Key("profiles/1234/docs/resume"),
			Key("profiles/other/avatar"),
			Key("misc/root"),
		},
	}
	store := PrefixStore(root, "profiles/1234/")

	list, err := store.List()
	require.NoError(t, err)
	assert.Equal(t, []Descriptor{Key("avatar"), Key("docs/resume")}, list)

	var callbackKeys []string
	list, err = store.List(WithKey(func(desc Descriptor, _ []byte) error {
		callbackKeys = append(callbackKeys, desc.Key())
		return nil
	}))
	require.NoError(t, err)
	assert.NotNil(t, list)
	assert.Empty(t, list)
	assert.Equal(t, []string{"avatar", "docs/resume"}, callbackKeys)

	_, err = store.DownloadURL(Key("avatar"))
	require.NoError(t, err)
	assert.Equal(t, "profiles/1234/avatar", root.lastURLKey)

	stat, err := store.Stat(Key("avatar"))
	require.NoError(t, err)
	assert.Equal(t, Stat{Size: 5, LastModified: time.Unix(123, 0), Checksum: "checksum", ChecksumAlgorithm: "sha256"}, stat)
	assert.Equal(t, "profiles/1234/avatar", root.lastStatKey)

	err = store.Delete(Key("docs/resume"))
	require.NoError(t, err)
	assert.Equal(t, "profiles/1234/docs/resume", root.lastDelKey)

	assert.NoError(t, store.Close())
	assert.Equal(t, 0, root.closeCount)
}

func TestNestedListWrappersInvokeCallbackOnce(t *testing.T) {
	physical := &testBlobStore{
		list:         []Descriptor{Key("profiles%2Favatar")},
		optimizeList: true,
	}
	decoded := WrapCodecStore(physical, config.DefaultKeyCodec())
	store := PrefixStore(decoded, "profiles/")
	var keys []string

	descs, err := store.List(WithKey(func(desc Descriptor, _ []byte) error {
		keys = append(keys, desc.Key())
		return nil
	}))

	require.NoError(t, err)
	assert.NotNil(t, descs)
	assert.Empty(t, descs)
	assert.Equal(t, []string{"avatar"}, keys)
}

func ExamplePrefixStore() {
	backend := &workspaceTestStore{}
	store := PrefixStore(backend, "thumbnails/")
	_, _, _ = store.UploadURL(Key("2026/trip/photo.jpg"))
	fmt.Println(backend.lastURLKey)

	// Output:
	// thumbnails/2026/trip/photo.jpg
}

func TestPrefixStreamLoaderTreatsPrefixAndKeyAsLogicalData(t *testing.T) {
	root := memoryLoaderTest()

	writeConfigOK(t, root, config.Key("profiles/1234/avatar"), []byte("image"))

	writeConfigOK(t, root, config.Key("profiles/other/avatar"), []byte("other"))

	loader := PrefixStreamLoader(WrapStreamingLoader(root), "profiles/1234/")

	keys, err := loader.List()
	require.NoError(t, err)
	assert.Equal(t, []string{"avatar"}, keys)

	reader, err := loader.Reader("avatar")
	require.NoError(t, err)
	data, err := io.ReadAll(reader)
	require.NoError(t, err)
	assert.NoError(t, reader.Close())
	assert.Equal(t, "image", string(data))

	writer, err := loader.Writer("notes")
	require.NoError(t, err)
	_, err = writer.Write([]byte("hello"))
	require.NoError(t, err)
	require.NoError(t, writer.Commit())

	_, got, err := root.Read(config.Key("profiles/1234/notes"))
	require.NoError(t, err)
	assert.Equal(t, []byte("hello"), got)

	assert.NoError(t, loader.Close())
}

func TestPrefixStreamLoaderAbortPreservesExistingValue(t *testing.T) {
	root := memoryLoaderTest()

	writeConfigOK(t, root, config.Key("profiles/1234/avatar"), []byte("original"))
	loader := PrefixStreamLoader(WrapStreamingLoader(root), "profiles/1234/")

	writer, err := loader.Writer("avatar")
	require.NoError(t, err)
	_, err = writer.Write([]byte("replacement"))
	require.NoError(t, err)
	require.NoError(t, writer.Abort())

	reader, err := loader.Reader("avatar")
	require.NoError(t, err)
	data, err := io.ReadAll(reader)
	require.NoError(t, err)
	require.NoError(t, reader.Close())
	assert.Equal(t, []byte("original"), data)
}

func TestPrefixStreamLoaderAppliesRangesInLogicalKeySpace(t *testing.T) {
	root := memoryLoaderTest()

	for _, key := range []string{
		"profiles/1234/a",
		"profiles/1234/b",
		"profiles/1234/c",
		"profiles/other/a",
	} {

		writeConfigOK(t, root, config.Key(key), []byte(key))
	}
	recording := &recordingStreamLoader{StreamLoader: WrapStreamingLoader(root)}
	loader := PrefixStreamLoader(recording, "profiles/1234/")

	var seen []string
	keys, err := loader.List(
		config.WithStartFrom(config.Key("b")),
		config.WithOffset(1),
		config.WithLimit(1),
		config.WithKey(func(desc config.Descriptor, _ []byte) error {
			seen = append(seen, desc.Key())
			return nil
		}),
	)
	require.NoError(t, err)
	assert.Empty(t, keys)
	assert.Equal(t, []string{"c"}, seen)
	assert.Equal(t, "profiles/1234/b", recording.opts.StartFrom)
	assert.Equal(t, 1, recording.opts.Offset)
	assert.Equal(t, 1, recording.opts.Limit)
	assert.NotNil(t, recording.opts.Key)
}

func TestPrefixStreamLoaderAnchorsLimitAtPrefix(t *testing.T) {
	root := memoryLoaderTest()

	writeConfigOK(t, root, config.Key("accounts/a"), []byte("outside"))

	writeConfigOK(t, root, config.Key("profiles/1234/a"), []byte("a"))

	writeConfigOK(t, root, config.Key("profiles/1234/b"), []byte("b"))
	recording := &recordingStreamLoader{StreamLoader: WrapStreamingLoader(root)}
	loader := PrefixStreamLoader(recording, "profiles/1234/")

	keys, err := loader.List(config.WithLimit(1))

	require.NoError(t, err)
	assert.Equal(t, []string{"a"}, keys)
	assert.Equal(t, "profiles/1234/", recording.opts.StartFrom)
	assert.Equal(t, 1, recording.opts.Limit)
}

func TestPrefixStreamLoaderStreamsRelativeKeysAndData(t *testing.T) {
	root := memoryLoaderTest()

	writeConfigOK(t, root, config.Key("profiles/1234/avatar"), []byte("image"))

	writeConfigOK(t, root, config.Key("profiles/other/avatar"), []byte("other"))
	loader := PrefixStreamLoader(WrapStreamingLoader(root), "profiles/1234/")
	seen := map[string]string{}

	keys, err := loader.List(config.WithData(func(desc config.Descriptor, data []byte) error {
		seen[desc.Key()] = string(data)
		return nil
	}))

	require.NoError(t, err)
	assert.Empty(t, keys)
	assert.Equal(t, map[string]string{"avatar": "image"}, seen)
}

func TestPrefixStreamLoaderAppliesRangesBeforeDataCallback(t *testing.T) {
	root := memoryLoaderTest()

	for _, key := range []string{
		"profiles/1234/a",
		"profiles/1234/b",
		"profiles/1234/c",
		"profiles/other/b",
	} {

		writeConfigOK(t, root, config.Key(key), []byte("data:"+key))
	}
	recording := &recordingStreamLoader{StreamLoader: WrapStreamingLoader(root)}
	loader := PrefixStreamLoader(recording, "profiles/1234/")
	var seen []string

	keys, err := loader.List(
		config.WithStartFrom(config.Key("b")),
		config.WithLimit(1),
		config.WithData(func(desc config.Descriptor, data []byte) error {
			seen = append(seen, desc.Key()+"="+string(data))
			return nil
		}),
	)

	require.NoError(t, err)
	assert.Empty(t, keys)
	assert.Equal(t, []string{"b=data:profiles/1234/b"}, seen)
	assert.Equal(t, "profiles/1234/b", recording.opts.StartFrom)
	assert.Equal(t, 1, recording.opts.Limit)
	assert.NotNil(t, recording.opts.Data)
}

func TestWrapLoaderWorkspaceAdaptsConfigLoaderWorkspace(t *testing.T) {
	raw := memoryWorkspaceTest()
	ws := WrapLoaderWorkspace(raw)

	scope := NewStreamScope(ws, "profiles", "1234")
	err := scope.Run(func(loader StreamLoader) error {
		writer, err := loader.Writer("avatar")
		if err != nil {
			return err
		}
		if _, err := writer.Write([]byte("image")); err != nil {
			return err
		}
		return writer.Commit()
	})
	require.NoError(t, err)

	loader, err := raw.Open("profiles", "1234")
	require.NoError(t, err)
	streaming, ok := loader.(config.StreamingLoader)
	require.True(t, ok)
	stream := WrapStreamingLoader(streaming)

	reader, err := stream.Reader("avatar")
	require.NoError(t, err)
	data, err := io.ReadAll(reader)
	require.NoError(t, err)
	assert.NoError(t, reader.Close())
	assert.Equal(t, []byte("image"), data)
}

func TestWrapLoaderWorkspaceDelegatesFlatKeysToBackend(t *testing.T) {
	raw := memoryWorkspaceTest()
	ws := WrapLoaderWorkspace(raw)
	loader, err := ws.Open("profiles", "1234")
	require.NoError(t, err)

	writer, err := loader.Writer("images/avatar%large")
	require.NoError(t, err)
	_, err = writer.Write([]byte("image"))
	require.NoError(t, err)
	require.NoError(t, writer.Commit())

	physical, err := raw.Open("profiles", "1234")
	require.NoError(t, err)
	_, data, err := physical.Read(config.Key("images/avatar%large"))
	require.NoError(t, err)
	assert.Equal(t, []byte("image"), data)

	keys, err := loader.List(config.WithStartFrom(config.Key("images/avatar%large")), config.WithLimit(1))
	require.NoError(t, err)
	assert.Equal(t, []string{"images/avatar%large"}, keys)
}

func TestWrapLoaderWorkspaceRejectsNonStreamLoaders(t *testing.T) {
	ws := WrapLoaderWorkspace(loaderOnlyWorkspace{})
	_, err := ws.Open("profiles", "1234")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "does not implement config.StreamingLoader")
}

func TestStoreScopeRunOpensAndClosesStore(t *testing.T) {
	store := &scopeOpenStore{}
	ws := &scopeWorkspace{store: store}
	scope := NewStoreScope(ws, "profiles", "by-id").Child("1234")

	err := scope.Run(func(store Store) error {
		_, err := store.DownloadURL(Key("avatar"))
		return err
	})
	require.NoError(t, err)
	assert.Equal(t, "profiles", ws.openName)
	assert.Equal(t, []string{"by-id", "1234"}, ws.openNS)
	assert.Equal(t, "avatar", store.lastURLKey)
	assert.Equal(t, 1, store.closeCount)
}

func TestStreamScopeRunReturnsValue(t *testing.T) {
	ws := WrapLoaderWorkspace(memoryWorkspaceTest())
	scope := NewStreamScope(ws, "profiles", "1234")

	value, err := UseStream(scope, func(loader StreamLoader) (string, error) {
		writer, err := loader.Writer("doc")
		if err != nil {
			return "", err
		}
		if _, err := writer.Write([]byte("hello")); err != nil {
			return "", err
		}
		if err := writer.Commit(); err != nil {
			return "", err
		}
		reader, err := loader.Reader("doc")
		if err != nil {
			return "", err
		}
		defer reader.Close()
		data, err := io.ReadAll(reader)
		if err != nil {
			return "", err
		}
		return string(data), nil
	})

	require.NoError(t, err)
	assert.Equal(t, "hello", value)
}

func TestStoreScopeRunReturnsCallbackAndCloseErrors(t *testing.T) {
	runErr := errors.New("run failed")
	closeErr := errors.New("close failed")
	store := &scopeOpenStore{closeErr: closeErr}
	ws := &scopeWorkspace{store: store}
	scope := NewStoreScope(ws, "profiles", "1234")

	err := scope.Run(func(store Store) error {
		return runErr
	})

	assert.ErrorIs(t, err, runErr)
	assert.ErrorIs(t, err, closeErr)
}

func TestStoreScopeChildAndRoot(t *testing.T) {
	scope := NewStoreScope(nil, "profiles", "by-id")
	child := scope.Child("1234", "photos")

	assert.Equal(t, "profiles", scope.Name())
	assert.Equal(t, []string{"by-id"}, scope.Namespace())
	assert.Equal(t, "profiles", child.Name())
	assert.Equal(t, []string{"by-id", "1234", "photos"}, child.Namespace())
	assert.Equal(t, StoreRoot{
		Name:       "profiles",
		Namespaces: []string{"by-id", "1234", "photos"},
	}, child.Root())
}

func TestWrappedLoaderWorkspaceRoundTripBytes(t *testing.T) {
	root := memoryWorkspaceTest()
	ws := WrapLoaderWorkspace(root)
	loader, err := ws.Open("profiles", "1234")
	require.NoError(t, err)
	writer, err := loader.Writer("hello.txt")
	require.NoError(t, err)
	_, err = io.WriteString(writer, "world")
	require.NoError(t, err)
	require.NoError(t, writer.Commit())
	raw, err := root.Open("profiles", "1234")
	require.NoError(t, err)
	_, data, err := raw.Read(config.Key("hello.txt"))
	require.NoError(t, err)
	assert.Equal(t, []byte("world"), data)
}
