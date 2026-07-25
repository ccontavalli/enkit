package token

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"fmt"
	"io/ioutil"
	"math/rand"

	"github.com/tink-crypto/tink-go/v2/daead/subtle"
)

// SymmetricAlgorithm identifies the authenticated encryption algorithm used by
// SymmetricEncoder.
type SymmetricAlgorithm string

const (
	// AESGCM provides randomized authenticated encryption. It is the default.
	AESGCM SymmetricAlgorithm = "aes-gcm"
	// AESSIV provides deterministic authenticated encryption.
	AESSIV SymmetricAlgorithm = "aes-siv"
)

// SymmetricEncoder provides authenticated symmetric encryption.
type SymmetricEncoder interface {
	BinaryEncoder
	AssociatedDataEncoder
}

// SymmetricOptions contains construction state populated by SymmetricSetter.
//
// Its fields are intentionally private. Callers configure it through the
// provided setters, including from custom setters that compose them.
type SymmetricOptions struct {
	rng       *rand.Rand
	key       []byte
	algorithm SymmetricAlgorithm
}

type gcmEncoder struct {
	rng    *rand.Rand
	cipher cipher.AEAD
}

type sivEncoder struct {
	cipher *subtle.AESSIV
}

type SymmetricSetter func(*SymmetricOptions) error

// UseSymmetricKey uses a key supplied as an array of bytes.
//
// The key can be any array of bytes long enough for the block cipher
// selected. Use GenerateSymmetricKey to create one.
func UseSymmetricKey(key []byte) SymmetricSetter {
	return func(options *SymmetricOptions) error {
		options.key = key
		return nil
	}
}

// WithAlgorithm explicitly selects an authenticated encryption algorithm.
//
// Symmetric setters are order dependent, so a later algorithm setter replaces
// an earlier selection.
func WithAlgorithm(algorithm SymmetricAlgorithm) SymmetricSetter {
	return func(options *SymmetricOptions) error {
		switch algorithm {
		case AESGCM, AESSIV:
		default:
			return fmt.Errorf("unknown symmetric algorithm: %s", algorithm)
		}
		options.algorithm = algorithm
		return nil
	}
}

// WithDeterministicEncryption requests deterministic authenticated encryption.
//
// This selects AES-SIV. A later WithAlgorithm setter can replace the selection.
// Unlike AES-GCM with a fixed nonce, AES-SIV is designed for deterministic use.
func WithDeterministicEncryption() SymmetricSetter {
	return func(options *SymmetricOptions) error {
		options.algorithm = AESSIV
		return nil
	}
}

// GenerateSymmetricKey generates a new symmetric key.
//
// size is the size of the key to generate in bits. If 0, defaults to 256.
// Valid sizes are 128, 192, or 256 bits for AES-GCM and 512 bits for
// AES-SIV's pair of 256-bit keys.
func GenerateSymmetricKey(rng *rand.Rand, size int) ([]byte, error) {
	if size == 0 {
		size = 256
	}
	if size != 128 && size != 192 && size != 256 && size != 512 {
		return nil, fmt.Errorf("key size is invalid")
	}
	if rng == nil {
		return nil, fmt.Errorf("rng must be provided")
	}
	key := make([]byte, size/8)

	n, err := rng.Read(key)
	if err != nil {
		return nil, err
	}
	if n != int(size/8) {
		return nil, fmt.Errorf("PRNG could not provide %d bytes of key", size)
	}

	return key, nil
}

// Creates a new random key and stores it in settings, or return error.
//
// size represents the key size in bits. If size is 0, uses the currently
// selected algorithm's default: 256 bits for AES-GCM or 512 bits for AES-SIV.
//
// Symmetric setters are order dependent. WithGeneratedSymmetricKey must follow
// WithAlgorithm and WithDeterministicEncryption, so it should normally be the
// last algorithm or key setter.
func WithGeneratedSymmetricKey(size int) SymmetricSetter {
	return func(options *SymmetricOptions) error {
		keySize := size
		if keySize == 0 {
			keySize = options.defaultKeySize()
		}
		key, err := GenerateSymmetricKey(options.rng, keySize)
		if err != nil {
			return err
		}
		return UseSymmetricKey(key)(options)
	}
}

// Reads a key from a file, or creates a new one and stores it in a file.
// Returns error if it can't succeed in generating or storing a new key.
//
// size is the size in bits of the desired key. If left to 0, uses the currently
// selected algorithm's default: 256 bits for AES-GCM or 512 bits for AES-SIV.
// Place this setter after algorithm-selection setters.
//
// The generated (or read) file is just the raw content of the key. For
// example, for a key of 256 bits, it will generate a file of exactly
// 32 bytes, containing the binary encoded key.
func ReadOrGenerateSymmetricKey(path string, size int) SymmetricSetter {
	return func(options *SymmetricOptions) error {
		keySize := size
		if keySize == 0 {
			keySize = options.defaultKeySize()
		}
		var err error
		var key []byte
		if path != "" {
			key, err = ioutil.ReadFile(path)
		}
		if err != nil || len(key) <= 0 || len(key)*8 != keySize {
			key, err = GenerateSymmetricKey(options.rng, keySize)
			if err != nil {
				return err
			}
			options.key = key
			if path != "" {
				err = ioutil.WriteFile(path, options.key, 0600)
			}
		} else {
			options.key = key
		}
		return err
	}
}

// NewSymmetricEncoder creates an authenticated symmetric encoder.
//
// AES-GCM is used by default. WithDeterministicEncryption selects AES-SIV when
// deterministic ciphertext is required.
//
// A typical way to use the encoder would be:
//
//	rng := rand.New(srand.Source)  // using github.com/enkit/lib/srand library.
//	...
//	be, err := NewSymmetricEncoder(rng, ReadOrGenerateSymmetricKey("/etc/keys/connect.key", 0))
//	if err != nil ...
//
// Or:
//
//	key, err := GenerateSymmetricKey(rng, 0)
//	if err != nil ...
//
//	be, err := NewSymmetricEncoder(rng, UseSymmetricKey(key))
//	...
//
// followed by calls to Encode() and Decode().
func NewSymmetricEncoder(rng *rand.Rand, setters ...SymmetricSetter) (SymmetricEncoder, error) {
	options := &SymmetricOptions{rng: rng}
	for _, setter := range setters {
		if err := setter(options); err != nil {
			return nil, err
		}
	}

	if options.algorithm == "" {
		options.algorithm = AESGCM
	}
	if len(options.key) <= 0 {
		return nil, fmt.Errorf("No key set")
	}

	switch options.algorithm {
	case AESGCM:
		block, err := aes.NewCipher(options.key)
		if err != nil {
			return nil, err
		}
		gcm, err := cipher.NewGCM(block)
		if err != nil {
			return nil, err
		}
		return &gcmEncoder{rng: options.rng, cipher: gcm}, nil
	case AESSIV:
		siv, err := subtle.NewAESSIV(options.key)
		if err != nil {
			return nil, err
		}
		return &sivEncoder{cipher: siv}, nil
	default:
		return nil, fmt.Errorf("unsupported symmetric algorithm: %s", options.algorithm)
	}
}

func (options *SymmetricOptions) defaultKeySize() int {
	if options.algorithm == AESSIV {
		return 512
	}
	return 256
}

// SymmetricCreator is a CryptoFactory suitable for use with NewMultiKeyCryptoEncoder().
var SymmetricCreator CryptoFactory = func(rng *rand.Rand, key []byte) (BinaryEncoder, []byte, error) {
	if key != nil {
		be, err := NewSymmetricEncoder(rng, UseSymmetricKey(key))
		return be, key, err
	}

	key, err := GenerateSymmetricKey(rng, 0)
	if err != nil {
		return nil, nil, err
	}

	be, err := NewSymmetricEncoder(rng, UseSymmetricKey(key))
	return be, key, err
}

func (t *gcmEncoder) Encode(data []byte) ([]byte, error) {
	return t.EncodeWithAssociatedData(data, nil)
}

func (t *gcmEncoder) EncodeWithAssociatedData(data, aad []byte) ([]byte, error) {
	nonce := make([]byte, t.cipher.NonceSize())
	if t.rng == nil {
		return nil, fmt.Errorf("no rng - cannot encode")
	}
	n, err := t.rng.Read(nonce)
	if err != nil || n != len(nonce) {
		if err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("attempted to generate a nonce of %d bytes, got %d", len(nonce), n)
	}
	ciphertext := make([]byte, len(nonce), len(nonce)+len(data)+t.cipher.Overhead())
	copy(ciphertext, nonce)
	return t.cipher.Seal(ciphertext, nonce, data, aad), nil
}

func (t *gcmEncoder) Decode(ctx context.Context, ciphertext []byte) (context.Context, []byte, error) {
	return t.DecodeWithAssociatedData(ctx, ciphertext, nil)
}

func (t *gcmEncoder) DecodeWithAssociatedData(ctx context.Context, ciphertext, aad []byte) (context.Context, []byte, error) {
	if len(ciphertext) < t.cipher.NonceSize() {
		return ctx, nil, fmt.Errorf("ciphertext too short to contain nonce")
	}

	nonce := ciphertext[:t.cipher.NonceSize()]
	ciphertext = ciphertext[t.cipher.NonceSize():]

	plaintext, err := t.cipher.Open(nil, nonce, ciphertext, aad)
	if err != nil {
		return ctx, nil, err
	}
	return ctx, plaintext, nil
}

func (t *sivEncoder) Encode(data []byte) ([]byte, error) {
	return t.EncodeWithAssociatedData(data, nil)
}

func (t *sivEncoder) EncodeWithAssociatedData(data, aad []byte) ([]byte, error) {
	return t.cipher.EncryptDeterministically(data, aad)
}

func (t *sivEncoder) Decode(ctx context.Context, ciphertext []byte) (context.Context, []byte, error) {
	return t.DecodeWithAssociatedData(ctx, ciphertext, nil)
}

func (t *sivEncoder) DecodeWithAssociatedData(ctx context.Context, ciphertext, aad []byte) (context.Context, []byte, error) {
	plaintext, err := t.cipher.DecryptDeterministically(ciphertext, aad)
	if err != nil {
		return ctx, nil, err
	}
	return ctx, plaintext, nil
}
