package config

import (
	"fmt"
	"strings"
)

// KeyCodec transforms flat logical keys to and from a backend representation.
type KeyCodec interface {
	Encode(string) (string, error)
	Decode(string) (string, error)
}

type defaultKeyCodec struct{}

// IdentityKeyCodec leaves keys unchanged. Logical wrappers use it to delegate
// physical escaping to their backend; backend options also use it to access
// legacy keys written without escaping.
type IdentityKeyCodec struct{}

func (IdentityKeyCodec) Encode(key string) (string, error) {
	return key, nil
}

func (IdentityKeyCodec) Decode(key string) (string, error) {
	return key, nil
}

func (defaultKeyCodec) Encode(key string) (string, error) {
	return EncodeKey(key), nil
}

func (defaultKeyCodec) Decode(key string) (string, error) {
	return DecodeKey(key), nil
}

type storeOptions struct {
	keyCodec KeyCodec
}

// StoreOption configures logical store wrappers.
type StoreOption func(*storeOptions)

// WithKeyCodec applies an explicit key transformation in SimpleStore and
// MultiStore. Concrete backends independently remain responsible for physical
// escaping; ordinary callers should rely on backend defaults.
func WithKeyCodec(codec KeyCodec) StoreOption {
	return func(o *storeOptions) {
		if codec == nil {
			panic("nil KeyCodec")
		}
		o.keyCodec = codec
	}
}

func defaultStoreOptions() storeOptions {
	return storeOptions{keyCodec: IdentityKeyCodec{}}
}

func applyStoreOptions(opts ...StoreOption) storeOptions {
	options := defaultStoreOptions()
	for _, opt := range opts {
		opt(&options)
	}
	return options
}

// DefaultKeyCodec returns the standard key encoder/decoder.
func DefaultKeyCodec() KeyCodec {
	return defaultKeyCodec{}
}

// ValidateScope verifies that an application and its namespace path contain
// only non-empty logical components.
func ValidateScope(app string, namespaces ...string) error {
	if app == "" {
		return fmt.Errorf("workspace app name cannot be empty")
	}
	for i, namespace := range namespaces {
		if namespace == "" {
			return fmt.Errorf("workspace namespace component %d cannot be empty", i)
		}
	}
	return nil
}

// EncodeScope validates and encodes each logical scope component separately.
func EncodeScope(codec KeyCodec, app string, namespaces ...string) ([]string, error) {
	if codec == nil {
		return nil, fmt.Errorf("scope codec cannot be nil")
	}
	if err := ValidateScope(app, namespaces...); err != nil {
		return nil, err
	}

	components := append([]string{app}, namespaces...)
	for i, component := range components {
		encoded, err := codec.Encode(component)
		if err != nil {
			return nil, fmt.Errorf("encode scope component %d: %w", i, err)
		}
		components[i] = encoded
	}
	return components, nil
}

// JoinScope validates and independently encodes logical scope components,
// then joins their physical representations with separator.
func JoinScope(codec KeyCodec, separator string, app string, namespaces ...string) (string, error) {
	components, err := EncodeScope(codec, app, namespaces...)
	if err != nil {
		return "", err
	}
	return strings.Join(components, separator), nil
}

// EncodeKey encodes only '/', '%', and NUL bytes using %XX escapes.
func EncodeKey(key string) string {
	if key == "" {
		return key
	}
	var b strings.Builder
	b.Grow(len(key))
	for i := 0; i < len(key); i++ {
		switch key[i] {
		case '/', '%', 0:
			b.WriteString("%")
			b.WriteByte(toHex(key[i] >> 4))
			b.WriteByte(toHex(key[i] & 0x0f))
		default:
			b.WriteByte(key[i])
		}
	}
	return b.String()
}

// DecodeKey decodes any %XX sequences, leaving invalid escapes untouched.
func DecodeKey(encoded string) string {
	if encoded == "" {
		return encoded
	}
	var b strings.Builder
	b.Grow(len(encoded))
	for i := 0; i < len(encoded); i++ {
		if encoded[i] != '%' || i+2 >= len(encoded) {
			b.WriteByte(encoded[i])
			continue
		}
		hi, ok1 := fromHex(encoded[i+1])
		lo, ok2 := fromHex(encoded[i+2])
		if !ok1 || !ok2 {
			b.WriteByte(encoded[i])
			continue
		}
		b.WriteByte((hi << 4) | lo)
		i += 2
	}
	return b.String()
}

func toHex(v byte) byte {
	if v < 10 {
		return '0' + v
	}
	return 'A' + (v - 10)
}

func fromHex(b byte) (byte, bool) {
	switch {
	case b >= '0' && b <= '9':
		return b - '0', true
	case b >= 'a' && b <= 'f':
		return b - 'a' + 10, true
	case b >= 'A' && b <= 'F':
		return b - 'A' + 10, true
	default:
		return 0, false
	}
}
