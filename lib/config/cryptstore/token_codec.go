package cryptstore

import (
	"context"
	"fmt"

	"github.com/ccontavalli/enkit/lib/srand"

	"github.com/ccontavalli/enkit/lib/token"
)

// NewRandomSymmetricValueEncoder builds an AES-GCM value encoder with random nonce per encryption.
func NewRandomSymmetricValueEncoder(rng srand.Rand, key []byte) (token.BinaryEncoder, error) {
	if rng == nil {
		return nil, fmt.Errorf("rng is required")
	}
	if len(key) == 0 {
		return nil, fmt.Errorf("key is required")
	}
	return token.NewSymmetricEncoder(rng, token.UseSymmetricKey(key))
}

// DeterministicTokenKeyCodec encrypts keys deterministically with AES-SIV.
//
// This preserves exact key lookup behavior but does not preserve lexicographic ordering.
type DeterministicTokenKeyCodec struct {
	encoder token.BinaryEncoder
}

// NewDeterministicTokenKeyCodec creates an AES-SIV key codec.
func NewDeterministicTokenKeyCodec(key []byte) (*DeterministicTokenKeyCodec, error) {
	if len(key) == 0 {
		return nil, fmt.Errorf("key is required")
	}
	symmetric, err := token.NewSymmetricEncoder(
		nil,
		token.UseSymmetricKey(key),
		token.WithDeterministicEncryption(),
	)
	if err != nil {
		return nil, err
	}
	encoder := token.NewChainedEncoder(symmetric, token.NewBase64UrlEncoder())
	return &DeterministicTokenKeyCodec{encoder: encoder}, nil
}

func (c *DeterministicTokenKeyCodec) Encode(key string) (string, error) {
	cipher, err := c.encoder.Encode([]byte(key))
	if err != nil {
		return "", err
	}
	return string(cipher), nil
}

func (c *DeterministicTokenKeyCodec) Decode(encoded string) (string, error) {
	_, plain, err := c.encoder.Decode(context.Background(), []byte(encoded))
	if err != nil {
		return "", err
	}
	return string(plain), nil
}
