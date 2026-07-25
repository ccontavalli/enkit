package token

import (
	"fmt"
	"time"

	"github.com/ccontavalli/enkit/lib/kflags"
)

// Flags configures symmetric token encryption.
//
// Use Register to populate the fields from flags, and WithFlags to apply them
// to a SymmetricEncoder.
type Flags struct {
	// SymmetricKey holds the key bytes read from a file or embedded asset.
	SymmetricKey []byte

	// Algorithm explicitly selects the encryption algorithm. When empty, the
	// requested encryption properties select the algorithm.
	Algorithm string

	// Deterministic requests deterministic encryption. This selects AES-SIV
	// unless Algorithm explicitly selects another algorithm.
	Deterministic bool

	// Validity is an optional token validity duration (0 disables expiry).
	Validity time.Duration
}

func DefaultFlags() *Flags {
	return &Flags{}
}

func (f *Flags) Register(set kflags.FlagSet, prefix string) *Flags {
	set.ByteFileVar(&f.SymmetricKey, prefix+"token-encryption-key", "",
		"Path of the file (or embedded asset) containing the symmetric key to use to encrypt/decrypt tokens")
	set.StringVar(&f.Algorithm, prefix+"token-encryption-algorithm", f.Algorithm,
		"Authenticated encryption algorithm: aes-gcm or aes-siv (overrides token-deterministic-encryption; empty selects from requested properties)")
	set.BoolVar(&f.Deterministic, prefix+"token-deterministic-encryption", f.Deterministic,
		"Produce identical ciphertext for identical token contents, enabling stable URLs, cache keys, and deduplication while revealing repeated values (uses AES-SIV)")
	set.DurationVar(&f.Validity, prefix+"token-validity", f.Validity,
		"How long should generated tokens be valid for (0 disables expiry)")
	return f
}

// WithFlags applies the configuration from Flags to a SymmetricEncoder.
//
// If SymmetricKey is empty, a new key is generated using the encoder RNG.
func WithFlags(f *Flags) SymmetricSetter {
	return func(options *SymmetricOptions) error {
		if f == nil {
			return fmt.Errorf("token flags cannot be nil")
		}
		if f.Deterministic {
			if err := WithDeterministicEncryption()(options); err != nil {
				return err
			}
		}
		if f.Algorithm != "" {
			if err := WithAlgorithm(SymmetricAlgorithm(f.Algorithm))(options); err != nil {
				return err
			}
		}
		if len(f.SymmetricKey) == 0 {
			if err := WithGeneratedSymmetricKey(0)(options); err != nil {
				return err
			}
			f.SymmetricKey = options.key
			return nil
		}
		return UseSymmetricKey(f.SymmetricKey)(options)
	}
}
