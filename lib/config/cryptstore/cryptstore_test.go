package cryptstore

import (
	"errors"
	"math/rand"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ccontavalli/enkit/lib/config"
	"github.com/ccontavalli/enkit/lib/config/directory"
	"github.com/ccontavalli/enkit/lib/config/marshal"
	"github.com/ccontavalli/enkit/lib/config/memory"
	"github.com/ccontavalli/enkit/lib/kflags"
	"github.com/ccontavalli/enkit/lib/token"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func memoryLoaderTest(t testing.TB, mods ...memory.Modifier) *memory.Loader {
	mods = append(mods, memory.WithRng(rand.New(rand.NewSource(1))))
	loader, err := memory.Open(mods...)
	require.NoError(t, err)
	return loader
}

func memoryWorkspaceTest(t testing.TB) *memory.Workspace {
	workspace, err := memory.NewMarshal(memory.WithRng(rand.New(rand.NewSource(1))))
	require.NoError(t, err)
	return workspace
}

func writeOK(t testing.TB, loader config.Loader, desc config.Descriptor, data []byte) config.Descriptor {
	written, err := loader.Write(desc, data)
	require.NoError(t, err)
	return written
}

func marshalOK(t testing.TB, store config.Store, desc config.Descriptor, value any) config.Descriptor {
	written, err := store.Marshal(desc, value)
	require.NoError(t, err)
	return written
}

type testConfig struct {
	Value string `json:"value"`
}

var testSIVKey = []byte("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")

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

type reverseKeyCodec struct{}

func (reverseKeyCodec) Encode(key string) (string, error) {
	if key == "" {
		return key, nil
	}
	out := []byte(key)
	for i, b := range out {
		if b >= 'a' && b <= 'z' {
			out[i] = 'z' - (b - 'a')
		}
	}
	return string(out), nil
}

func (c reverseKeyCodec) Decode(key string) (string, error) {
	return c.Encode(key)
}

type failingKeyCodec struct {
	err error
}

func (c failingKeyCodec) Encode(string) (string, error) {
	return "", c.err
}

func (c failingKeyCodec) Decode(string) (string, error) {
	return "", c.err
}

func mustValueEncoder(t *testing.T) token.BinaryEncoder {
	t.Helper()
	encoder, err := NewRandomSymmetricValueEncoder(rand.New(rand.NewSource(1234)), []byte("0123456789abcdef0123456789abcdef"))
	require.NoError(t, err)
	return encoder
}

func TestRegisterIncludesCryptstoreFlags(t *testing.T) {
	flags := DefaultFlags()
	set := newCaptureFlagSet()
	flags.Register(set, "")

	mode, ok := set.strings["config-store-crypt-key-mode"]
	if assert.True(t, ok, "key mode flag was not registered") {
		assert.Equal(t, KeyModePlain, *mode)
	}

	_, ok = set.byteFiles["config-store-crypt-key-encryption-key"]
	assert.True(t, ok, "key encryption key flag was not registered")

	_, ok = set.byteFiles["config-store-crypt-value-encryption-key"]
	assert.True(t, ok, "value encryption key flag was not registered")

	_, ok = set.bools["config-store-crypt-value-deterministic"]
	assert.True(t, ok, "deterministic value flag was not registered")
}

func TestFromFlagsUsesPlainKeysByDefault(t *testing.T) {
	raw := memoryLoaderTest(t)
	flags := DefaultFlags()
	flags.ValueEncryptionKey = []byte("0123456789abcdef0123456789abcdef")

	wrapped, err := NewLoader(raw, FromFlags(flags, rand.New(rand.NewSource(1234))))
	require.NoError(t, err)

	writeOK(t, wrapped, config.Key("a/b"), []byte("top-secret"))

	_, stored, err := raw.Read(config.Key("a/b"))
	require.NoError(t, err)
	assert.NotContains(t, string(stored), "top-secret")

	_, plain, err := wrapped.Read(config.Key("a/b"))
	require.NoError(t, err)
	assert.Equal(t, "top-secret", string(plain))
}

func TestFromFlagsBuildsDeterministicTokenKeyCodec(t *testing.T) {
	raw := memoryLoaderTest(t)
	flags := DefaultFlags()
	flags.KeyMode = KeyModeDeterministicToken
	flags.KeyEncryptionKey = testSIVKey
	flags.ValueEncryptionKey = []byte("0123456789abcdef0123456789abcdef")

	wrapped, err := NewLoader(raw, FromFlags(flags, rand.New(rand.NewSource(1234))))
	require.NoError(t, err)

	writeOK(t, wrapped, config.Key("a"), []byte("payload-a"))

	writeOK(t, wrapped, config.Key("b"), []byte("payload-b"))

	rawKeys, err := raw.List()
	require.NoError(t, err)
	assert.NotContains(t, rawKeys, "a")
	assert.NotContains(t, rawKeys, "b")

	keys, err := wrapped.List(config.WithStartFrom(config.Key("b")), config.WithLimit(1))
	require.NoError(t, err)
	assert.Equal(t, []string{"b"}, keys)
}

func TestFromFlagsSupportsDeterministicValues(t *testing.T) {
	raw := memoryLoaderTest(t)
	flags := DefaultFlags()
	flags.ValueEncryptionKey = testSIVKey
	flags.ValueDeterministic = true

	wrapped, err := NewLoader(raw, FromFlags(flags, nil))
	require.NoError(t, err)

	writeOK(t, wrapped, config.Key("a"), []byte("same-value"))

	writeOK(t, wrapped, config.Key("b"), []byte("same-value"))

	_, storedA, err := raw.Read(config.Key("a"))
	require.NoError(t, err)
	_, storedB, err := raw.Read(config.Key("b"))
	require.NoError(t, err)
	assert.Equal(t, storedA, storedB)
}

func TestFromFlagsRandomizesValuesByDefault(t *testing.T) {
	raw := memoryLoaderTest(t)
	flags := DefaultFlags()
	flags.ValueEncryptionKey = []byte("0123456789abcdef0123456789abcdef")

	wrapped, err := NewLoader(raw, FromFlags(flags, rand.New(rand.NewSource(1234))))
	require.NoError(t, err)

	writeOK(t, wrapped, config.Key("a"), []byte("same-value"))

	writeOK(t, wrapped, config.Key("b"), []byte("same-value"))

	_, storedA, err := raw.Read(config.Key("a"))
	require.NoError(t, err)
	_, storedB, err := raw.Read(config.Key("b"))
	require.NoError(t, err)
	assert.NotEqual(t, storedA, storedB)
}

func TestFromFlagsRejectsUnknownKeyMode(t *testing.T) {
	raw := memoryLoaderTest(t)
	flags := DefaultFlags()
	flags.KeyMode = "invalid"
	flags.ValueEncryptionKey = []byte("0123456789abcdef0123456789abcdef")

	_, err := NewLoader(raw, FromFlags(flags, rand.New(rand.NewSource(1234))))
	require.EqualError(t, err, "unknown cryptstore key mode: invalid")
}

func TestFromFlagsRejectsMissingValueEncryptionKey(t *testing.T) {
	raw := memoryLoaderTest(t)
	flags := DefaultFlags()

	_, err := NewLoader(raw, FromFlags(flags, rand.New(rand.NewSource(1234))))
	require.EqualError(t, err, "value encryption key is required")
}

func TestFromFlagsRejectsInvalidDeterministicValueKey(t *testing.T) {
	raw := memoryLoaderTest(t)
	flags := DefaultFlags()
	flags.ValueEncryptionKey = []byte("0123456789abcdef0123456789abcdef")
	flags.ValueDeterministic = true

	_, err := NewLoader(raw, FromFlags(flags, nil))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid key size 32")
}

func TestLoaderWrapEncryptsAtRest(t *testing.T) {
	raw := memoryLoaderTest(t)
	wrapped, err := NewLoader(raw, WithValueEncoder(mustValueEncoder(t)))
	require.NoError(t, err)
	_, err = wrapped.Write(config.Key("a/b"), []byte("top-secret"))
	require.NoError(t, err)

	_, stored, err := raw.Read(config.Key("a/b"))
	require.NoError(t, err)
	assert.NotContains(t, string(stored), "top-secret")

	_, plain, err := wrapped.Read(config.Key("a/b"))
	require.NoError(t, err)
	assert.Equal(t, "top-secret", string(plain))
}

func TestLoaderWrapPreservesListWithPlainKeyCodec(t *testing.T) {
	raw := memoryLoaderTest(t)
	wrapped, err := NewLoader(raw, WithValueEncoder(mustValueEncoder(t)))
	require.NoError(t, err)

	for _, key := range []string{"a", "b", "c"} {

		writeOK(t, wrapped, config.Key(key), []byte("payload-"+key))
	}

	keys, err := wrapped.List(config.WithStartFrom(config.Key("b")), config.WithLimit(1))
	require.NoError(t, err)
	require.Equal(t, []string{"b"}, keys)
}

func TestLoaderWrapDeterministicKeyCodecImplementsListFallback(t *testing.T) {
	raw := memoryLoaderTest(t)
	kcodec, err := NewDeterministicTokenKeyCodec(testSIVKey)
	require.NoError(t, err)
	wrapped, err := NewLoader(raw, WithKeyCodec(kcodec), WithValueEncoder(mustValueEncoder(t)))
	require.NoError(t, err)

	for _, key := range []string{"a", "b", "c"} {

		writeOK(t, wrapped, config.Key(key), []byte("payload-"+key))
	}

	rawKeys, err := raw.List()
	require.NoError(t, err)
	require.NotContains(t, rawKeys, "a")
	require.NotContains(t, rawKeys, "b")
	require.NotContains(t, rawKeys, "c")

	keys, err := wrapped.List(config.WithStartFrom(config.Key("b")), config.WithLimit(1))
	require.NoError(t, err)
	require.Equal(t, []string{"b"}, keys)
}

func TestLoaderWorkspaceWrapForwardsParsePath(t *testing.T) {
	root, err := os.MkdirTemp("", "cryptstore-parsepath")
	require.NoError(t, err)
	defer os.RemoveAll(root)

	wrapped, err := NewLoaderWorkspace(directory.New(root), WithValueEncoder(mustValueEncoder(t)))
	require.NoError(t, err)

	parsed, err := wrapped.ParsePath(filepath.Join(root, "etc", "enproxy.yaml"))
	require.NoError(t, err)
	assert.Equal(t, "/", parsed.AppName)
	assert.Equal(t, []string{"etc"}, parsed.Namespaces)
	assert.Equal(t, "enproxy", parsed.Descriptor.Key())

	hinted, ok := parsed.Descriptor.(config.RequestedFormatDescriptor)
	if assert.True(t, ok) {
		assert.Equal(t, "yaml", hinted.Format())
	}
}

func TestLoaderWrapPropagatesKeyCodecEncodeError(t *testing.T) {
	raw := memoryLoaderTest(t)
	boom := errors.New("boom")
	wrapped, err := NewLoader(raw, WithKeyCodec(failingKeyCodec{err: boom}), WithValueEncoder(mustValueEncoder(t)))
	require.NoError(t, err)
	_, err = wrapped.Write(config.Key("a"), []byte("payload-a"))
	require.ErrorIs(t, err, boom)
}

func TestLoaderWrapDeterministicKeyCodecPreservesEmptyKeyInList(t *testing.T) {
	raw := memoryLoaderTest(t)
	kcodec, err := NewDeterministicTokenKeyCodec(testSIVKey)
	require.NoError(t, err)
	wrapped, err := NewLoader(raw, WithKeyCodec(kcodec), WithValueEncoder(mustValueEncoder(t)))
	require.NoError(t, err)

	writeOK(t, wrapped, config.Key(""), []byte("payload-empty"))

	writeOK(t, wrapped, config.Key("b"), []byte("payload-b"))

	keys, err := wrapped.List()
	require.NoError(t, err)
	assert.Equal(t, []string{"", "b"}, keys)
}

func TestLoaderWrapDeterministicKeyCodecListFailsOnCorruptKey(t *testing.T) {
	raw := memoryLoaderTest(t)
	kcodec, err := NewDeterministicTokenKeyCodec(testSIVKey)
	require.NoError(t, err)
	wrapped, err := NewLoader(raw, WithKeyCodec(kcodec), WithValueEncoder(mustValueEncoder(t)))
	require.NoError(t, err)

	writeOK(t, wrapped, config.Key("a"), []byte("payload-a"))

	writeOK(t, raw, config.Key("not-valid-token"), []byte("junk"))

	_, err = wrapped.List()
	require.Error(t, err)
}

func TestLoaderWrapNonOptimizingCodecPreservesPlaintextListSemantics(t *testing.T) {
	raw := memoryLoaderTest(t)
	wrapped, err := NewLoader(raw, WithKeyCodec(reverseKeyCodec{}), WithValueEncoder(mustValueEncoder(t)))
	require.NoError(t, err)

	for _, key := range []string{"a", "b", "c", "d"} {

		writeOK(t, wrapped, config.Key(key), []byte("payload-"+key))
	}

	rawKeys, err := raw.List()
	require.NoError(t, err)
	assert.Equal(t, []string{"w", "x", "y", "z"}, rawKeys)

	keys, err := wrapped.List(
		config.WithStartFrom(config.Key("b")),
		config.WithOffset(1),
		config.WithLimit(2),
	)
	require.NoError(t, err)
	assert.Equal(t, []string{"c", "d"}, keys)
}

func TestLoaderWrapKeyCallbackPreservesPlaintextListSemantics(t *testing.T) {
	raw := memoryLoaderTest(t)
	wrapped, err := NewLoader(raw, WithKeyCodec(reverseKeyCodec{}), WithValueEncoder(mustValueEncoder(t)))
	require.NoError(t, err)

	for _, key := range []string{"a", "b", "c", "d"} {

		writeOK(t, wrapped, config.Key(key), []byte("payload-"+key))
	}

	var seen []string
	keys, err := wrapped.List(
		config.WithStartFrom(config.Key("b")),
		config.WithOffset(1),
		config.WithLimit(2),
		config.WithKey(func(desc config.Descriptor, _ []byte) error {
			seen = append(seen, desc.Key())
			return nil
		}),
	)
	require.NoError(t, err)
	assert.Empty(t, keys)
	assert.Equal(t, []string{"c", "d"}, seen)
}

func TestLoaderWrapComposesWithSimpleStore(t *testing.T) {
	raw := memoryLoaderTest(t)
	loader, err := NewLoader(raw, WithValueEncoder(mustValueEncoder(t)))
	require.NoError(t, err)
	store := config.OpenSimple(loader, marshal.Json)

	marshalOK(t, store, config.Key("a"), testConfig{Value: "one"})

	marshalOK(t, store, config.Key("b"), testConfig{Value: "two"})

	var out testConfig
	desc, err := store.Unmarshal(config.Key("a"), &out)
	require.NoError(t, err)
	require.Equal(t, "a", desc.Key())
	require.Equal(t, "one", out.Value)

	var gotKeys []string
	var listed config.Descriptor
	var target testConfig
	_, err = store.List(
		config.WithStartFrom(config.Key("b")),
		config.WithLimit(1),
		config.Unmarshal(&target, func(desc config.Descriptor, value *testConfig) error {
			listed = desc
			gotKeys = append(gotKeys, desc.Key()+"="+value.Value)
			return nil
		}),
	)
	require.NoError(t, err)
	require.Equal(t, []string{"b=two"}, gotKeys)
	require.NotNil(t, listed)
	_, atomic := listed.(config.AtomicDescriptor)
	assert.True(t, atomic)

	marshalOK(t, store, config.Key("b"), testConfig{Value: "changed"})

	failed, err := store.Marshal(listed, testConfig{Value: "stale"})
	assert.ErrorIs(t, err, config.ErrConflict)
	assert.Nil(t, failed)
}

func TestLoaderWrapComposesWithMultiFormatAtomicDescriptors(t *testing.T) {
	raw := memoryLoaderTest(t)
	loader, err := NewLoader(raw, WithValueEncoder(mustValueEncoder(t)))
	require.NoError(t, err)
	store := config.OpenMulti(loader, marshal.Json, marshal.Toml)

	written := marshalOK(t, store, config.Key("item"), testConfig{Value: "initial"})
	assert.True(t, config.IsAtomic(written))
	var firstValue, secondValue testConfig
	first, err := store.Unmarshal(config.Atomic(config.Key("item")), &firstValue)
	require.NoError(t, err)
	second, err := store.Unmarshal(config.Atomic(config.Key("item")), &secondValue)
	require.NoError(t, err)
	assert.True(t, config.IsAtomic(first))
	assert.Equal(t, "initial", firstValue.Value)
	assert.Equal(t, "initial", secondValue.Value)

	marshalOK(t, store, first, testConfig{Value: "updated"})
	_, err = store.Marshal(second, testConfig{Value: "stale"})
	assert.ErrorIs(t, err, config.ErrConflict)
	var conflict *config.ConflictError
	require.ErrorAs(t, err, &conflict)
	require.NotNil(t, conflict.Current)
	assert.Equal(t, "item", conflict.Current.Key())

	marshalOK(t, store, conflict.Current, testConfig{Value: "retried"})

	var listed config.Descriptor
	var target testConfig
	result, err := store.List(config.Unmarshal(&target, func(desc config.Descriptor, value *testConfig) error {
		listed = desc
		assert.Equal(t, "retried", value.Value)
		return nil
	}))
	require.NoError(t, err)
	assert.Empty(t, result)
	require.NotNil(t, listed)
	assert.True(t, config.IsAtomic(listed))

	marshalOK(t, store, config.Key("item"), testConfig{Value: "changed"})

	failed, err := store.Marshal(listed, testConfig{Value: "stale-list"})
	assert.ErrorIs(t, err, config.ErrConflict)
	assert.Nil(t, failed)
}

func TestLoaderWrapListPreservesNonAtomicDescriptor(t *testing.T) {
	raw := memoryLoaderTest(t, memory.WithAtomic(false))
	loader, err := NewLoader(raw, WithValueEncoder(mustValueEncoder(t)))
	require.NoError(t, err)
	store := config.OpenSimple(loader, marshal.Json)

	marshalOK(t, store, config.Key("item"), testConfig{Value: "one"})
	var listed config.Descriptor
	var target testConfig
	_, err = store.List(config.Unmarshal(&target, func(desc config.Descriptor, _ *testConfig) error {
		listed = desc
		return nil
	}))
	require.NoError(t, err)
	require.NotNil(t, listed)
	_, atomic := listed.(config.AtomicDescriptor)
	assert.False(t, atomic)

	marshalOK(t, store, listed, testConfig{Value: "two"})
}

func TestLoaderWrapSimpleStorePreservesPlaintextListSemantics(t *testing.T) {
	raw := memoryLoaderTest(t)
	loader, err := NewLoader(raw, WithKeyCodec(reverseKeyCodec{}), WithValueEncoder(mustValueEncoder(t)))
	require.NoError(t, err)
	store := config.OpenSimple(loader, marshal.Json)

	marshalOK(t, store, config.Key("a"), testConfig{Value: "one"})

	marshalOK(t, store, config.Key("b"), testConfig{Value: "two"})

	marshalOK(t, store, config.Key("c"), testConfig{Value: "three"})

	marshalOK(t, store, config.Key("d"), testConfig{Value: "four"})

	var got []string
	var target testConfig
	descs, err := store.List(
		config.WithStartFrom(config.Key("b")),
		config.WithOffset(1),
		config.WithLimit(2),
		config.Unmarshal(&target, func(desc config.Descriptor, value *testConfig) error {
			got = append(got, desc.Key()+"="+value.Value)
			return nil
		}),
	)
	require.NoError(t, err)
	assert.Empty(t, descs)
	assert.Equal(t, []string{"c=three", "d=four"}, got)
}

func TestWrapLoaderReturnsErrorInsteadOfPanicking(t *testing.T) {
	wrapped, err := WrapLoader(nil, WithValueEncoder(mustValueEncoder(t)))
	require.Error(t, err)
	assert.Nil(t, wrapped)
}

func TestWrapLoaderWorkspaceReturnsErrorInsteadOfPanicking(t *testing.T) {
	wrapped, err := WrapLoaderWorkspace(nil, WithValueEncoder(mustValueEncoder(t)))
	require.Error(t, err)
	assert.Nil(t, wrapped)
}
