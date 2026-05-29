package token

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"

	// This package name is intentionally alarming: it exports/imports Tink
	// keysets without envelope encryption. That is the behavior we need here to
	// match the rest of lib/token, where key files are raw binary key material
	// unless the caller explicitly adds another encryption layer. Tink's
	// keyset.Handle.Write/Read APIs add a key-encryption key (KEK) layer around
	// the keyset; useful when the KEK is managed separately, but not part of the
	// token package's basic key-file convention.
	"github.com/tink-crypto/tink-go/v2/insecurecleartextkeyset"
	"github.com/tink-crypto/tink-go/v2/keyset"
	tinkpb "github.com/tink-crypto/tink-go/v2/proto/tink_go_proto"
	"github.com/tink-crypto/tink-go/v2/streamingaead"
	"github.com/tink-crypto/tink-go/v2/tink"
)

// StreamEncoder wraps readers and writers with streaming authenticated
// encryption.
//
// On success, WrapWriter and WrapReader transfer ownership of the supplied
// closer to the returned closer. Callers must close the returned object and
// must not also close the original closer. On error, ownership is not
// transferred and callers remain responsible for the original closer.
//
// Decrypting readers are only valid if the full stream is consumed without
// error. Authentication failures can surface near EOF.
type StreamEncoder interface {
	// WrapWriter returns a writer that encrypts plaintext into w.
	WrapWriter(io.WriteCloser, []byte) (io.WriteCloser, error)

	// WrapReader returns a reader that decrypts ciphertext from r.
	WrapReader(io.ReadCloser, []byte) (io.ReadCloser, error)
}

// StreamKeyTemplate selects the streaming AEAD template used for generated
// keysets.
type StreamKeyTemplate string

const (
	// StreamAES256GCMHKDF1MB is the default template for large blob payloads.
	StreamAES256GCMHKDF1MB StreamKeyTemplate = "aes256-gcm-hkdf-1mb"
	// StreamAES256GCMHKDF4KB is appropriate when payloads are typically small or
	// when tighter read amplification matters more than ciphertext overhead.
	StreamAES256GCMHKDF4KB StreamKeyTemplate = "aes256-gcm-hkdf-4kb"
)

func DefaultStreamKeyTemplate() StreamKeyTemplate {
	return StreamAES256GCMHKDF1MB
}

// GenerateStreamingKeyset creates a new cleartext binary keyset suitable for
// NewStreamingEncoderFromKeyset.
func GenerateStreamingKeyset(template StreamKeyTemplate) ([]byte, error) {
	keyTemplate, err := streamingTemplate(template)
	if err != nil {
		return nil, err
	}
	handle, err := keyset.NewHandle(keyTemplate)
	if err != nil {
		return nil, err
	}
	buffer := &bytes.Buffer{}
	if err := insecurecleartextkeyset.Write(handle, keyset.NewBinaryWriter(buffer)); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}

// GenerateStreamingKeysetJSON creates a new cleartext JSON keyset suitable for
// NewStreamingEncoderFromKeyset.
//
// Deprecated: use GenerateStreamingKeyset for key files. The token package
// convention is that key files contain binary key material.
func GenerateStreamingKeysetJSON(template StreamKeyTemplate) ([]byte, error) {
	keyTemplate, err := streamingTemplate(template)
	if err != nil {
		return nil, err
	}
	handle, err := keyset.NewHandle(keyTemplate)
	if err != nil {
		return nil, err
	}
	buffer := &bytes.Buffer{}
	if err := insecurecleartextkeyset.Write(handle, keyset.NewJSONWriter(buffer)); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}

// NewStreamingEncoderFromKeyset creates a stream encoder from a serialized
// cleartext Tink keyset.
//
// The keyset may be encoded in Tink's binary format or, for compatibility with
// older generated keysets, JSON.
func NewStreamingEncoderFromKeyset(serialized []byte) (StreamEncoder, error) {
	handle, err := readStreamingKeyset(serialized)
	if err != nil {
		return nil, err
	}
	primitive, err := streamingaead.New(handle)
	if err != nil {
		return nil, err
	}
	return &tinkStreamEncoder{primitive: primitive}, nil
}

type tinkStreamEncoder struct {
	primitive tink.StreamingAEAD
}

func (e *tinkStreamEncoder) WrapWriter(w io.WriteCloser, aad []byte) (io.WriteCloser, error) {
	if w == nil {
		return nil, fmt.Errorf("writer is required")
	}
	encrypted, err := e.primitive.NewEncryptingWriter(w, aad)
	if err != nil {
		return nil, err
	}
	return &streamEncryptingWriter{
		encrypted:  encrypted,
		underlying: w,
	}, nil
}

func (e *tinkStreamEncoder) WrapReader(r io.ReadCloser, aad []byte) (io.ReadCloser, error) {
	if r == nil {
		return nil, fmt.Errorf("reader is required")
	}
	decrypted, err := e.primitive.NewDecryptingReader(r, aad)
	if err != nil {
		return nil, err
	}
	return &streamDecryptingReader{
		reader:     decrypted,
		underlying: r,
	}, nil
}

type streamEncryptingWriter struct {
	encrypted  io.WriteCloser
	underlying io.WriteCloser
}

func (w *streamEncryptingWriter) Write(p []byte) (int, error) {
	return w.encrypted.Write(p)
}

func (w *streamEncryptingWriter) Close() error {
	return errors.Join(w.encrypted.Close(), w.underlying.Close())
}

type streamDecryptingReader struct {
	reader     io.Reader
	underlying io.ReadCloser
}

func (r *streamDecryptingReader) Read(p []byte) (int, error) {
	return r.reader.Read(p)
}

func (r *streamDecryptingReader) Close() error {
	return r.underlying.Close()
}

func streamingTemplate(template StreamKeyTemplate) (*tinkpb.KeyTemplate, error) {
	switch template {
	case "", StreamAES256GCMHKDF1MB:
		return streamingaead.AES256GCMHKDF1MBKeyTemplate(), nil
	case StreamAES256GCMHKDF4KB:
		return streamingaead.AES256GCMHKDF4KBKeyTemplate(), nil
	default:
		return nil, fmt.Errorf("unknown stream key template: %s", template)
	}
}

func readStreamingKeyset(serialized []byte) (*keyset.Handle, error) {
	trimmed := strings.TrimSpace(string(serialized))
	if trimmed == "" {
		return nil, fmt.Errorf("streaming keyset is empty")
	}
	if trimmed[0] == '{' {
		return insecurecleartextkeyset.Read(keyset.NewJSONReader(bytes.NewReader(serialized)))
	}
	return insecurecleartextkeyset.Read(keyset.NewBinaryReader(bytes.NewReader(serialized)))
}
