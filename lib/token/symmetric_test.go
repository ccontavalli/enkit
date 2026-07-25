package token

import (
	"context"
	"math/rand"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestSymmetric(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	be, err := NewSymmetricEncoder(rng)
	assert.Nil(t, be)
	assert.NotNil(t, err)

	be, err = NewSymmetricEncoder(rng, WithGeneratedSymmetricKey(12))
	assert.Nil(t, be)
	assert.NotNil(t, err)

	be, err = NewSymmetricEncoder(rng, WithGeneratedSymmetricKey(128))
	assert.NotNil(t, be)
	assert.Nil(t, err)

	data, err := be.Encode([]byte{1, 2, 3, 4})
	assert.Nil(t, err)
	_, original, err := be.Decode(context.Background(), data)
	assert.Nil(t, err)
	assert.Equal(t, []byte{1, 2, 3, 4}, original)
}

func TestSymmetricGCMUsesNewNonceForEachEncode(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	key, err := GenerateSymmetricKey(rng, 128)
	assert.NoError(t, err)
	if err != nil {
		return
	}

	be, err := NewSymmetricEncoder(rng, UseSymmetricKey(key))
	assert.NoError(t, err)
	if err != nil {
		return
	}
	gcm, ok := be.(*gcmEncoder)
	assert.True(t, ok)
	if !ok {
		return
	}

	encoded1, err := be.Encode([]byte("payload"))
	assert.NoError(t, err)
	if err != nil {
		return
	}
	encoded2, err := be.Encode([]byte("payload"))
	assert.NoError(t, err)
	if err != nil {
		return
	}

	assert.NotEqual(t, encoded1, encoded2)
	assert.NotEqual(t, encoded1[:gcm.cipher.NonceSize()], encoded2[:gcm.cipher.NonceSize()])
}

func TestSymmetricDeterministicEncryptionUsesAESSIV(t *testing.T) {
	rng := rand.New(rand.NewSource(2))
	key, err := GenerateSymmetricKey(rng, 512)
	assert.NoError(t, err)
	if err != nil {
		return
	}

	be, err := NewSymmetricEncoder(
		rng,
		UseSymmetricKey(key),
		WithDeterministicEncryption(),
	)
	assert.NoError(t, err)
	if err != nil {
		return
	}

	encoded1, err := be.Encode([]byte("payload"))
	assert.NoError(t, err)
	if err != nil {
		return
	}
	encoded2, err := be.Encode([]byte("payload"))
	assert.NoError(t, err)
	if err != nil {
		return
	}

	assert.Equal(t, encoded1, encoded2)

	_, decoded, err := be.Decode(context.Background(), encoded1)
	assert.NoError(t, err)
	assert.Equal(t, []byte("payload"), decoded)
}

func TestSymmetricExplicitAESSIV(t *testing.T) {
	rng := rand.New(rand.NewSource(3))
	key, err := GenerateSymmetricKey(rng, 512)
	assert.NoError(t, err)
	if err != nil {
		return
	}

	be, err := NewSymmetricEncoder(rng, UseSymmetricKey(key), WithAlgorithm(AESSIV))
	assert.NoError(t, err)
	if err != nil {
		return
	}

	encoded1, err := be.Encode([]byte("payload"))
	assert.NoError(t, err)
	encoded2, err := be.Encode([]byte("payload"))
	assert.NoError(t, err)
	assert.Equal(t, encoded1, encoded2)
}

func TestSymmetricAlgorithmSelectionIsOrderDependent(t *testing.T) {
	gcm, err := NewSymmetricEncoder(
		rand.New(rand.NewSource(4)),
		WithDeterministicEncryption(),
		WithAlgorithm(AESGCM),
		WithGeneratedSymmetricKey(0),
	)
	assert.NoError(t, err)
	assert.IsType(t, &gcmEncoder{}, gcm)

	siv, err := NewSymmetricEncoder(
		rand.New(rand.NewSource(5)),
		WithAlgorithm(AESGCM),
		WithDeterministicEncryption(),
		WithGeneratedSymmetricKey(0),
	)
	assert.NoError(t, err)
	assert.IsType(t, &sivEncoder{}, siv)
}

func TestSymmetricRejectsUnknownAlgorithm(t *testing.T) {
	be, err := NewSymmetricEncoder(
		rand.New(rand.NewSource(6)),
		UseSymmetricKey([]byte("0123456789abcdef")),
		WithAlgorithm(SymmetricAlgorithm("unknown")),
	)
	assert.EqualError(t, err, "unknown symmetric algorithm: unknown")
	assert.Nil(t, be)
}

func TestSymmetricGeneratedKeyMatchesAlgorithm(t *testing.T) {
	be, err := NewSymmetricEncoder(
		rand.New(rand.NewSource(7)),
		WithDeterministicEncryption(),
		WithGeneratedSymmetricKey(0),
	)
	assert.NoError(t, err)
	if err != nil {
		return
	}
	assert.IsType(t, &sivEncoder{}, be)
}

func TestSymmetricAESSIVRejectsWrongKeySize(t *testing.T) {
	be, err := NewSymmetricEncoder(
		rand.New(rand.NewSource(8)),
		UseSymmetricKey([]byte("0123456789abcdef0123456789abcdef")),
		WithDeterministicEncryption(),
	)
	assert.Error(t, err)
	assert.Nil(t, be)
}

func TestSymmetricWithFlagsSelectsDeterministicEncryption(t *testing.T) {
	flags := DefaultFlags()
	flags.Deterministic = true

	be, err := NewSymmetricEncoder(rand.New(rand.NewSource(9)), WithFlags(flags))
	assert.NoError(t, err)
	if err != nil {
		return
	}
	assert.IsType(t, &sivEncoder{}, be)
	assert.Len(t, flags.SymmetricKey, 64)

	encoded1, err := be.Encode([]byte("payload"))
	assert.NoError(t, err)
	encoded2, err := be.Encode([]byte("payload"))
	assert.NoError(t, err)
	assert.Equal(t, encoded1, encoded2)
}

func TestSymmetricWithFlagsHonorsExplicitAlgorithm(t *testing.T) {
	flags := DefaultFlags()
	flags.Deterministic = true
	flags.Algorithm = string(AESGCM)

	be, err := NewSymmetricEncoder(rand.New(rand.NewSource(10)), WithFlags(flags))
	assert.NoError(t, err)
	if err != nil {
		return
	}
	assert.IsType(t, &gcmEncoder{}, be)
	assert.Len(t, flags.SymmetricKey, 32)
}

func TestSymmetricAssociatedData(t *testing.T) {
	rng := rand.New(rand.NewSource(11))
	be, err := NewSymmetricEncoder(rng, WithGeneratedSymmetricKey(128))
	assert.NoError(t, err)
	if err != nil {
		return
	}

	data, err := be.EncodeWithAssociatedData([]byte("payload"), []byte("key"))
	assert.NoError(t, err)
	if err != nil {
		return
	}

	_, original, err := be.DecodeWithAssociatedData(context.Background(), data, []byte("key"))
	assert.NoError(t, err)
	assert.Equal(t, []byte("payload"), original)

	_, _, err = be.DecodeWithAssociatedData(context.Background(), data, []byte("other"))
	assert.Error(t, err)
}

func TestSymmetricAESSIVAssociatedData(t *testing.T) {
	rng := rand.New(rand.NewSource(12))
	be, err := NewSymmetricEncoder(
		rng,
		WithDeterministicEncryption(),
		WithGeneratedSymmetricKey(0),
	)
	assert.NoError(t, err)
	if err != nil {
		return
	}

	data, err := be.EncodeWithAssociatedData([]byte("payload"), []byte("key"))
	assert.NoError(t, err)
	if err != nil {
		return
	}

	_, original, err := be.DecodeWithAssociatedData(context.Background(), data, []byte("key"))
	assert.NoError(t, err)
	assert.Equal(t, []byte("payload"), original)

	_, _, err = be.DecodeWithAssociatedData(context.Background(), data, []byte("other"))
	assert.Error(t, err)

	tampered := append([]byte{}, data...)
	tampered[len(tampered)-1] ^= 1
	_, _, err = be.DecodeWithAssociatedData(context.Background(), tampered, []byte("key"))
	assert.Error(t, err)
}
