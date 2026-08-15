package directory

import (
	"io"
	"io/fs"
	"io/ioutil"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"testing"

	"github.com/ccontavalli/enkit/lib/config"
	"github.com/ccontavalli/enkit/lib/config/marshal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOpenHomeDir(t *testing.T) {
	home := t.TempDir()
	os.Clearenv()
	os.Setenv("HOME", home)
	Refresh()
	dir, err := OpenHomeDir("app", "identity")
	assert.Nil(t, err)
	assert.True(t, strings.HasPrefix(dir.path, home), "path %s", dir.path)

	dir, err = OpenHomeDir("app/name", "namespace/name")
	assert.NoError(t, err)
	assert.Equal(t, filepath.Join(home, ".config", "app%2Fname", "namespace%2Fname"), dir.path)
}

func TestOpenDir(t *testing.T) {
	dir, err := ioutil.TempDir("", "opendir")
	assert.Nil(t, err)

	hd, err := OpenDir(filepath.Join(dir, "test"))
	assert.Nil(t, err)

	confs, err := hd.List()
	assert.Nil(t, err)
	assert.Equal(t, 0, len(confs))

	_, data, err := hd.Read(config.Key("test"))
	assert.True(t, os.IsNotExist(err))
	assert.Equal(t, 0, len(data))

	err = hd.Delete(config.Key("test"))
	assert.True(t, os.IsNotExist(err))

	quote := []byte("the burden of proof has to be placed on authority, and that it should be dismantled if that burden cannot be met")
	_, err = hd.Write(config.Key("test"), quote)
	assert.Nil(t, err)

	_, data, err = hd.Read(config.Key("test"))
	assert.Nil(t, err)
	assert.Equal(t, quote, data)

	confs, err = hd.List()
	assert.Nil(t, err)
	assert.Equal(t, []string{"test"}, confs)

	err = hd.Delete(config.Key("test"))
	assert.Nil(t, err)

	confs, err = hd.List()
	assert.Nil(t, err)
	assert.Equal(t, []string{}, confs)
}

func TestAtomicSupportResolvedAtConstruction(t *testing.T) {
	assert.Equal(t, atomicPlatformSupported, New("").atomic)
	assert.False(t, New("", WithAtomic(false)).atomic)
	assert.Equal(t, atomicPlatformSupported, New("", WithAtomic(true)).atomic)

	store, err := OpenDir(t.TempDir())
	require.NoError(t, err)
	assert.Equal(t, atomicPlatformSupported, store.atomic)
}

func TestOpenDirStreamsKeysWithCallback(t *testing.T) {
	hd, err := OpenDir(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := hd.Write(config.Key("one"), []byte("1")); err != nil {
		t.Fatal(err)
	}
	if _, err := hd.Write(config.Key("two"), []byte("2")); err != nil {
		t.Fatal(err)
	}
	var seen []string
	keys, err := hd.List(config.WithKey(func(desc config.Descriptor, _ []byte) error {
		seen = append(seen, desc.Key())
		return nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != 0 {
		t.Fatalf("expected no accumulated keys, got %v", keys)
	}
	sort.Strings(seen)
	if !reflect.DeepEqual(seen, []string{"one", "two"}) {
		t.Fatalf("unexpected callback keys %v", seen)
	}
}

func TestOpenDirDoesNotCreateDirectory(t *testing.T) {
	dir, err := ioutil.TempDir("", "opendir")
	assert.Nil(t, err)

	path := filepath.Join(dir, "missing")
	hd, err := OpenDir(path)
	assert.Nil(t, err)

	_, err = os.Stat(path)
	assert.True(t, os.IsNotExist(err))

	_, _, err = hd.Read(config.Key("test"))
	assert.True(t, os.IsNotExist(err))

	_, err = os.Stat(path)
	assert.True(t, os.IsNotExist(err))
}

func TestOpenDirReadsExistingDirectoryWithoutWrite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "existing")
	assert.NoError(t, os.MkdirAll(path, 0770))
	assert.NoError(t, os.WriteFile(filepath.Join(path, "test"), []byte("payload"), 0660))

	hd, err := OpenDir(path)
	assert.NoError(t, err)

	_, data, err := hd.Read(config.Key("test"))
	assert.NoError(t, err)
	assert.Equal(t, []byte("payload"), data)

	confs, err := hd.List()
	assert.NoError(t, err)
	assert.Equal(t, []string{"test"}, confs)
}

func TestDirectoryStreamIO(t *testing.T) {
	dir, err := ioutil.TempDir("", "stream")
	assert.Nil(t, err)

	hd, err := OpenDir(dir)
	assert.Nil(t, err)

	writer, err := hd.Writer(config.Key("streamed"))
	assert.Nil(t, err)
	if err != nil {
		return
	}

	payload := []byte("streamed payload")
	_, err = writer.Write(payload)
	assert.Nil(t, err)
	assert.Nil(t, writer.Commit())

	reader, err := hd.Reader(config.Key("streamed"))
	assert.Nil(t, err)
	if err != nil {
		return
	}
	defer reader.Close()

	readPayload, err := io.ReadAll(reader)
	assert.Nil(t, err)
	assert.Equal(t, payload, readPayload)
}

func TestDirectoryStreamAbortPreservesExistingValue(t *testing.T) {
	hd, err := OpenDir(t.TempDir())
	assert.NoError(t, err)

	_, err = hd.Write(config.Key("streamed"), []byte("original"))
	assert.NoError(t, err)

	writer, err := hd.Writer(config.Key("streamed"))
	assert.NoError(t, err)
	_, err = writer.Write([]byte("replacement"))
	assert.NoError(t, err)

	_, data, err := hd.Read(config.Key("streamed"))
	assert.NoError(t, err)
	assert.Equal(t, []byte("original"), data)

	assert.NoError(t, writer.Abort())
	_, data, err = hd.Read(config.Key("streamed"))
	assert.NoError(t, err)
	assert.Equal(t, []byte("original"), data)
}

func TestDirectoryStoreEncodesParentTraversalAsFlatKey(t *testing.T) {
	dir, err := ioutil.TempDir("", "opendir")
	assert.Nil(t, err)

	hd, err := OpenDir(dir)
	assert.Nil(t, err)
	_, err = hd.Write(config.Key("../escape"), []byte("payload"))
	assert.NoError(t, err)

	data, err := os.ReadFile(filepath.Join(dir, "..%2Fescape"))
	assert.NoError(t, err)
	assert.Equal(t, []byte("payload"), data)

	_, err = os.Stat(filepath.Join(filepath.Dir(dir), "escape"))
	assert.True(t, os.IsNotExist(err))
}

func TestDirectoryStoreEncodesSymlinkPathAsFlatKey(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation is not reliably available on windows test hosts")
	}

	root, err := ioutil.TempDir("", "root")
	assert.Nil(t, err)
	outside, err := ioutil.TempDir("", "outside")
	assert.Nil(t, err)

	err = os.Symlink(outside, filepath.Join(root, "escape"))
	assert.Nil(t, err)

	hd, err := OpenDir(root)
	assert.Nil(t, err)
	_, err = hd.Write(config.Key("escape/payload"), []byte("payload"))
	assert.NoError(t, err)

	data, err := os.ReadFile(filepath.Join(root, "escape%2Fpayload"))
	assert.NoError(t, err)
	assert.Equal(t, []byte("payload"), data)

	_, err = os.Stat(filepath.Join(outside, "payload"))
	assert.True(t, os.IsNotExist(err))
}

func TestWorkspaceSeparatesScopeComponentsFromFlatKeys(t *testing.T) {
	root := t.TempDir()
	workspace := New(root)
	loader, err := workspace.Open("app/name", "namespace/name")
	require.NoError(t, err)

	_, err = loader.Write(config.Key("key/name%"), []byte("payload"))
	require.NoError(t, err)

	physical := filepath.Join(root, "app%2Fname", "namespace%2Fname", "key%2Fname%25")
	data, err := os.ReadFile(physical)
	require.NoError(t, err)
	assert.Equal(t, []byte("payload"), data)

	keys, err := loader.List()
	require.NoError(t, err)
	assert.Equal(t, []string{"key/name%"}, keys)

	explorer, err := workspace.Explore("app/name")
	require.NoError(t, err)
	namespaces, err := explorer.List()
	require.NoError(t, err)
	require.Len(t, namespaces, 1)
	assert.Equal(t, "namespace/name", namespaces[0].Key())
}

func TestWorkspaceRawCodecAccessesLegacyKeyNames(t *testing.T) {
	root := t.TempDir()
	workspace := New(root, WithKeyCodec(config.IdentityKeyCodec{}))
	loader, err := workspace.Open("app", "namespace")
	require.NoError(t, err)

	_, err = loader.Write(config.Key("legacy%name"), []byte("payload"))
	require.NoError(t, err)

	_, err = os.Stat(filepath.Join(root, "app", "namespace", "legacy%name"))
	require.NoError(t, err)
	keys, err := loader.List()
	require.NoError(t, err)
	assert.Equal(t, []string{"legacy%name"}, keys)
}

func TestWorkspaceRawCodecParsePathKeepsPercentEscapes(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "etc"), 0770))
	target := filepath.Join(root, "etc", "config%2Fprod.toml")
	require.NoError(t, os.WriteFile(target, []byte("name = \"raw\"\n"), 0660))

	workspace := New(root, WithKeyCodec(config.IdentityKeyCodec{}))
	storeWorkspace := config.NewMulti(workspace, marshal.Toml)
	parsed, err := storeWorkspace.ParsePath(target)
	require.NoError(t, err)
	assert.Equal(t, "/", parsed.AppName)
	assert.Equal(t, []string{"etc"}, parsed.Namespaces)
	assert.Equal(t, "config%2Fprod", parsed.Descriptor.Key())

	store, err := parsed.OpenStore(storeWorkspace)
	require.NoError(t, err)
	defer store.Close()
	var got struct {
		Name string `toml:"name"`
	}
	_, err = store.Unmarshal(parsed.Descriptor, &got)
	require.NoError(t, err)
	assert.Equal(t, "raw", got.Name)
}

func TestWorkspaceScopeCodecAccessesLegacyDirectoryNames(t *testing.T) {
	root := t.TempDir()
	workspace := New(root, WithScopeCodec(config.IdentityKeyCodec{}))
	loader, err := workspace.Open("app%name", "namespace%name")
	require.NoError(t, err)

	_, err = loader.Write(config.Key("key"), []byte("payload"))
	require.NoError(t, err)

	_, err = os.Stat(filepath.Join(root, "app%name", "namespace%name", "key"))
	require.NoError(t, err)
	explorer, err := workspace.Explore("app%name")
	require.NoError(t, err)
	namespaces, err := explorer.List()
	require.NoError(t, err)
	require.Len(t, namespaces, 1)
	assert.Equal(t, "namespace%name", namespaces[0].Key())
}

func TestWorkspaceCodecModifiersRejectNil(t *testing.T) {
	workspace := &Workspace{}
	require.EqualError(t, WithKeyCodec(nil)(workspace), "directory key codec is required")
	require.EqualError(t, WithScopeCodec(nil)(workspace), "directory scope codec is required")
}

func TestDirectoryStoreCloseMakesFutureOperationsFail(t *testing.T) {
	dir := t.TempDir()

	hd, err := OpenDir(dir)
	assert.NoError(t, err)
	assert.NoError(t, hd.Close())

	_, _, err = hd.Read(config.Key("test"))
	assert.ErrorIs(t, err, fs.ErrClosed)
	_, err = hd.Write(config.Key("test"), []byte("payload"))
	assert.ErrorIs(t, err, fs.ErrClosed)

	_, err = hd.List()
	assert.ErrorIs(t, err, fs.ErrClosed)
}

func TestMutateLockedCallsMutationWhenPathIsMissing(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	require.NoError(t, err)
	defer root.Close()

	called := false
	require.NoError(t, mutateLocked(root, "missing", nil, func() error {
		called = true
		return nil
	}))
	assert.True(t, called)

	expectedInfo, err := root.Stat(".")
	require.NoError(t, err)
	expected := &atomicDescriptor{
		AtomicDescriptorBase: config.AtomicDescriptorBase{Descriptor: config.Key("missing")},
		info:                 expectedInfo,
	}
	called = false
	err = mutateLocked(root, "missing", expected, func() error {
		called = true
		return nil
	})
	assert.ErrorIs(t, err, config.ErrConflict)
	assert.False(t, called)
}

func TestMutateLockedRejectsReplacedExpectedFile(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "item"), []byte("first"), 0o600))
	root, err := os.OpenRoot(dir)
	require.NoError(t, err)
	defer root.Close()

	expectedInfo, err := root.Stat("item")
	require.NoError(t, err)
	expected := &atomicDescriptor{
		AtomicDescriptorBase: config.AtomicDescriptorBase{Descriptor: config.Key("item")},
		info:                 expectedInfo,
	}
	require.NoError(t, os.WriteFile(filepath.Join(dir, "replacement"), []byte("second"), 0o600))
	require.NoError(t, root.Rename("replacement", "item"))

	called := false
	err = mutateLocked(root, "item", expected, func() error {
		called = true
		return nil
	})
	assert.ErrorIs(t, err, config.ErrConflict)
	assert.False(t, called)
}
