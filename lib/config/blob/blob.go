package blob

import (
	"io"
	"net/url"
	"time"

	"github.com/ccontavalli/enkit/lib/config"
)

// Package blob provides a small blob-storage interface with URL-based access.
//
// Typical server-side usage starts with NewLayoutServeWorkspace. Use it for
// application-owned blob storage when you have a payload StreamWorkspace, maybe
// a metadata StoreWorkspace, and want this package to assemble one of the
// standard header, sidecar, or stream layouts and register HTTP handlers.
//
// Use NewServeWorkspace only when you already have a complete ObjectWorkspace,
// for example because you assembled a custom layout stack with
// NewHeaderLayoutWorkspace, NewSidecarLayoutWorkspace, NewStreamLayoutWorkspace,
// a custom PayloadCodec, or your own ObjectWorkspace implementation.
//
// See ExampleNewLayoutServeWorkspace and ExampleNewLayoutServeWorkspace_sidecar for
// the recommended high-level path. See ExampleServeStore for the lower-level
// serving primitives.
//
// If you need to prevent tampering with keys or download parameters, use
// URL codecs. For example, use TokenCodec with a symmetric token
// encoder and pass it via WithCodec.
//
// StreamLoader uses string keys (same as config.Loader), while Store exposes
// config.Descriptor to match the config.Store API.
type Descriptor = config.Descriptor
type Key = config.Key

// Workspace opens namespace-scoped blob stores.
type Workspace interface {
	Open(name string, namespace ...string) (Store, error)
	Close() error
}

// StreamWorkspace opens namespace-scoped blob stream loaders.
type StreamWorkspace interface {
	Open(name string, namespace ...string) (StreamLoader, error)
	Close() error
}

// ObjectWorkspace opens namespace-scoped object layouts.
type ObjectWorkspace interface {
	Open(name string, namespace ...string) (ObjectLayout, error)
	Close() error
}

// Store is a URL-first interface for large blobs.
type Store interface {
	List() ([]Descriptor, error)

	// Stat returns blob metadata without reading blob payload bytes.
	//
	// Checksum and ChecksumAlgorithm report the checksum metadata the backend
	// computed and stored for the object. Stat must not depend on the client
	// having provided a checksum and must not read blob payload bytes.
	Stat(desc Descriptor) (Stat, error)

	// DownloadURL returns a URL to download the blob content.
	DownloadURL(desc Descriptor, opts ...TransferOption) (*url.URL, error)

	// UploadURL returns a URL to upload blob content.
	UploadURL(desc Descriptor, opts ...TransferOption) (*url.URL, error)

	// Delete removes a blob.
	//
	// If the object does not exist, os.IsNotExist(error) will return true.
	Delete(desc Descriptor) error

	// Close releases any resources owned by the store.
	Close() error
}

// Stat describes backend-observed blob metadata.
//
// Checksum and ChecksumAlgorithm always come from checksum metadata the backend
// computed and stored for the object. Stat must not read blob payload bytes.
type Stat struct {
	Size              int64
	LastModified      time.Time
	Checksum          string
	ChecksumAlgorithm string
}

// StreamLoader provides streaming access to a backend.
type StreamLoader interface {
	List(mods ...config.ListModifier) ([]string, error)

	// Reader returns a stream for a blob key.
	//
	// If the object does not exist, os.IsNotExist(error) will return true.
	Reader(name string) (io.ReadCloser, error)

	// Writer returns a stream writer for a blob key.
	//
	// Newly written data must not become visible through Reader, List, or any
	// backend-specific stat/file-info path until the returned writer has been
	// closed successfully. After Close succeeds, the new object should become
	// atomically visible.
	Writer(name string) (io.WriteCloser, error)

	// Delete removes a blob.
	//
	// If the object does not exist, os.IsNotExist(error) will return true.
	Delete(name string) error

	// Close releases any resources owned by the loader.
	Close() error
}

// ObjectLayout describes how a logical blob object is represented.
type ObjectLayout interface {
	List() ([]string, error)

	// Reader opens a fully initialized object reader.
	//
	// Payload setup errors are returned from Reader, not from ObjectReader.Payload.
	Reader(key string) (ObjectReader, error)

	// Writer opens a fully initialized object writer.
	//
	// Payload setup errors are returned from Writer, not from ObjectWriter.Payload.
	Writer(key string) (ObjectWriter, error)
	Stat(key string) (Stat, error)
	Delete(key string) error
	Close() error
}

// ObjectReader reads one logical blob object.
type ObjectReader interface {
	// Payload returns the object payload stream.
	//
	// The returned reader is borrowed from the ObjectReader and remains valid until
	// Close. The caller must not close the returned reader. Calling Payload more
	// than once is invalid.
	//
	// If the layout can expose the payload as an io.ReadSeeker, Payload should
	// return a reader implementing io.ReadSeeker so callers can support features
	// such as range downloads. Callers may type-assert the returned reader to
	// io.ReadSeeker; if the assertion succeeds, seeking is supported and uses
	// payload-relative offsets. Stream and sidecar layouts preserve seekability
	// from the underlying payload reader. Header layout preserves seekability
	// by making seeks relative to the payload, not the physical object header.
	// Payload transforms, such as streaming encryption, may remove seekability.
	Payload() io.Reader

	// Metadata unmarshals object metadata into metadata.
	//
	// Passing nil is unsupported. Layouts that do not support metadata return
	// ErrMetadataUnsupported.
	Metadata(metadata any) error

	// Close releases any resources owned by the reader, including resources
	// backing a payload reader returned by Payload.
	Close() error
}

// ObjectWriter writes one logical blob object.
type ObjectWriter interface {
	// Payload returns the object payload stream.
	//
	// The returned writer is borrowed from the ObjectWriter and remains valid until
	// Commit or Abort. The caller must not close the returned writer. Calling
	// Payload more than once is invalid.
	Payload() io.Writer

	// Metadata stores object metadata for the pending write.
	//
	// Passing nil is unsupported. Layouts that do not support metadata return
	// ErrMetadataUnsupported.
	Metadata(metadata any) error

	// Commit publishes the object.
	//
	// Commit closes/finalizes the payload stream. After Commit is called, the
	// caller must not call Abort or use the writer again.
	Commit() error

	// Abort discards the pending object.
	//
	// Abort closes/discards the payload stream. After Abort is called, the caller
	// must not call Commit or use the writer again.
	Abort() error
}

// PayloadCodec wraps HeaderLayout payload streams without changing metadata
// layout.
//
// Most payload transforms should wrap the StreamLoader before it is passed to a
// layout. PayloadCodec exists for HeaderLayout's special case: keep the inline
// metadata header cleartext while transforming only the payload bytes that
// follow the header.
//
// On success, WrapWriter and WrapReader transfer ownership of the supplied
// closer to the returned closer. Callers must close the returned object and
// must not also close the original closer. On error, ownership is not
// transferred and callers remain responsible for the original closer.
type PayloadCodec interface {
	WrapWriter(key string, w io.WriteCloser) (io.WriteCloser, error)
	WrapReader(key string, r io.ReadCloser) (io.ReadCloser, error)
}

type transferOptions struct {
	Filename    string
	ContentType string
}

// TransferOption configures upload/download URLs.
type TransferOption func(*transferOptions)

type TransferOptions []TransferOption

func (opts TransferOptions) Apply() transferOptions {
	var options transferOptions
	for _, opt := range opts {
		if opt != nil {
			opt(&options)
		}
	}
	return options
}

func WithFilename(name string) TransferOption {
	return func(o *transferOptions) {
		o.Filename = name
	}
}

func WithContentType(contentType string) TransferOption {
	return func(o *transferOptions) {
		o.ContentType = contentType
	}
}
