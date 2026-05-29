package token

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type closeBuffer struct {
	bytes.Buffer
	closed bool
}

func (b *closeBuffer) Close() error {
	b.closed = true
	return nil
}

type countingReadCloser struct {
	io.Reader
	closes int
}

func (r *countingReadCloser) Close() error {
	r.closes++
	return nil
}

func TestStreamingEncoderRoundTrip(t *testing.T) {
	keyset, err := GenerateStreamingKeyset(DefaultStreamKeyTemplate())
	require.NoError(t, err)
	assert.NotEqual(t, byte('{'), bytes.TrimSpace(keyset)[0])

	encoder, err := NewStreamingEncoderFromKeyset(keyset)
	require.NoError(t, err)

	plaintext := []byte(strings.Repeat("streamed payload ", 8192))
	ciphertext := &closeBuffer{}
	writer, err := encoder.WrapWriter(ciphertext, []byte("blob-key"))
	require.NoError(t, err)

	_, err = writer.Write(plaintext[:12345])
	require.NoError(t, err)
	_, err = writer.Write(plaintext[12345:])
	require.NoError(t, err)
	require.NoError(t, writer.Close())
	assert.True(t, ciphertext.closed)
	assert.NotContains(t, ciphertext.String(), "streamed payload")

	reader, err := encoder.WrapReader(io.NopCloser(bytes.NewReader(ciphertext.Bytes())), []byte("blob-key"))
	require.NoError(t, err)
	decrypted, err := io.ReadAll(reader)
	require.NoError(t, err)
	require.NoError(t, reader.Close())
	assert.Equal(t, plaintext, decrypted)
}

func TestStreamDecryptingReaderCloseOnlyClosesUnderlying(t *testing.T) {
	decrypted := &countingReadCloser{Reader: strings.NewReader("plain")}
	underlying := &countingReadCloser{Reader: strings.NewReader("cipher")}
	reader := &streamDecryptingReader{
		reader:     decrypted,
		underlying: underlying,
	}

	require.NoError(t, reader.Close())
	assert.Equal(t, 0, decrypted.closes)
	assert.Equal(t, 1, underlying.closes)
}

func TestStreamingEncoderAssociatedDataMismatchFails(t *testing.T) {
	keyset, err := GenerateStreamingKeyset(DefaultStreamKeyTemplate())
	require.NoError(t, err)

	encoder, err := NewStreamingEncoderFromKeyset(keyset)
	require.NoError(t, err)

	ciphertext := &closeBuffer{}
	writer, err := encoder.WrapWriter(ciphertext, []byte("correct"))
	require.NoError(t, err)
	_, err = writer.Write([]byte("secret"))
	require.NoError(t, err)
	require.NoError(t, writer.Close())

	reader, err := encoder.WrapReader(io.NopCloser(bytes.NewReader(ciphertext.Bytes())), []byte("wrong"))
	require.NoError(t, err)
	_, err = io.ReadAll(reader)
	assert.Error(t, err)
}

func TestGenerateStreamingKeysetRejectsUnknownTemplate(t *testing.T) {
	_, err := GenerateStreamingKeyset(StreamKeyTemplate("nope"))
	require.EqualError(t, err, "unknown stream key template: nope")
}

func TestStreamingEncoderReadsLegacyJSONKeyset(t *testing.T) {
	keyset, err := GenerateStreamingKeysetJSON(DefaultStreamKeyTemplate())
	require.NoError(t, err)
	assert.Equal(t, byte('{'), bytes.TrimSpace(keyset)[0])

	encoder, err := NewStreamingEncoderFromKeyset(keyset)
	require.NoError(t, err)
	assert.NotNil(t, encoder)
}
