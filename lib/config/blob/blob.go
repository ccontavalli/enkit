package blob

import (
	"io"
	"net/url"
	"time"

	"github.com/ccontavalli/enkit/lib/config"
)

// Package blob provides a small blob-storage interface with URL-based access.
//
// Typical server-side usage:
//
// 1) Serve blobs from a StreamLoader:
//
//	mux := http.NewServeMux()
//	baseURL, _ := url.Parse("https://example.com")
//	blobStore, _ := blob.NewServeStore(streamLoader, mux.HandleFunc, baseURL, blob.WithPrefix("/blobs/"))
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
