package blob

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

type trackingWriteCloser struct {
	closed bool
}

func (w *trackingWriteCloser) Write(p []byte) (int, error) {
	return len(p), nil
}

func (w *trackingWriteCloser) Close() error {
	w.closed = true
	return nil
}

type failingSeekWriteCloser struct {
	trackingWriteCloser
	err error
}

func (w *failingSeekWriteCloser) Seek(offset int64, whence int) (int64, error) {
	return 0, w.err
}

func TestHeaderRoundTrip(t *testing.T) {
	meta := Metadata{
		Filename:    "file.txt",
		ContentType: "text/plain",
	}
	buf, err := encodeHeader(meta)
	assert.NoError(t, err, "encodeHeader error")
	if err != nil {
		return
	}
	decodedRaw, err := readHeaderRaw(bytes.NewReader(buf))
	assert.NoError(t, err, "decodeHeader error")
	if err != nil {
		return
	}
	var decoded Metadata
	err = json.Unmarshal(decodedRaw, &decoded)
	assert.NoError(t, err, "unmarshal meta")
	if err != nil {
		return
	}
	assert.Equal(t, meta, decoded, "metadata mismatch")
}

func TestHeaderTooLarge(t *testing.T) {
	meta := Metadata{
		Filename: strings.Repeat("a", headerSize),
	}
	_, err := encodeHeader(meta)
	assert.Error(t, err, "expected encodeHeader to fail for oversized metadata")
}

func TestHeaderRoundTripOpaqueState(t *testing.T) {
	type customState struct {
		Metadata Metadata `json:"metadata,omitempty"`
		Stat     Stat     `json:"stat,omitempty"`
		User     struct {
			Role string `json:"role,omitempty"`
		} `json:"user,omitempty"`
	}

	state := customState{
		Metadata: Metadata{
			Filename:    "file.txt",
			ContentType: "text/plain",
		},
		Stat: Stat{
			Size:              12,
			Checksum:          "abc",
			ChecksumAlgorithm: "sha256",
		},
	}
	state.User.Role = "admin"

	buf, err := encodeHeader(state)
	assert.NoError(t, err, "encodeHeader error")
	if err != nil {
		return
	}

	raw, err := readHeaderRaw(bytes.NewReader(buf))
	assert.NoError(t, err, "readHeaderRaw error")
	if err != nil {
		return
	}

	var decoded customState
	err = decodeHeader(raw, &decoded)
	assert.NoError(t, err, "decodeHeader error")
	assert.Equal(t, state, decoded, "state mismatch")
}

func TestInlineMetadataWrapWriterDoesNotCloseCallerWriterOnSetupFailure(t *testing.T) {
	codec := InlineMetadata{}

	notSeekable := &trackingWriteCloser{}
	wrapped, err := codec.WrapWriter("key", notSeekable, struct{}{})
	assert.Nil(t, wrapped)
	assert.Error(t, err)
	assert.False(t, notSeekable.closed)

	seekErr := errors.New("seek failed")
	seeking := &failingSeekWriteCloser{err: seekErr}
	wrapped, err = codec.WrapWriter("key", seeking, struct{}{})
	assert.Nil(t, wrapped)
	assert.ErrorIs(t, err, seekErr)
	assert.False(t, seeking.closed)
}
