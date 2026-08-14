package revision

import (
	"encoding/binary"
	"math/rand"
	"testing"

	"github.com/ccontavalli/enkit/lib/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGeneratorRequiresRNG(t *testing.T) {
	_, err := NewGenerator(nil)
	assert.ErrorIs(t, err, ErrGeneratorRequired)
}

func TestGeneratorIsDeterministic(t *testing.T) {
	expected := rand.New(rand.NewSource(7)).Uint64()
	first, err := NewGenerator(rand.New(rand.NewSource(7)))
	require.NoError(t, err)
	second, err := NewGenerator(rand.New(rand.NewSource(7)))
	require.NoError(t, err)
	actual := first.New()
	assert.Equal(t, expected, binary.LittleEndian.Uint64(actual.Encode()))
	assert.Equal(t, actual, second.New())
}

func TestRevisionIncrementAndEncoding(t *testing.T) {
	encoded := make([]byte, Size)
	binary.LittleEndian.PutUint64(encoded, 42)
	revision, err := Decode(encoded)
	require.NoError(t, err)
	assert.Equal(t, encoded, revision.Encode())
	assert.Equal(t, int64(42), revision.Int64())
	fromInteger := FromInt64(42)
	assert.True(t, revision.Equal(fromInteger))

	next := revision.Next()
	nextEncoded := next.Encode()
	assert.Equal(t, uint64(43), binary.LittleEndian.Uint64(nextEncoded))
	assert.False(t, revision.Equal(next))
}

func TestRevisionRejectsMalformedValuesAndWraps(t *testing.T) {
	_, err := Decode(nil)
	assert.Error(t, err)
	zero, err := Decode(make([]byte, Size))
	require.NoError(t, err)
	assert.Equal(t, make([]byte, Size), zero.Encode())

	encoded := make([]byte, Size)
	binary.LittleEndian.PutUint64(encoded, ^uint64(0))
	revision, err := Decode(encoded)
	require.NoError(t, err)
	assert.Equal(t, Revision{}, revision.Next())

	negative := FromInt64(-1)
	assert.Equal(t, encoded, negative.Encode())
}

func TestRevisionDataAndDescriptor(t *testing.T) {
	generator, err := NewGenerator(rand.New(rand.NewSource(9)))
	require.NoError(t, err)
	revision := generator.New()
	encoded := EncodeData(revision, []byte("value"))
	decoded, data, err := DecodeData(encoded)
	require.NoError(t, err)
	assert.True(t, revision.Equal(decoded))
	assert.Equal(t, []byte("value"), data)

	inner := config.Key("item")
	desc := NewDescriptor(inner, revision)
	assert.True(t, config.IsAtomic(desc))
	assert.Equal(t, "item", desc.Key())
	assert.Equal(t, inner, desc.Unwrap())
	assert.True(t, revision.Equal(desc.Revision()))
}
