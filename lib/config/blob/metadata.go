package blob

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
)

const (
	headerSize      = 4096
	headerMagic     = "ENKTBLOB"
	headerVersion   = uint32(1)
	headerFixedSize = 16
)

// ErrMetadataUnsupported indicates that an operation requiring a metadata
// facility, such as ObjectReader.Metadata or Store.Stat, is not implemented by
// the backend. Missing optional fields in an otherwise successful Stat do not
// cause this error.
var ErrMetadataUnsupported = errors.New("blob metadata unsupported")

// Metadata describes blob attributes that affect download response headers.
type Metadata struct {
	Headers http.Header `json:"headers,omitempty"`
}

func encodeHeader(meta interface{}) ([]byte, error) {
	if meta == nil {
		buf := make([]byte, headerSize)
		copy(buf[:len(headerMagic)], headerMagic)
		binary.BigEndian.PutUint32(buf[len(headerMagic):len(headerMagic)+4], headerVersion)
		binary.BigEndian.PutUint32(buf[len(headerMagic)+4:headerFixedSize], 0)
		return buf, nil
	}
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

type readSeekCloser interface {
	io.Reader
	io.Seeker
	io.Closer
}

type writeSeekWriter interface {
	StreamWriter
	io.Seeker
}

type offsetReadSeeker struct {
	r      readSeekCloser
	offset int64
	size   int64
	sized  bool
}

func (o *offsetReadSeeker) Read(p []byte) (int, error) {
	return o.r.Read(p)
}

func (o *offsetReadSeeker) Seek(offset int64, whence int) (int64, error) {
	switch whence {
	case io.SeekStart:
		pos, err := o.r.Seek(o.offset+offset, io.SeekStart)
		return pos - o.offset, err
	case io.SeekCurrent:
		pos, err := o.r.Seek(offset, io.SeekCurrent)
		return pos - o.offset, err
	case io.SeekEnd:
		size, err := o.dataSize()
		if err != nil {
			return 0, err
		}
		pos, err := o.r.Seek(o.offset+size+offset, io.SeekStart)
		return pos - o.offset, err
	default:
		return 0, fmt.Errorf("unsupported seek mode: %d", whence)
	}
}

func (o *offsetReadSeeker) dataSize() (int64, error) {
	if o.sized {
		return o.size, nil
	}
	cur, err := o.r.Seek(0, io.SeekCurrent)
	if err != nil {
		return 0, err
	}
	end, err := o.r.Seek(0, io.SeekEnd)
	if err != nil {
		return 0, err
	}
	if _, err := o.r.Seek(cur, io.SeekStart); err != nil {
		return 0, err
	}
	o.size = end - o.offset
	o.sized = true
	return o.size, nil
}

func (o *offsetReadSeeker) Close() error {
	return o.r.Close()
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
