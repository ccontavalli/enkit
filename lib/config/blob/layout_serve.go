package blob

import (
	"fmt"
	"net/url"

	"github.com/ccontavalli/enkit/lib/config"
	"github.com/ccontavalli/enkit/lib/khttp"
)

// ServeLayout selects how a served blob object is represented in backing
// storage.
type ServeLayout string

const (
	// ServeLayoutHeader stores object metadata and payload bytes in one
	// seekable payload object. Metadata is kept in a fixed cleartext header.
	ServeLayoutHeader ServeLayout = "header"
	// ServeLayoutSidecar stores payload bytes and metadata as separate
	// records. This is useful when payload storage is not seekable or metadata
	// should live in a different config store.
	ServeLayoutSidecar ServeLayout = "sidecar"
	// ServeLayoutStream stores only payload bytes and does not support
	// metadata or Stat metadata.
	ServeLayoutStream ServeLayout = "stream"

	// DefaultLayoutServeSidecarMetadataNamespace is the default namespace
	// prefix used for metadata records when ServeLayoutSidecar uses the same
	// logical app/namespace as payload records.
	DefaultLayoutServeSidecarMetadataNamespace = ".blob-metadata"
)

// LayoutServeOptions configures NewLayoutServeWorkspace.
//
// Most callers should use the WithLayoutServe... option functions instead of
// constructing this struct directly.
type LayoutServeOptions struct {
	// Prefix is the HTTP path prefix where blob handlers are
	// registered. Empty uses DefaultServePrefix.
	Prefix string
	// StatListDeletePrefix enables backend-facing Stat, List, and Delete HTTP
	// operations. A non-nil empty value uses Prefix.
	StatListDeletePrefix *string
	// Layout selects the object layout. Empty uses ServeLayoutHeader.
	Layout ServeLayout

	// ObjectWorkspace supplies a complete object workspace. When set, Payload,
	// Metadata, MetadataNamespace, and PayloadCodec are ignored.
	ObjectWorkspace ObjectWorkspace
	// Payload is the stream workspace used by header, sidecar, and stream
	// layouts.
	Payload StreamWorkspace
	// Metadata is required by ServeLayoutSidecar.
	Metadata config.StoreWorkspace

	// MetadataNamespace is prepended to metadata namespaces in sidecar layout.
	// Empty disables namespacing.
	MetadataNamespace []string
	// PayloadCodec wraps header-layout payload bytes. This is commonly used for
	// encryption while keeping header metadata readable.
	PayloadCodec PayloadCodec
	// URLCodec protects generated upload/download URLs. Nil uses PlainCodec.
	URLCodec URLCodec
}

// LayoutServeOption mutates LayoutServeOptions.
type LayoutServeOption func(*LayoutServeOptions) error

type layoutServeOptionsList []LayoutServeOption

func (mods layoutServeOptionsList) Apply(opts *LayoutServeOptions) error {
	for _, mod := range mods {
		if err := mod(opts); err != nil {
			return err
		}
	}
	return nil
}

// NewLayoutServeWorkspace builds a namespace-opening ServeWorkspace and
// registers its upload/download handlers. Stat, List, and Delete are registered
// only when explicitly enabled.
//
// Prefer this constructor for normal application-managed blob storage. It takes
// the lower-level payload and metadata workspaces, chooses a standard object
// layout from ServeLayoutHeader, ServeLayoutSidecar, or
// ServeLayoutStream, then delegates serving to NewServeWorkspace.
//
// The returned workspace opens Store instances scoped by app name and optional
// namespace. Generated URLs route back through the provided register function.
// At minimum, callers must provide either WithLayoutServePayloadWorkspace or
// WithLayoutServeObjectWorkspace.
//
// Header layout is the default. Use WithLayoutServeLayout to select sidecar or
// stream layout, WithLayoutServeMetadataWorkspace for sidecar metadata, and
// WithLayoutServeURLCodec to prevent URL tampering.
//
// Use NewServeWorkspace instead when the caller already has a complete
// ObjectWorkspace or needs layout composition that these standard options do not
// expose.
func NewLayoutServeWorkspace(register khttp.RegisterFunc, baseURL *url.URL, mods ...LayoutServeOption) (*ServeWorkspace, error) {
	if register == nil {
		return nil, fmt.Errorf("blob serve register function is required")
	}
	if baseURL == nil {
		return nil, fmt.Errorf("blob serve base URL is required")
	}
	opts := defaultLayoutServeOptions()
	if err := layoutServeOptionsList(mods).Apply(&opts); err != nil {
		return nil, err
	}
	workspace, err := opts.objectWorkspace()
	if err != nil {
		return nil, err
	}
	serveMods := []ServeStoreOption{
		WithPrefix(opts.Prefix),
		WithCodec(opts.URLCodec),
	}
	if opts.StatListDeletePrefix != nil {
		serveMods = append(serveMods, WithStatListDeletePrefix(*opts.StatListDeletePrefix))
	}
	serve, err := NewServeWorkspace(
		workspace,
		register,
		baseURL,
		serveMods...,
	)
	if err != nil {
		_ = workspace.Close()
		return nil, err
	}
	return serve, nil
}

func defaultLayoutServeOptions() LayoutServeOptions {
	return LayoutServeOptions{
		Layout:            ServeLayoutHeader,
		MetadataNamespace: []string{DefaultLayoutServeSidecarMetadataNamespace},
	}
}

// WithLayoutServePrefix sets the HTTP path prefix for blob handlers.
//
// Empty uses DefaultServePrefix.
func WithLayoutServePrefix(prefix string) LayoutServeOption {
	return func(opts *LayoutServeOptions) error {
		opts.Prefix = prefix
		return nil
	}
}

// WithLayoutServeStatListDelete enables or disables serving Stat, List, and
// Delete. Enabling uses the final upload/download prefix; disabling clears a
// previously configured management prefix.
func WithLayoutServeStatListDelete(enabled bool) LayoutServeOption {
	return func(opts *LayoutServeOptions) error {
		if !enabled {
			opts.StatListDeletePrefix = nil
			return nil
		}
		prefix := ""
		opts.StatListDeletePrefix = &prefix
		return nil
	}
}

// WithLayoutServeStatListDeletePrefix enables Stat, List, and Delete at prefix.
// An empty prefix uses the final upload/download prefix.
func WithLayoutServeStatListDeletePrefix(prefix string) LayoutServeOption {
	return func(opts *LayoutServeOptions) error {
		opts.StatListDeletePrefix = &prefix
		return nil
	}
}

// WithLayoutServeLayout selects the object layout used for stores opened from
// the layout-serving workspace.
//
// Empty uses ServeLayoutHeader.
func WithLayoutServeLayout(layout ServeLayout) LayoutServeOption {
	return func(opts *LayoutServeOptions) error {
		if layout == "" {
			layout = ServeLayoutHeader
		}
		switch layout {
		case ServeLayoutHeader, ServeLayoutSidecar, ServeLayoutStream:
			opts.Layout = layout
			return nil
		default:
			return fmt.Errorf("unknown blob serve layout: %s", layout)
		}
	}
}

// WithLayoutServeObjectWorkspace supplies a fully constructed object workspace.
//
// Use this when the caller has already selected and configured the object
// layout. When set, NewLayoutServeWorkspace does not use the payload or metadata
// workspace options.
func WithLayoutServeObjectWorkspace(workspace ObjectWorkspace) LayoutServeOption {
	return func(opts *LayoutServeOptions) error {
		if workspace == nil {
			return fmt.Errorf("blob serve object workspace is required")
		}
		opts.ObjectWorkspace = workspace
		return nil
	}
}

// WithLayoutServePayloadWorkspace supplies the payload stream workspace used by
// header, sidecar, and stream layouts.
func WithLayoutServePayloadWorkspace(workspace StreamWorkspace) LayoutServeOption {
	return func(opts *LayoutServeOptions) error {
		if workspace == nil {
			return fmt.Errorf("blob serve payload workspace is required")
		}
		opts.Payload = workspace
		return nil
	}
}

// WithLayoutServeMetadataWorkspace supplies the metadata store workspace required
// by ServeLayoutSidecar.
func WithLayoutServeMetadataWorkspace(workspace config.StoreWorkspace) LayoutServeOption {
	return func(opts *LayoutServeOptions) error {
		if workspace == nil {
			return fmt.Errorf("blob serve metadata workspace is required")
		}
		opts.Metadata = workspace
		return nil
	}
}

// WithLayoutServeMetadataNamespace sets the namespace prefix used for sidecar
// metadata records.
//
// By default, metadata is stored under
// DefaultLayoutServeSidecarMetadataNamespace so it cannot appear next to
// payload objects when both use the same backing store. Pass no namespace
// values to disable this extra prefix.
func WithLayoutServeMetadataNamespace(namespace ...string) LayoutServeOption {
	return func(opts *LayoutServeOptions) error {
		opts.MetadataNamespace = append([]string(nil), namespace...)
		return nil
	}
}

// WithLayoutServePayloadCodec wraps header-layout payload bytes.
//
// The codec is applied only to payload bytes. Header metadata remains cleartext.
// Sidecar and stream layouts should wrap the payload StreamWorkspace instead.
func WithLayoutServePayloadCodec(codec PayloadCodec) LayoutServeOption {
	return func(opts *LayoutServeOptions) error {
		opts.PayloadCodec = codec
		return nil
	}
}

// WithLayoutServeURLCodec sets the codec used to encode generated upload and
// download URLs.
//
// Use a token codec when URLs must be tamper-resistant. Nil is invalid; omit the
// option to use PlainCodec.
func WithLayoutServeURLCodec(codec URLCodec) LayoutServeOption {
	return func(opts *LayoutServeOptions) error {
		if codec == nil {
			return fmt.Errorf("blob serve URL codec is required")
		}
		opts.URLCodec = codec
		return nil
	}
}

func (opts *LayoutServeOptions) objectWorkspace() (ObjectWorkspace, error) {
	if opts.ObjectWorkspace != nil {
		return opts.ObjectWorkspace, nil
	}
	if opts.Payload == nil {
		return nil, fmt.Errorf("blob serve payload workspace is required")
	}
	switch opts.Layout {
	case "", ServeLayoutHeader:
		return NewHeaderLayoutWorkspace(opts.Payload, opts.PayloadCodec), nil
	case ServeLayoutSidecar:
		if opts.Metadata == nil {
			return nil, fmt.Errorf("blob serve metadata workspace is required")
		}
		return NewSidecarLayoutWorkspace(
			opts.Payload,
			withNamespace(opts.Metadata, opts.MetadataNamespace...),
		), nil
	case ServeLayoutStream:
		return NewStreamLayoutWorkspace(opts.Payload), nil
	default:
		return nil, fmt.Errorf("unknown blob serve layout: %s", opts.Layout)
	}
}

func withNamespace(workspace config.StoreWorkspace, namespace ...string) config.StoreWorkspace {
	if len(namespace) == 0 {
		return workspace
	}
	return &namespacedStoreWorkspace{
		inner:     workspace,
		namespace: append([]string(nil), namespace...),
	}
}

type namespacedStoreWorkspace struct {
	inner     config.StoreWorkspace
	namespace []string
}

func (w *namespacedStoreWorkspace) Open(name string, namespace ...string) (config.Store, error) {
	scoped := appendNamespace(w.namespace, namespace)
	if err := config.ValidateScope(name, scoped...); err != nil {
		return nil, err
	}
	return w.inner.Open(name, scoped...)
}

func (w *namespacedStoreWorkspace) Explore(name string, namespace ...string) (config.Explorer, error) {
	scoped := appendNamespace(w.namespace, namespace)
	if err := config.ValidateScope(name, scoped...); err != nil {
		return nil, err
	}
	return w.inner.Explore(name, scoped...)
}

func (w *namespacedStoreWorkspace) ParsePath(path string) (config.ParsedPath, error) {
	return w.inner.ParsePath(path)
}

func (w *namespacedStoreWorkspace) Close() error {
	return w.inner.Close()
}

func appendNamespace(prefix []string, namespace []string) []string {
	scoped := make([]string, 0, len(prefix)+len(namespace))
	scoped = append(scoped, prefix...)
	scoped = append(scoped, namespace...)
	return scoped
}
