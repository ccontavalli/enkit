package blob

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestHeaderRoundTrip(t *testing.T) {
	meta := Metadata{
		Headers: http.Header{
			"Cache-Control":       {"private"},
			"Content-Disposition": {`attachment; filename=file.txt`},
			"Content-Language":    {"en"},
			"Content-Type":        {"text/plain"},
		},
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
		Headers: http.Header{"X-Large": {strings.Repeat("a", headerSize)}},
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
			Headers: http.Header{
				"Content-Disposition": {`attachment; filename=file.txt`},
				"Content-Type":        {"text/plain"},
			},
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

func TestNilHeaderDecodesAsEmptyMetadata(t *testing.T) {
	buf, err := encodeHeader(nil)
	assert.NoError(t, err)
	assert.Equal(t, uint32(0), binary.BigEndian.Uint32(buf[len(headerMagic)+4:headerFixedSize]))
	raw, err := readHeaderRaw(bytes.NewReader(buf))
	assert.NoError(t, err)
	assert.Nil(t, raw)
}
