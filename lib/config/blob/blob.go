// Package blob provides workspace-scoped storage for large byte payloads.
// Stores transfer payloads through upload and download URLs, while StreamLoader
// provides direct Reader and Writer access used to build locally served stores.
//
// # Hierarchy and flat keys
//
// Workspace.Open is the only operation that selects application and namespace
// hierarchy:
//
//	store, err := workspace.Open("gallery", "photos", "originals")
//
// Every key subsequently passed to that Store is one flat, opaque logical
// string:
//
//	url, headers, err := store.UploadURL(Key("2026/trip/photo.jpg"))
//
// The slashes in "2026/trip/photo.jpg" are key data. They do not create more
// namespaces or filesystem directories. To select another namespace, call
// Workspace.Open with another namespace component.

// Application and explicit namespace components must be non-empty. Workspace
// implementations and adapters validate this logical scope consistently, but
// only concrete storage backends encode and join its physical representation.
// Wrappers pass the original components through and must not encode them again.
//
// Concrete backends own physical representation. A directory backend might map
// the example above to:
//
//	<root>/gallery/photos/originals/2026%2Ftrip%2Fphoto.jpg
//
// An S3 backend may use a corresponding object prefix and encoded final object
// name. Database backends can generally store the logical key unchanged. List
// always returns the original logical key, regardless of physical layout.
//
// Layouts, serving, routing, tracing, encryption, and PrefixStore are logical
// layers. They must not perform backend escaping. PrefixStore(store, "thumbs/")
// followed by Key("2026/photo.jpg") sends the complete logical key
// "thumbs/2026/photo.jpg" to the backend, which encodes it once.
//
// # Directory-backed streams
//
// A config directory workspace already implements application and namespace
// hierarchy. Adapt it to direct blob streams with WrapLoaderWorkspace:
//
//	dirs := directory.New("/var/lib/myapp/blobs")
//	streams := blob.WrapLoaderWorkspace(dirs)
//	loader, err := streams.Open("gallery", "photos")
//	if err != nil {
//		return err
//	}
//	defer loader.Close()
//	writer, err := loader.Writer("2026/trip/photo.jpg")
//	if err != nil {
//		return err
//	}
//	if _, err := writer.Write(data); err != nil {
//		_ = writer.Abort()
//		return err
//	}
//	err = writer.Commit()
//
// WrapLoaderWorkspace owns the supplied workspace. Close the StreamWorkspace
// when the application shuts down.
//
// # Serving directory-backed blobs
//
// NewLayoutServeWorkspace turns a StreamWorkspace into a URL-oriented
// Workspace and registers shared HTTP handlers:
//
//	dirs := directory.New("/var/lib/myapp/blobs")
//	workspace, err := blob.NewLayoutServeWorkspace(
//		mux.HandleFunc,
//		publicBaseURL,
//		blob.WithLayoutServePayloadWorkspace(blob.WrapLoaderWorkspace(dirs)),
//		blob.WithLayoutServeLayout(blob.ServeLayoutHeader),
//	)
//
// Header layout stores metadata and payload together. Stream layout stores only
// payload bytes. Sidecar layout stores payload and metadata separately and also
// requires WithLayoutServeMetadataWorkspace. See
// ExampleNewLayoutServeWorkspace and ExampleNewLayoutServeWorkspace_sidecar for
// complete upload and download examples.
//
// # S3-backed blobs
//
// S3 already produces transfer URLs, so it implements Workspace directly and
// does not need the local serving stack:
//
//	workspace, err := s3.NewWorkspace(
//		s3.WithBucket("my-bucket"),
//		s3.WithPrefix("production/blobs"),
//	)
//	store, err := workspace.Open("gallery", "photos")
//	upload, headers, err := store.UploadURL(blob.Key("2026/trip/photo.jpg"))
//
// # Lower-level composition
//
// Use NewServeWorkspace when an application already has a complete
// ObjectWorkspace assembled with NewHeaderLayoutWorkspace,
// NewSidecarLayoutWorkspace, NewStreamLayoutWorkspace, or a custom layout. Use
// NewLayoutServeWorkspace for the common case where the package should assemble
// the layout from payload and metadata workspaces.
//
// CodecStore is only for adapting a standalone third-party physical Store that
// does not already expose logical keys. First-party backend stores encode keys
// themselves and must not be wrapped in CodecStore.
//
// URL codecs are separate from storage-key encoding. Use TokenCodec through
// WithCodec or WithLayoutServeURLCodec when generated URLs must prevent key or
// transfer-parameter tampering. See ExampleServeStore for the lower-level URL
// serving primitives.
//
// A process that does not own the serving storage can use
// NewServeClientWorkspace. Its List, Stat, and Delete operations go through the
// registered HTTP handlers, while UploadURL and DownloadURL construct the same
// browser-compatible capability URLs as ServeStore. ServeWorkspace.Client
// constructs a matching client when both roles are present in one process.
// Serving constructors expose upload/download only by default. Use
// WithStatListDelete(true) to expose management operations at the same prefix,
// or WithStatListDeletePrefix to expose them at a distinct prefix.
// RegisterAll explicitly exposes both groups on one mux and prefix. To keep
// management operations on a private listener, use RegisterUploadDownload on
// the public mux, RegisterStatListDelete on the private mux, and configure the
// client with WithStatListDeleteBaseURL and, when needed,
// WithStatListDeletePrefix.
package blob

import (
	"io"
	"mime"
	"net/http"
	"net/url"
	"time"

	"github.com/ccontavalli/enkit/lib/config"
)

type Descriptor = config.Descriptor

// Key identifies one flat logical blob key. Slashes are data; use
// Workspace.Open to select application and namespace hierarchy.
type Key = config.Key

// StreamWriter is a pending stream write with explicit publication and
// rollback.
type StreamWriter = config.StreamWriter

// ListCallback receives each listed descriptor. Blob listings are key-only,
// so data is always nil.
type ListCallback func(Descriptor, []byte) error

// ListOptions controls blob enumeration.
type ListOptions struct {
	Key ListCallback
}

// ListModifier configures blob enumeration.
type ListModifier func(*ListOptions) error

// ListModifiers is an ordered collection of blob list modifiers.
type ListModifiers []ListModifier

// Apply applies each modifier to opts.
func (mods ListModifiers) Apply(opts *ListOptions) error {
	for _, mod := range mods {
		if mod == nil {
			continue
		}
		if err := mod(opts); err != nil {
			return err
		}
	}
	return nil
}

// WithKey streams descriptors to fn instead of accumulating them in the
// returned slice. Backends may invoke fn while enumerating; fallback backends
// can use Finalize or FinalizeKeys after collecting their results. Data is
// always nil.
func WithKey(fn ListCallback) ListModifier {
	return func(opts *ListOptions) error {
		opts.Key = fn
		return nil
	}
}

func finalizeList[T any](items []T, callback ListCallback, descriptor func(T) Descriptor) ([]T, error) {
	if callback == nil {
		return items, nil
	}
	for _, item := range items {
		if err := callback(descriptor(item), nil); err != nil {
			return nil, err
		}
	}
	return []T{}, nil
}

// Finalize delivers fallback descriptor results to the selected key callback.
func (opts *ListOptions) Finalize(descs []Descriptor) ([]Descriptor, error) {
	return finalizeList(descs, opts.Key, func(desc Descriptor) Descriptor { return desc })
}

// FinalizeKeys delivers fallback layout keys to the selected key callback.
func (opts *ListOptions) FinalizeKeys(keys []string) ([]string, error) {
	return finalizeList(keys, opts.Key, func(key string) Descriptor { return Key(key) })
}

// Workspace opens blob stores in application and namespace hierarchy.
type Workspace interface {
	Open(name string, namespace ...string) (Store, error)
	Close() error
}

// StreamWorkspace opens blob stream loaders in application and namespace
// hierarchy.
type StreamWorkspace interface {
	Open(name string, namespace ...string) (StreamLoader, error)
	Close() error
}

// ObjectWorkspace opens namespace-scoped object layouts whose operations use
// logical object keys.
type ObjectWorkspace interface {
	Open(name string, namespace ...string) (ObjectLayout, error)
	Close() error
}

// Store is a URL-first interface for large blobs. Its keys are flat logical
// strings: a slash is key data, not a path or namespace separator.
type Store interface {
	// List returns flat logical keys in this store.
	List(mods ...ListModifier) ([]Descriptor, error)

	// Stat returns blob metadata without reading blob payload bytes.
	//
	// Checksum and ChecksumAlgorithm report checksum metadata the backend
	// computed and stored for the object. Both are empty when that metadata is
	// unavailable. Stat must not depend on the client having provided a checksum
	// and must not read blob payload bytes. Stores that cannot implement Stat at
	// all return ErrMetadataUnsupported.
	Stat(desc Descriptor) (Stat, error)

	// DownloadURL returns a browser-compatible URL to download the blob
	// content. Modifiers configure desired response headers; implementations
	// encode those overrides into the URL and must not require callers to add
	// request headers.
	DownloadURL(desc Descriptor, mods ...DownloadModifier) (*url.URL, error)

	// UploadURL returns a URL to upload blob content and the headers to include
	// with the upload request.
	UploadURL(desc Descriptor, mods ...UploadModifier) (*url.URL, http.Header, error)

	// Delete removes a blob.
	//
	// If the object does not exist, os.IsNotExist(error) will return true.
	Delete(desc Descriptor) error

	// Close releases any resources owned by the store.
	Close() error
}

// Stat describes backend-observed blob metadata.
//
// Checksum and ChecksumAlgorithm, when present, come from checksum metadata the
// backend computed and stored for the object. Both are empty when unavailable.
// Stat must not read blob payload bytes.
type Stat struct {
	Size              int64
	LastModified      time.Time
	Checksum          string
	ChecksumAlgorithm string
}

// StreamLoader provides streaming access to a backend using flat logical keys.
// A slash in a name is data and does not select another namespace.
type StreamLoader interface {
	List(mods ...config.ListModifier) ([]string, error)

	// Reader returns a stream for a blob key.
	//
	// If the object does not exist, os.IsNotExist(error) will return true.
	Reader(name string) (io.ReadCloser, error)

	// Writer returns a pending stream writer for a blob key.
	//
	// Newly written data must not become visible through Reader, List, or any
	// backend-specific stat/file-info path until Commit succeeds. Abort and a
	// failed Commit must preserve any previously committed object.
	Writer(name string) (StreamWriter, error)

	// Delete removes a blob.
	//
	// If the object does not exist, os.IsNotExist(error) will return true.
	Delete(name string) error

	// Close releases any resources owned by the loader.
	Close() error
}

// ObjectLayout describes how a logical blob object is represented.
type ObjectLayout interface {
	List(mods ...ListModifier) ([]string, error)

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

// UploadOptions controls upload URL generation. Headers contains request
// headers the client should send with the generated URL.
//
// The struct is intentionally extensible so upload-specific controls can be
// added without sharing semantics with downloads.
type UploadOptions struct {
	Headers http.Header
}

// UploadModifier configures upload URL generation.
type UploadModifier func(*UploadOptions) error

// UploadModifiers is an ordered collection of upload modifiers.
type UploadModifiers []UploadModifier

// Apply applies modifiers in order. Later header modifiers replace values set
// by earlier modifiers.
func (mods UploadModifiers) Apply(opts *UploadOptions) error {
	for _, mod := range mods {
		if err := mod(opts); err != nil {
			return err
		}
	}
	return nil
}

// DownloadOptions controls download URL generation. Headers contains desired
// response-header overrides. Download URLs remain standalone browser URLs and
// never require these headers on the request.
//
// The struct is intentionally extensible so download-specific controls can be
// added without sharing semantics with uploads.
type DownloadOptions struct {
	Headers http.Header
}

// DownloadModifier configures download URL generation.
type DownloadModifier func(*DownloadOptions) error

// DownloadModifiers is an ordered collection of download modifiers.
type DownloadModifiers []DownloadModifier

// Apply applies modifiers in order. Later header modifiers replace values set
// by earlier modifiers.
func (mods DownloadModifiers) Apply(opts *DownloadOptions) error {
	for _, mod := range mods {
		if err := mod(opts); err != nil {
			return err
		}
	}
	return nil
}

// WithUploadHeader sets an upload request header. Header semantics and
// validation are backend-specific and may be deferred to the object service.
func WithUploadHeader(name string, values ...string) UploadModifier {
	return func(opts *UploadOptions) error {
		opts.Headers[http.CanonicalHeaderKey(name)] = values
		return nil
	}
}

// WithDownloadHeader requests a download response-header override. Header
// semantics and validation are backend-specific and may be deferred to the
// object service.
func WithDownloadHeader(name string, values ...string) DownloadModifier {
	return func(opts *DownloadOptions) error {
		opts.Headers[http.CanonicalHeaderKey(name)] = values
		return nil
	}
}

// WithUploadFilename stores filename presentation metadata with an upload.
func WithUploadFilename(name string) UploadModifier {
	return WithUploadHeader("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{
		"filename": name,
	}))
}

// WithDownloadFilename overrides the filename presented by a download.
func WithDownloadFilename(name string) DownloadModifier {
	return WithDownloadHeader("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{
		"filename": name,
	}))
}

// WithUploadContentType stores content-type metadata with an upload.
func WithUploadContentType(contentType string) UploadModifier {
	return WithUploadHeader("Content-Type", contentType)
}

// WithDownloadContentType overrides the content type presented by a download.
func WithDownloadContentType(contentType string) DownloadModifier {
	return WithDownloadHeader("Content-Type", contentType)
}
