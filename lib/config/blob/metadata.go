package blob

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

const (
	headerSize      = 4096
	headerMagic     = "ENKTBLOB"
	headerVersion   = uint32(1)
	headerFixedSize = 16
)

var ErrMetadataUnsupported = errors.New("blob metadata unsupported")

// Metadata describes blob attributes that affect download response headers.
//
// When using InlineMetadata, metadata is stored in a fixed-size header
// (see headerSize) at the beginning of the blob stream.
//
// Example: disable metadata entirely when callers always set overrides
// in DownloadURL:
//
//	store, _ := blob.NewServeStore(loader, mux.HandleFunc, baseURL, blob.WithPrefix("/blobs/"), blob.WithMetadata(blob.NoMetadata{}))
type Metadata struct {
	Filename    string `json:"filename,omitempty"`
	ContentType string `json:"content_type,omitempty"`
}

// MetadataCodec transforms blob streams to carry metadata state.
//
// The metadata value is caller-owned opaque state. Implementations are
// responsible for serializing and deserializing it in whatever representation
// they store. ServeStore passes its own internal state object here, but the
// codec layer should treat it as opaque.
//
// WrapWriter prepares a writer for payload bytes. CommitWriter persists the
// final metadata explicitly before Close is called on the wrapped writer.
// WrapReader decodes any stored metadata into meta (or ignores it when meta is
// nil) and returns a reader for payload bytes only.
type MetadataCodec interface {
	WrapWriter(key string, w io.WriteCloser, meta interface{}) (io.WriteCloser, error)
	CommitWriter(key string, w io.WriteCloser, meta interface{}) error
	WrapReader(key string, r io.ReadCloser, meta interface{}) (io.ReadCloser, error)
}

// MetadataStore reads, writes, and deletes metadata records for existing blobs.
//
// The metadata value is caller-owned opaque state. Implementations are
// responsible for serializing and deserializing it in whatever representation
// they store. ServeStore passes its own internal state object here, but the
// storage layer should treat it as opaque.
//
// Write must not assume that a blob currently being uploaded is already visible
// through the provided loader. StreamLoader writers publish atomically only
// after Close succeeds, so metadata may need to be committed before the payload
// becomes externally readable.
type MetadataStore interface {
	Read(loader StreamLoader, key string, meta interface{}) error
	Write(loader StreamLoader, key string, meta interface{}) error
	Delete(loader StreamLoader, key string) error
}

// CodecMetadataToStore adapts a MetadataCodec into a MetadataStore.
//
// This is appropriate for codecs whose metadata lives inside the blob stream
// itself. Read opens the blob and asks the codec to decode metadata. Write
// rewrites the blob object so the codec can update the embedded metadata. Delete
// is a no-op because the metadata is stored inside the blob object itself.
type CodecMetadataToStore struct {
	Codec MetadataCodec
}

func (s CodecMetadataToStore) Read(loader StreamLoader, key string, meta interface{}) error {
	if s.Codec == nil {
		return ErrMetadataUnsupported
	}
	r, err := loader.Reader(key)
	if err != nil {
		return err
	}
	wrapped, err := s.Codec.WrapReader(key, r, meta)
	if err != nil {
		_ = r.Close()
		return err
	}
	return wrapped.Close()
}

func (s CodecMetadataToStore) Write(loader StreamLoader, key string, meta interface{}) error {
	if s.Codec == nil {
		return ErrMetadataUnsupported
	}
	r, err := loader.Reader(key)
	if err != nil {
		return err
	}
	payload, err := s.Codec.WrapReader(key, r, nil)
	if err != nil {
		_ = r.Close()
		return err
	}
	defer payload.Close()

	w, err := loader.Writer(key)
	if err != nil {
		return err
	}
	wrapped, err := s.Codec.WrapWriter(key, w, meta)
	if err != nil {
		return err
	}
	if _, err := io.Copy(wrapped, payload); err != nil {
		_ = wrapped.Close()
		return err
	}
	if err := s.Codec.CommitWriter(key, wrapped, meta); err != nil {
		_ = wrapped.Close()
		return err
	}
	return wrapped.Close()
}

func (CodecMetadataToStore) Delete(StreamLoader, string) error {
	return nil
}

// StoreMetadataToCodec adapts a MetadataStore into a MetadataCodec.
//
// This is appropriate for stores that keep metadata outside the blob payload.
// WrapWriter and WrapReader pass the blob stream through unchanged, while
// CommitWriter and WrapReader use the store to persist or load the metadata
// state for the blob key.
type StoreMetadataToCodec struct {
	Loader StreamLoader
	Store  MetadataStore
}

func (c StoreMetadataToCodec) WrapWriter(_ string, w io.WriteCloser, _ interface{}) (io.WriteCloser, error) {
	return w, nil
}

func (c StoreMetadataToCodec) CommitWriter(key string, _ io.WriteCloser, meta interface{}) error {
	if c.Store == nil {
		return ErrMetadataUnsupported
	}
	return c.Store.Write(c.Loader, key, meta)
}

func (c StoreMetadataToCodec) WrapReader(key string, r io.ReadCloser, meta interface{}) (io.ReadCloser, error) {
	if c.Store == nil {
		return nil, ErrMetadataUnsupported
	}
	if err := c.Store.Read(c.Loader, key, meta); err != nil {
		return nil, err
	}
	return r, nil
}

// InlineMetadata stores metadata in a fixed-size header at the front of the
// blob stream.
//
// WrapWriter requires the underlying writer to implement io.WriteSeeker so it
// can reserve the header, stream payload bytes directly, and patch the header
// explicitly during CommitWriter once stat metadata is known.
type InlineMetadata struct{}

func (InlineMetadata) WrapWriter(_ string, w io.WriteCloser, meta interface{}) (io.WriteCloser, error) {
	ws, ok := w.(io.WriteSeeker)
	if !ok {
		return nil, fmt.Errorf("inline metadata requires a seekable writer")
	}
	if _, err := ws.Seek(headerSize, io.SeekStart); err != nil {
		return nil, err
	}
	return &inlineWriter{ws: ws, closer: w}, nil
}

func (InlineMetadata) CommitWriter(_ string, w io.WriteCloser, meta interface{}) error {
	inline, ok := w.(*inlineWriter)
	if !ok {
		return fmt.Errorf("inline metadata commit requires inline writer, got %T", w)
	}
	return inline.commit(meta)
}

func (InlineMetadata) WrapReader(_ string, r io.ReadCloser, meta interface{}) (io.ReadCloser, error) {
	raw, err := readHeaderRaw(r)
	if err != nil {
		return nil, err
	}
	if err := decodeHeader(raw, meta); err != nil {
		return nil, err
	}
	if rs, ok := r.(io.ReadSeeker); ok {
		return &readSeekerCloser{
			ReadSeeker: &offsetReadSeeker{rs: rs, offset: headerSize},
			Closer:     r,
		}, nil
	}
	return r, nil
}

// NoMetadata ignores metadata and passes the stream through unmodified.
type NoMetadata struct{}

func (NoMetadata) WrapWriter(_ string, w io.WriteCloser, _ interface{}) (io.WriteCloser, error) {
	return w, nil
}

func (NoMetadata) CommitWriter(_ string, _ io.WriteCloser, _ interface{}) error {
	return nil
}

func (NoMetadata) WrapReader(_ string, r io.ReadCloser, _ interface{}) (io.ReadCloser, error) {
	return r, nil
}

func (NoMetadata) Read(StreamLoader, string, interface{}) error {
	return ErrMetadataUnsupported
}

func (NoMetadata) Write(StreamLoader, string, interface{}) error {
	return ErrMetadataUnsupported
}

func (NoMetadata) Delete(StreamLoader, string) error {
	return nil
}

type inlineWriter struct {
	ws        io.WriteSeeker
	closer    io.Closer
	committed bool
	closed    bool
}

func (w *inlineWriter) Write(p []byte) (int, error) {
	return w.ws.Write(p)
}

func (w *inlineWriter) commit(meta interface{}) error {
	if w.closed {
		return fmt.Errorf("inline metadata writer already closed")
	}
	header, err := encodeHeader(meta)
	if err != nil {
		return err
	}
	if _, err := w.ws.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if _, err := w.ws.Write(header); err != nil {
		return err
	}
	w.committed = true
	return nil
}

func (w *inlineWriter) Close() error {
	if w.closed {
		return nil
	}
	w.closed = true
	closeErr := w.closer.Close()
	if !w.committed {
		if closeErr != nil {
			return fmt.Errorf("inline metadata writer not committed: %w", closeErr)
		}
		return fmt.Errorf("inline metadata writer not committed")
	}
	return closeErr
}

func encodeHeader(meta interface{}) ([]byte, error) {
	raw, err := json.Marshal(meta)
	if err != nil {
		return nil, err
	}
	if len(raw) > headerSize-headerFixedSize {
		return nil, fmt.Errorf("metadata too large: %d bytes", len(raw))
	}
	buf := make([]byte, headerSize)
	copy(buf[:len(headerMagic)], headerMagic)
	binary.BigEndian.PutUint32(buf[len(headerMagic):len(headerMagic)+4], headerVersion)
	binary.BigEndian.PutUint32(buf[len(headerMagic)+4:headerFixedSize], uint32(len(raw)))
	copy(buf[headerFixedSize:], raw)
	return buf, nil
}

func decodeHeader(raw []byte, target interface{}) error {
	if target == nil || len(raw) == 0 {
		return nil
	}
	return json.Unmarshal(raw, target)
}

type offsetReadSeeker struct {
	rs     io.ReadSeeker
	offset int64
	size   int64
	sized  bool
}

func (o *offsetReadSeeker) Read(p []byte) (int, error) {
	return o.rs.Read(p)
}

func (o *offsetReadSeeker) Seek(offset int64, whence int) (int64, error) {
	switch whence {
	case io.SeekStart:
		pos, err := o.rs.Seek(o.offset+offset, io.SeekStart)
		return pos - o.offset, err
	case io.SeekCurrent:
		pos, err := o.rs.Seek(offset, io.SeekCurrent)
		return pos - o.offset, err
	case io.SeekEnd:
		size, err := o.dataSize()
		if err != nil {
			return 0, err
		}
		pos, err := o.rs.Seek(o.offset+size+offset, io.SeekStart)
		return pos - o.offset, err
	default:
		return 0, fmt.Errorf("unsupported seek mode: %d", whence)
	}
}

func (o *offsetReadSeeker) dataSize() (int64, error) {
	if o.sized {
		return o.size, nil
	}
	cur, err := o.rs.Seek(0, io.SeekCurrent)
	if err != nil {
		return 0, err
	}
	end, err := o.rs.Seek(0, io.SeekEnd)
	if err != nil {
		return 0, err
	}
	if _, err := o.rs.Seek(cur, io.SeekStart); err != nil {
		return 0, err
	}
	o.size = end - o.offset
	o.sized = true
	return o.size, nil
}

type readSeekerCloser struct {
	io.ReadSeeker
	io.Closer
}

func readHeaderRaw(r io.Reader) ([]byte, error) {
	buf := make([]byte, headerSize)
	if _, err := io.ReadFull(r, buf); err != nil {
		return nil, err
	}
	if len(buf) < headerSize {
		return nil, fmt.Errorf("header too short: %d bytes", len(buf))
	}
	if string(buf[:len(headerMagic)]) != headerMagic {
		return nil, fmt.Errorf("invalid header magic")
	}
	version := binary.BigEndian.Uint32(buf[len(headerMagic) : len(headerMagic)+4])
	if version != headerVersion {
		return nil, fmt.Errorf("unsupported header version: %d", version)
	}
	length := binary.BigEndian.Uint32(buf[len(headerMagic)+4 : headerFixedSize])
	if int(length) > headerSize-headerFixedSize {
		return nil, fmt.Errorf("invalid metadata length: %d", length)
	}
	if length == 0 {
		return nil, nil
	}
	raw := make([]byte, length)
	copy(raw, buf[headerFixedSize:headerFixedSize+length])
	return raw, nil
}
