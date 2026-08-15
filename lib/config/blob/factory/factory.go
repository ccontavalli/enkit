// Package factory creates blob workspaces from flags or direct modifiers.
package factory

import (
	"errors"
	"fmt"
	"net/url"

	"github.com/ccontavalli/enkit/lib/srand"

	"github.com/ccontavalli/enkit/lib/config"
	"github.com/ccontavalli/enkit/lib/config/blob"
	blobs3 "github.com/ccontavalli/enkit/lib/config/blob/s3"
	"github.com/ccontavalli/enkit/lib/config/cryptstore"
	configfactory "github.com/ccontavalli/enkit/lib/config/factory"
	"github.com/ccontavalli/enkit/lib/kflags"
	"github.com/ccontavalli/enkit/lib/khttp"
	"github.com/ccontavalli/enkit/lib/logger"
	"github.com/ccontavalli/enkit/lib/token"
)

const (
	BackendSelfServe = "selfserve"
	BackendS3        = "s3"

	LayoutHeader  = string(blob.ServeLayoutHeader)
	LayoutSidecar = string(blob.ServeLayoutSidecar)
	LayoutStream  = string(blob.ServeLayoutStream)

	URLCodecPlain = "plain"
	URLCodecToken = "token"

	KeyCodecEscaped = "escaped"
	KeyCodecRaw     = "raw"
)

// Flags holds the top-level blob workspace selection.
type Flags struct {
	// Backend selects the blob backend: "selfserve" or "s3".
	Backend string
	// KeyCodec selects how logical object keys are represented by backends.
	KeyCodec string

	SelfServe *SelfServeFlags
	Remote    *RemoteFlags
}

// RemoteFlags groups remote provider configuration. Additional providers such
// as GCS should be added here without changing the top-level flag shape.
type RemoteFlags struct {
	S3 *blobs3.Flags
}

// SelfServeFlags configures a blob workspace served through application HTTP
// handlers.
type SelfServeFlags struct {
	// StreamStore configures the payload stream backend.
	StreamStore *configfactory.Flags
	// MetadataStore configures the metadata store used by sidecar layout.
	MetadataStore *configfactory.Flags

	Layout   string
	BaseURL  string
	Prefix   string
	URLCodec string
	URLToken *blob.TokenCodecFlags

	Encryption *EncryptionFlags
}

// EncryptionFlags configures streaming payload encryption for self-served
// blob storage.
type EncryptionFlags struct {
	Keyset []byte
}

// Options holds NewWorkspace configuration.
type Options struct {
	Backend   string
	SelfServe []SelfServeModifier
	Remote    []RemoteModifier
}

// SelfServeOptions holds NewSelfServeWorkspace configuration.
type SelfServeOptions struct {
	BaseURL string
	Prefix  string

	Layout          blob.ServeLayout
	ObjectWorkspace blob.ObjectWorkspace
	Payload         blob.StreamWorkspace
	PayloadStore    []configfactory.Modifier
	Metadata        config.StoreWorkspace
	MetadataStore   []configfactory.Modifier

	URLCodec     blob.URLCodec
	URLCodecName string
	URLToken     *blob.TokenCodecFlags

	Encryption EncryptionOptions
	KeyCodec   config.KeyCodec
}

// RemoteOptions holds NewRemoteWorkspace configuration.
type RemoteOptions struct {
	S3       []blobs3.Option
	KeyCodec config.KeyCodec
}

// EncryptionOptions configures self-served payload encryption.
type EncryptionOptions struct {
	Keyset        []byte
	StreamEncoder token.StreamEncoder
}

// Modifier configures Options.
type Modifier func(*Options) error

type Modifiers []Modifier

func (mods Modifiers) Apply(opts *Options) error {
	for _, mod := range mods {
		if err := mod(opts); err != nil {
			return err
		}
	}
	return nil
}

// SelfServeModifier configures SelfServeOptions.
type SelfServeModifier func(*SelfServeOptions) error

type SelfServeModifiers []SelfServeModifier

func (mods SelfServeModifiers) Apply(opts *SelfServeOptions) error {
	for _, mod := range mods {
		if err := mod(opts); err != nil {
			return err
		}
	}
	return nil
}

// RemoteModifier configures RemoteOptions.
type RemoteModifier func(*RemoteOptions) error

type RemoteModifiers []RemoteModifier

func (mods RemoteModifiers) Apply(opts *RemoteOptions) error {
	for _, mod := range mods {
		if err := mod(opts); err != nil {
			return err
		}
	}
	return nil
}

// DefaultFlags returns the default unified blob flags.
func DefaultFlags() *Flags {
	return &Flags{
		Backend:   BackendSelfServe,
		KeyCodec:  KeyCodecEscaped,
		SelfServe: DefaultSelfServeFlags(),
		Remote:    DefaultRemoteFlags(),
	}
}

// DefaultRemoteFlags returns the default remote-provider flags.
func DefaultRemoteFlags() *RemoteFlags {
	return &RemoteFlags{
		S3: blobs3.DefaultFlags(),
	}
}

// DefaultSelfServeFlags returns the default self-served blob flags.
func DefaultSelfServeFlags() *SelfServeFlags {
	payload := configfactory.DefaultFlags()
	payload.StoreType = "directory"

	metadata := configfactory.DefaultFlags()
	metadata.StoreType = "directory:json"

	return &SelfServeFlags{
		StreamStore:   payload,
		MetadataStore: metadata,
		Layout:        LayoutHeader,
		Prefix:        blob.DefaultServePrefix,
		URLCodec:      URLCodecPlain,
		URLToken:      blob.DefaultTokenCodecFlags(),
		Encryption:    DefaultEncryptionFlags(),
	}
}

// DefaultEncryptionFlags returns disabled encryption flags.
func DefaultEncryptionFlags() *EncryptionFlags {
	return &EncryptionFlags{}
}

// Register registers unified blob flags.
func (f *Flags) Register(set kflags.FlagSet, prefix string) *Flags {
	set.StringVar(&f.Backend, prefix+"blob-backend", f.Backend, "Blob backend to use. selfserve stores blobs in a configured local/config loader and serves upload/download URLs through this process' HTTP handlers; s3 stores blobs directly in S3 and returns presigned S3 URLs")
	set.StringVar(&f.KeyCodec, prefix+"blob-key-codec", f.KeyCodec, "How logical blob keys are stored: escaped protects path separators and percent signs; raw accesses legacy unescaped physical keys")
	f.SelfServe.Register(set, prefix)
	f.Remote.Register(set, prefix)
	return f
}

// Register registers remote-provider blob flags.
func (f *RemoteFlags) Register(set kflags.FlagSet, prefix string) *RemoteFlags {
	f.S3.Register(set, prefix)
	return f
}

// Register registers self-served blob flags.
func (f *SelfServeFlags) Register(set kflags.FlagSet, prefix string) *SelfServeFlags {
	set.StringVar(&f.BaseURL, prefix+"blob-selfserve-base-url", f.BaseURL, "Public base URL used to build self-served blob upload and download URLs, for example https://example.com")
	set.StringVar(&f.Prefix, prefix+"blob-selfserve-prefix", f.Prefix, "HTTP path prefix where self-served blob upload/download handlers are registered")
	set.StringVar(&f.Layout, prefix+"blob-selfserve-layout", f.Layout, "Self-served blob object layout. header stores metadata and payload in one seekable object with a clear fixed-size header; sidecar stores payload and metadata as separate records, useful for non-seekable or separately managed metadata backends; stream stores only payload bytes and does not support stored metadata/stat metadata")
	set.StringVar(&f.URLCodec, prefix+"blob-selfserve-url-codec", f.URLCodec, "Self-served blob URL protection. plain keeps blob paths and transfer parameters readable and editable in URLs; token encrypts/signs blob paths and transfer parameters so generated URLs cannot be tampered with")
	f.StreamStore.Register(set, prefix+"blob-selfserve-payload-")
	f.MetadataStore.Register(set, prefix+"blob-selfserve-metadata-")
	f.URLToken.Register(set, prefix+"blob-selfserve-url-")
	f.Encryption.Register(set, prefix)
	return f
}

// Register registers self-served blob encryption flags.
func (f *EncryptionFlags) Register(set kflags.FlagSet, prefix string) *EncryptionFlags {
	set.ByteFileVar(&f.Keyset, prefix+"blob-selfserve-encryption-keyset", "", "Path of the file (or embedded asset) containing the Tink streaming AEAD keyset used to encrypt self-served blob payload bytes at rest. When omitted or empty, payloads are stored without this encryption layer. header layout keeps the metadata header cleartext and encrypts only payload bytes; sidecar and stream encrypt the whole payload object", kflags.WithContent(f.Keyset))
	return f
}

// FromFlags validates parsed flags and applies the corresponding modifiers.
func FromFlags(flags *Flags) Modifier {
	return func(opts *Options) error {
		return Modifiers{
			WithBackend(flags.Backend),
			WithKeyCodecName(flags.KeyCodec),
			WithSelfServeOptions(FromSelfServeFlags(flags.SelfServe)),
			WithRemoteOptions(FromRemoteFlags(flags.Remote)),
		}.Apply(opts)
	}
}

// WithKeyCodecName selects the physical representation of logical blob keys.
func WithKeyCodecName(name string) Modifier {
	return func(opts *Options) error {
		codec, err := KeyCodecByName(name)
		if err != nil {
			return err
		}
		return WithKeyCodec(codec)(opts)
	}
}

// WithKeyCodec sets the physical key codec for every blob backend.
func WithKeyCodec(codec config.KeyCodec) Modifier {
	return func(opts *Options) error {
		if codec == nil {
			return fmt.Errorf("blob key codec is required")
		}
		return Modifiers{
			WithSelfServeOptions(WithSelfServeKeyCodec(codec)),
			WithRemoteOptions(WithRemoteKeyCodec(codec)),
		}.Apply(opts)
	}
}

// KeyCodecByName returns the configured physical key codec for name.
func KeyCodecByName(name string) (config.KeyCodec, error) {
	switch name {
	case "", KeyCodecEscaped:
		return config.DefaultKeyCodec(), nil
	case KeyCodecRaw:
		return config.IdentityKeyCodec{}, nil
	default:
		return nil, fmt.Errorf("unknown blob key codec: %s", name)
	}
}

// FromSelfServeFlags validates parsed self-serve flags and applies the
// corresponding self-serve modifiers.
func FromSelfServeFlags(flags *SelfServeFlags) SelfServeModifier {
	return func(opts *SelfServeOptions) error {
		mods := SelfServeModifiers{
			WithSelfServeBaseURL(flags.BaseURL),
			WithSelfServePrefix(flags.Prefix),
			WithSelfServeLayout(flags.Layout),
			WithSelfServePayloadStore(configfactory.FromFlags(flags.StreamStore)),
			WithSelfServeMetadataStore(configfactory.FromFlags(flags.MetadataStore)),
			WithSelfServeURLCodecName(flags.URLCodec),
			WithSelfServeURLTokenFlags(flags.URLToken),
		}
		if len(flags.Encryption.Keyset) > 0 {
			mods = append(mods, WithSelfServeEncryption(flags.Encryption.Keyset))
		}
		return mods.Apply(opts)
	}
}

// FromRemoteFlags validates parsed remote flags and applies remote modifiers.
func FromRemoteFlags(flags *RemoteFlags) RemoteModifier {
	return func(opts *RemoteOptions) error {
		return WithS3Options(blobs3.FromFlags(flags.S3))(opts)
	}
}

// WithBackend selects the blob backend.
func WithBackend(backend string) Modifier {
	return func(opts *Options) error {
		if backend == "" {
			backend = BackendSelfServe
		}
		switch backend {
		case BackendSelfServe, BackendS3:
			opts.Backend = backend
			return nil
		default:
			return fmt.Errorf("unknown blob backend: %s", backend)
		}
	}
}

// WithSelfServeOptions applies modifiers used when Backend is "selfserve".
func WithSelfServeOptions(mods ...SelfServeModifier) Modifier {
	return func(opts *Options) error {
		opts.SelfServe = append(opts.SelfServe, mods...)
		return nil
	}
}

// WithRemoteOptions applies modifiers used when Backend is a remote provider.
func WithRemoteOptions(mods ...RemoteModifier) Modifier {
	return func(opts *Options) error {
		opts.Remote = append(opts.Remote, mods...)
		return nil
	}
}

// WithSelfServeBaseURL sets the public URL used to generate self-served blob URLs.
func WithSelfServeBaseURL(baseURL string) SelfServeModifier {
	return func(opts *SelfServeOptions) error {
		opts.BaseURL = baseURL
		return nil
	}
}

// WithSelfServePrefix sets the HTTP path prefix for self-served blob handlers.
func WithSelfServePrefix(prefix string) SelfServeModifier {
	return func(opts *SelfServeOptions) error {
		if prefix == "" {
			prefix = blob.DefaultServePrefix
		}
		opts.Prefix = prefix
		return nil
	}
}

// WithSelfServeLayout selects the object layout for generated self-served stores.
func WithSelfServeLayout(layout string) SelfServeModifier {
	return func(opts *SelfServeOptions) error {
		if layout == "" {
			layout = LayoutHeader
		}
		switch layout {
		case LayoutHeader, LayoutSidecar, LayoutStream:
			opts.Layout = blob.ServeLayout(layout)
			return nil
		default:
			return fmt.Errorf("unknown self-served blob layout: %s", layout)
		}
	}
}

// WithSelfServeObjectWorkspace supplies a prebuilt object workspace.
func WithSelfServeObjectWorkspace(workspace blob.ObjectWorkspace) SelfServeModifier {
	return func(opts *SelfServeOptions) error {
		if workspace == nil {
			return fmt.Errorf("self-served blob object workspace is required")
		}
		opts.ObjectWorkspace = workspace
		return nil
	}
}

// WithSelfServePayloadWorkspace supplies a prebuilt payload stream workspace.
func WithSelfServePayloadWorkspace(workspace blob.StreamWorkspace) SelfServeModifier {
	return func(opts *SelfServeOptions) error {
		if workspace == nil {
			return fmt.Errorf("self-served blob payload workspace is required")
		}
		opts.Payload = workspace
		return nil
	}
}

// WithSelfServePayloadStore configures the payload stream workspace through
// lib/config/factory.
func WithSelfServePayloadStore(mods ...configfactory.Modifier) SelfServeModifier {
	return func(opts *SelfServeOptions) error {
		opts.PayloadStore = append([]configfactory.Modifier(nil), mods...)
		return nil
	}
}

// WithSelfServeMetadataWorkspace supplies a prebuilt metadata workspace for sidecar layout.
func WithSelfServeMetadataWorkspace(workspace config.StoreWorkspace) SelfServeModifier {
	return func(opts *SelfServeOptions) error {
		if workspace == nil {
			return fmt.Errorf("self-served blob metadata workspace is required")
		}
		opts.Metadata = workspace
		return nil
	}
}

// WithSelfServeMetadataStore configures the sidecar metadata workspace through
// lib/config/factory.
func WithSelfServeMetadataStore(mods ...configfactory.Modifier) SelfServeModifier {
	return func(opts *SelfServeOptions) error {
		opts.MetadataStore = append([]configfactory.Modifier(nil), mods...)
		return nil
	}
}

// WithSelfServeURLCodec supplies a prebuilt URL codec.
func WithSelfServeURLCodec(codec blob.URLCodec) SelfServeModifier {
	return func(opts *SelfServeOptions) error {
		if codec == nil {
			return fmt.Errorf("self-served blob URL codec is required")
		}
		opts.URLCodec = codec
		return nil
	}
}

// WithSelfServeURLCodecName selects a built-in URL codec.
func WithSelfServeURLCodecName(name string) SelfServeModifier {
	return func(opts *SelfServeOptions) error {
		if name == "" {
			name = URLCodecPlain
		}
		switch name {
		case URLCodecPlain, URLCodecToken:
			opts.URLCodecName = name
			return nil
		default:
			return fmt.Errorf("unknown self-served blob URL codec: %s", name)
		}
	}
}

// WithSelfServeURLTokenFlags configures the built-in token URL codec.
func WithSelfServeURLTokenFlags(flags *blob.TokenCodecFlags) SelfServeModifier {
	return func(opts *SelfServeOptions) error {
		opts.URLToken = flags
		return nil
	}
}

// WithSelfServeEncryption configures streaming encryption from a serialized keyset.
func WithSelfServeEncryption(keyset []byte) SelfServeModifier {
	return func(opts *SelfServeOptions) error {
		if len(keyset) == 0 {
			return fmt.Errorf("self-served blob encryption keyset is required")
		}
		opts.Encryption.Keyset = append([]byte(nil), keyset...)
		opts.Encryption.StreamEncoder = nil
		return nil
	}
}

// WithSelfServeStreamEncoder configures streaming encryption with a prebuilt encoder.
func WithSelfServeStreamEncoder(encoder token.StreamEncoder) SelfServeModifier {
	return func(opts *SelfServeOptions) error {
		if encoder == nil {
			return fmt.Errorf("self-served blob stream encoder is required")
		}
		opts.Encryption.StreamEncoder = encoder
		opts.Encryption.Keyset = nil
		return nil
	}
}

// WithSelfServeKeyCodec sets the physical key codec for self-served payloads.
func WithSelfServeKeyCodec(codec config.KeyCodec) SelfServeModifier {
	return func(opts *SelfServeOptions) error {
		if codec == nil {
			return fmt.Errorf("self-served blob key codec is required")
		}
		opts.KeyCodec = codec
		return nil
	}
}

// WithS3Options configures the S3 remote provider.
func WithS3Options(mods ...blobs3.Option) RemoteModifier {
	return func(opts *RemoteOptions) error {
		opts.S3 = append(opts.S3, mods...)
		return nil
	}
}

// WithRemoteKeyCodec sets the physical key codec for remote blob stores.
func WithRemoteKeyCodec(codec config.KeyCodec) RemoteModifier {
	return func(opts *RemoteOptions) error {
		if codec == nil {
			return fmt.Errorf("remote blob key codec is required")
		}
		opts.KeyCodec = codec
		return nil
	}
}

// NewWorkspace creates a blob workspace.
func NewWorkspace(rng srand.Rand, register khttp.RegisterFunc, mods ...Modifier) (blob.Workspace, error) {
	opts := Options{Backend: BackendSelfServe}
	if err := Modifiers(mods).Apply(&opts); err != nil {
		return nil, err
	}
	switch opts.Backend {
	case BackendSelfServe:
		return NewSelfServeWorkspace(rng, register, opts.SelfServe...)
	case BackendS3:
		return NewRemoteWorkspace(rng, opts.Backend, opts.Remote...)
	default:
		return nil, fmt.Errorf("unknown blob backend: %s", opts.Backend)
	}
}

// NewRemoteWorkspace creates a remote-provider blob workspace.
func NewRemoteWorkspace(_ srand.Rand, backend string, mods ...RemoteModifier) (blob.Workspace, error) {
	opts := RemoteOptions{KeyCodec: config.DefaultKeyCodec()}
	if err := RemoteModifiers(mods).Apply(&opts); err != nil {
		return nil, err
	}
	switch backend {
	case BackendS3:
		s3Opts := []blobs3.Option{blobs3.WithKeyCodec(opts.KeyCodec)}
		s3Opts = append(s3Opts, opts.S3...)
		return blobs3.NewWorkspace(s3Opts...)
	default:
		return nil, fmt.Errorf("unknown remote blob backend: %s", backend)
	}
}

// NewS3Workspace creates an S3-backed blob workspace.
func NewS3Workspace(mods ...blobs3.Option) (blob.Workspace, error) {
	return blobs3.NewWorkspace(mods...)
}

// NewSelfServeWorkspace creates a self-served blob workspace and registers its
// HTTP handlers.
func NewSelfServeWorkspace(rng srand.Rand, register khttp.RegisterFunc, mods ...SelfServeModifier) (blob.Workspace, error) {
	if register == nil {
		return nil, fmt.Errorf("self-served blob register function is required")
	}
	opts := defaultSelfServeOptions()
	if err := SelfServeModifiers(mods).Apply(&opts); err != nil {
		return nil, err
	}
	if opts.BaseURL == "" {
		return nil, fmt.Errorf("self-served blob base URL is required")
	}
	baseURL, err := url.Parse(opts.BaseURL)
	if err != nil {
		return nil, err
	}
	if baseURL.Scheme == "" || baseURL.Host == "" {
		return nil, fmt.Errorf("self-served blob base URL must include scheme and host")
	}
	var codec blob.URLCodec
	if opts.URLCodec != nil {
		codec = opts.URLCodec
	} else {
		switch opts.URLCodecName {
		case "", URLCodecPlain:
			codec = blob.PlainCodec{}
		case URLCodecToken:
			if rng == nil {
				return nil, fmt.Errorf("rng is required for token blob URLs")
			}
			codec, err = blob.NewTokenCodec(blob.WithTokenRand(rng), blob.WithTokenFlags(opts.URLToken))
			if err != nil {
				return nil, err
			}
		default:
			return nil, fmt.Errorf("unknown self-served blob URL codec: %s", opts.URLCodecName)
		}
	}
	workspace, err := opts.resolveObjectWorkspace(rng)
	if err != nil {
		return nil, err
	}
	serve, err := blob.NewServeWorkspace(
		workspace,
		register,
		baseURL,
		blob.WithPrefix(opts.Prefix),
		blob.WithCodec(codec),
	)
	if err != nil {
		return nil, errors.Join(err, workspace.Close())
	}
	if opts.Encryption.enabled() {
		logger.Go.Infof("self-served blob payload encryption enabled")
	} else {
		logger.Go.Infof("self-served blob payload encryption disabled")
	}
	return serve, nil
}

// NewSelfServeObjectWorkspace creates an offline object workspace using the
// same payload, metadata, layout, key-codec, and encryption orchestration as
// NewSelfServeWorkspace, without registering HTTP handlers.
func NewSelfServeObjectWorkspace(rng srand.Rand, mods ...SelfServeModifier) (blob.ObjectWorkspace, error) {
	opts := defaultSelfServeOptions()
	if err := SelfServeModifiers(mods).Apply(&opts); err != nil {
		return nil, err
	}
	return opts.resolveObjectWorkspace(rng)
}

func defaultSelfServeOptions() SelfServeOptions {
	flags := DefaultSelfServeFlags()
	return SelfServeOptions{
		Prefix:        flags.Prefix,
		Layout:        blob.ServeLayout(flags.Layout),
		PayloadStore:  []configfactory.Modifier{configfactory.FromFlags(flags.StreamStore)},
		MetadataStore: []configfactory.Modifier{configfactory.FromFlags(flags.MetadataStore)},
		URLCodecName:  flags.URLCodec,
		URLToken:      flags.URLToken,
		KeyCodec:      config.DefaultKeyCodec(),
	}
}

func (opts *SelfServeOptions) resolveObjectWorkspace(rng srand.Rand) (blob.ObjectWorkspace, error) {
	if opts.ObjectWorkspace != nil {
		return opts.ObjectWorkspace, nil
	}
	stream, err := opts.resolvePayloadWorkspace(rng)
	if err != nil {
		return nil, err
	}

	switch opts.Layout {
	case "", blob.ServeLayoutHeader:
		var codec blob.PayloadCodec
		if opts.Encryption.enabled() {
			encoder, encoderErr := opts.streamEncoder()
			if encoderErr != nil {
				return nil, errors.Join(encoderErr, stream.Close())
			}
			codec, err = cryptstore.NewPayloadCodec(cryptstore.WithStreamEncoder(encoder))
			if err != nil {
				return nil, errors.Join(err, stream.Close())
			}
		}
		return blob.NewHeaderLayoutWorkspace(stream, codec), nil
	case blob.ServeLayoutSidecar:
		metadata, err := opts.resolveMetadataWorkspace(rng)
		if err != nil {
			return nil, errors.Join(err, stream.Close())
		}
		return blob.NewSidecarLayoutWorkspace(
			stream,
			&namespacedStoreWorkspace{
				inner:     metadata,
				namespace: []string{blob.DefaultLayoutServeSidecarMetadataNamespace},
			},
		), nil
	case blob.ServeLayoutStream:
		return blob.NewStreamLayoutWorkspace(stream), nil
	default:
		return nil, errors.Join(
			fmt.Errorf("unknown self-served blob layout: %s", opts.Layout),
			stream.Close(),
		)
	}
}

func (opts *SelfServeOptions) resolvePayloadWorkspace(rng srand.Rand) (blob.StreamWorkspace, error) {
	stream := opts.Payload
	if stream == nil {
		mods := []configfactory.Modifier{configfactory.WithKeyCodec(opts.KeyCodec)}
		mods = append(mods, opts.PayloadStore...)
		loader, err := configfactory.NewLoader(rng, mods...)
		if err != nil {
			return nil, err
		}
		stream = blob.WrapLoaderWorkspace(loader)
	}
	if opts.Encryption.enabled() && opts.Layout != blob.ServeLayoutHeader {
		encoder, err := opts.streamEncoder()
		if err != nil {
			return nil, errors.Join(err, stream.Close())
		}
		wrapped, err := cryptstore.NewStreamWorkspace(stream, cryptstore.WithStreamEncoder(encoder))
		if err != nil {
			return nil, errors.Join(err, stream.Close())
		}
		return wrapped, nil
	}
	return stream, nil
}

func (opts *SelfServeOptions) resolveMetadataWorkspace(rng srand.Rand) (config.StoreWorkspace, error) {
	if opts.Metadata != nil {
		return opts.Metadata, nil
	}
	mods := []configfactory.Modifier{configfactory.WithKeyCodec(opts.KeyCodec)}
	mods = append(mods, opts.MetadataStore...)
	return configfactory.NewStore(rng, mods...)
}

func (opts *SelfServeOptions) streamEncoder() (token.StreamEncoder, error) {
	if opts.Encryption.StreamEncoder != nil {
		return opts.Encryption.StreamEncoder, nil
	}
	if len(opts.Encryption.Keyset) == 0 {
		return nil, fmt.Errorf("self-served blob encryption keyset is required")
	}
	return token.NewStreamingEncoderFromKeyset(opts.Encryption.Keyset)
}

func (opts EncryptionOptions) enabled() bool {
	return opts.StreamEncoder != nil || len(opts.Keyset) > 0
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

func appendNamespace(prefix, namespace []string) []string {
	scoped := make([]string, 0, len(prefix)+len(namespace))
	scoped = append(scoped, prefix...)
	return append(scoped, namespace...)
}
