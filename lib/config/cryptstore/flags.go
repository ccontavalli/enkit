package cryptstore

import (
	"fmt"

	"github.com/ccontavalli/enkit/lib/srand"

	"github.com/ccontavalli/enkit/lib/config"
	"github.com/ccontavalli/enkit/lib/kflags"
	"github.com/ccontavalli/enkit/lib/token"
)

const (
	// KeyModePlain keeps plaintext keys and delegates escaping to the backend.
	KeyModePlain = "plain"
	// KeyModeDeterministicToken encrypts keys with a deterministic token codec.
	KeyModeDeterministicToken = "deterministic-token"
)

// Flags configures cryptstore wrappers from a CLI-friendly surface.
type Flags struct {
	// KeyMode selects how keys are stored at rest. Valid values are "plain" and
	// "deterministic-token".
	KeyMode string

	// KeyEncryptionKey is used only when KeyMode is "deterministic-token".
	KeyEncryptionKey []byte

	// ValueEncryptionKey is always required.
	ValueEncryptionKey []byte
	// ValueDeterministic uses AES-SIV so equal plaintext values have equal
	// ciphertext. By default values use AES-GCM with a fresh nonce per write.
	ValueDeterministic bool
}

// DefaultFlags returns a new Flags struct with default values.
func DefaultFlags() *Flags {
	return &Flags{
		KeyMode: KeyModePlain,
	}
}

// Register registers cryptstore flags with the provided FlagSet.
func (f *Flags) Register(set kflags.FlagSet, prefix string) *Flags {
	set.StringVar(&f.KeyMode, prefix+"config-store-crypt-key-mode", f.KeyMode, "How to store keys at rest: plain or deterministic-token")
	set.ByteFileVar(&f.KeyEncryptionKey, prefix+"config-store-crypt-key-encryption-key", "", "Path to the 64-byte AES-SIV key file used when --"+prefix+"config-store-crypt-key-mode=deterministic-token")
	set.ByteFileVar(&f.ValueEncryptionKey, prefix+"config-store-crypt-value-encryption-key", "", "Path to the symmetric key file used to encrypt stored values")
	set.BoolVar(&f.ValueDeterministic, prefix+"config-store-crypt-value-deterministic", f.ValueDeterministic, "Use deterministic AES-SIV encryption for stored values (reveals equal values)")
	return f
}

// FromFlags returns a Modifier that applies the provided flags.
//
// rng is required unless deterministic value encryption is requested.
func FromFlags(flags *Flags, rng srand.Rand) Modifier {
	return func(o *options) error {
		if flags == nil {
			return nil
		}
		if !flags.ValueDeterministic && rng == nil {
			return fmt.Errorf("rng is required")
		}
		if len(flags.ValueEncryptionKey) == 0 {
			return fmt.Errorf("value encryption key is required")
		}

		var valueEncoder token.BinaryEncoder
		var err error
		if flags.ValueDeterministic {
			valueEncoder, err = token.NewSymmetricEncoder(
				nil,
				token.UseSymmetricKey(flags.ValueEncryptionKey),
				token.WithDeterministicEncryption(),
			)
		} else {
			valueEncoder, err = NewRandomSymmetricValueEncoder(rng, flags.ValueEncryptionKey)
		}
		if err != nil {
			return err
		}
		if err := WithValueEncoder(valueEncoder)(o); err != nil {
			return err
		}

		switch flags.KeyMode {
		case "", KeyModePlain:
			return WithKeyCodec(config.IdentityKeyCodec{})(o)
		case KeyModeDeterministicToken:
			keyCodec, err := NewDeterministicTokenKeyCodec(flags.KeyEncryptionKey)
			if err != nil {
				return err
			}
			return WithKeyCodec(keyCodec)(o)
		default:
			return fmt.Errorf("unknown cryptstore key mode: %s", flags.KeyMode)
		}
	}
}

// WithFlags is an alias for FromFlags.
func WithFlags(flags *Flags, rng srand.Rand) Modifier {
	return FromFlags(flags, rng)
}
