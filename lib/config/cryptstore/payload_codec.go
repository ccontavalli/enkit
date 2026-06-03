package cryptstore

import (
	"io"

	"github.com/ccontavalli/enkit/lib/config/blob"
)

// NewPayloadCodec adapts the configured stream encoder to HeaderLayout payload
// streams.
//
// The codec uses the configured key codec to derive associated data from the
// logical blob key. With the default key codec this is the logical key itself.
// Use this with blob.NewHeaderLayout when metadata should remain in the
// cleartext header while only the payload is encrypted.
func NewPayloadCodec(mods ...Modifier) (blob.PayloadCodec, error) {
	opts, err := newValidatedOptions(options.ValidateStream, mods...)
	if err != nil {
		return nil, err
	}
	return &payloadCodec{options: opts}, nil
}

type payloadCodec struct {
	options
}

func (c *payloadCodec) WrapWriter(key string, w io.WriteCloser) (io.WriteCloser, error) {
	associated, err := c.keyCodec.Encode(key)
	if err != nil {
		return nil, err
	}
	return c.streamEncoder.WrapWriter(w, []byte(associated))
}

func (c *payloadCodec) WrapReader(key string, r io.ReadCloser) (io.ReadCloser, error) {
	associated, err := c.keyCodec.Encode(key)
	if err != nil {
		return nil, err
	}
	return c.streamEncoder.WrapReader(r, []byte(associated))
}
