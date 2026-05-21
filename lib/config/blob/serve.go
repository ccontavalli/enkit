package blob

import (
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/ccontavalli/enkit/lib/khttp"
)

// ServeStore publishes upload/download URLs and serves blob content.
//
// Recommended usage:
// - Use a URL codec that encrypts or signs keys and parameters to prevent
//   tampering (for example TokenCodec).
// - Use separate encoders for keys and parameters so each can be rotated
//   independently.
// - If you need deterministic URLs for caching, use a stable nonce, but be
//   aware this is cryptographically weaker because it reveals repeats.
//
// Example: serve blob URLs with inline metadata.
//
//    mux := http.NewServeMux()
//    baseURL, _ := url.Parse("https://example.com")
//    store, _ := blob.NewServeStore(loader, mux.HandleFunc, baseURL,
//        blob.WithPrefix("/blobs/"),
//        blob.WithMetadata(blob.InlineMetadata{}))
//
//    // In a handler:
//    url, _ := store.DownloadURL(blob.Key("report.pdf"),
//        blob.WithFilename("report.pdf"),
//        blob.WithContentType("application/pdf"))
//    // embed url.String() in HTML or JSON response

const (
	defaultPrefix    = "/blobs/"
	queryFilename    = "filename"
	queryContentType = "content-type"
)

type ServeStore struct {
	loader        StreamLoader
	baseURL       *url.URL
	prefix        string
	metadataCodec MetadataCodec
	metadataStore MetadataStore
	codec         URLCodec
}

type ServeWorkspace struct {
	mu            sync.RWMutex
	stream        StreamWorkspace
	baseURL       *url.URL
	prefix        string
	metadataCodec MetadataCodec
	metadataStore MetadataStore
	codec         URLCodec
}

type ServeStoreOption func(*serveStoreOptions)

type serveStoreOptions struct {
	prefix        string
	metadataCodec MetadataCodec
	metadataStore MetadataStore
	codec         URLCodec
	err           error
}

type serveStoredState struct {
	Metadata Metadata `json:"metadata,omitempty"`
	Stat     Stat     `json:"stat,omitempty"`
}

type transferOperation string

const (
	transferRead  transferOperation = "read"
	transferWrite transferOperation = "write"
)

func bindMetadata(loader StreamLoader, codec MetadataCodec, store MetadataStore) (MetadataCodec, MetadataStore) {
	if codec == nil && store != nil {
		codec = StoreMetadataToCodec{Loader: loader, Store: store}
	}
	if store == nil && codec != nil {
		store = CodecMetadataToStore{Codec: codec}
	}
	return codec, store
}

func WithPrefix(prefix string) ServeStoreOption {
	return func(o *serveStoreOptions) {
		o.prefix = prefix
	}
}

func WithMetadata(provider interface{}) ServeStoreOption {
	return func(o *serveStoreOptions) {
		if provider == nil {
			o.err = fmt.Errorf("metadata provider is required")
			return
		}
		codec, hasCodec := provider.(MetadataCodec)
		store, hasStore := provider.(MetadataStore)
		if !hasCodec && !hasStore {
			o.err = fmt.Errorf("metadata provider %T implements neither blob.MetadataCodec nor blob.MetadataStore", provider)
			return
		}
		if hasCodec {
			o.metadataCodec = codec
		}
		if hasStore {
			o.metadataStore = store
		}
	}
}

func WithMetadataCodec(codec MetadataCodec) ServeStoreOption {
	return func(o *serveStoreOptions) {
		o.metadataCodec = codec
	}
}

func WithMetadataStore(store MetadataStore) ServeStoreOption {
	return func(o *serveStoreOptions) {
		o.metadataStore = store
		if o.metadataCodec == nil {
			if codec, ok := store.(MetadataCodec); ok {
				o.metadataCodec = codec
			}
		}
	}
}

func WithCodec(codec URLCodec) ServeStoreOption {
	return func(o *serveStoreOptions) {
		o.codec = codec
	}
}

func resolveServeStoreOptions(mods ...ServeStoreOption) (serveStoreOptions, error) {
	opts := serveStoreOptions{
		prefix: defaultPrefix,
		codec:  PlainCodec{},
	}
	for _, mod := range mods {
		if mod != nil {
			mod(&opts)
		}
	}
	if opts.err != nil {
		return serveStoreOptions{}, opts.err
	}
	if opts.codec == nil {
		opts.codec = PlainCodec{}
	}
	if opts.metadataCodec == nil && opts.metadataStore == nil {
		opts.metadataCodec = InlineMetadata{}
	}
	return opts, nil
}

// BuildServeStore constructs a ServeStore without registering any HTTP routes.
func BuildServeStore(loader StreamLoader, baseURL *url.URL, mods ...ServeStoreOption) (*ServeStore, error) {
	if loader == nil {
		return nil, fmt.Errorf("stream loader is required")
	}
	if baseURL == nil {
		return nil, fmt.Errorf("base URL is required")
	}
	opts, err := resolveServeStoreOptions(mods...)
	if err != nil {
		return nil, err
	}
	prefix := normalizePrefix(opts.prefix)
	metadataCodec, metadataStore := bindMetadata(loader, opts.metadataCodec, opts.metadataStore)
	store := &ServeStore{
		loader:        loader,
		baseURL:       baseURL,
		prefix:        prefix,
		metadataCodec: metadataCodec,
		metadataStore: metadataStore,
		codec:         opts.codec,
	}
	return store, nil
}

// Register publishes the store's upload and download handlers.
func (s *ServeStore) Register(register khttp.RegisterFunc) error {
	if register == nil {
		return fmt.Errorf("register function is required")
	}
	register(s.prefix, s.handleRequest)
	return nil
}

// NewServeStore is a convenience wrapper around BuildServeStore + Register.
func NewServeStore(loader StreamLoader, register khttp.RegisterFunc, baseURL *url.URL, mods ...ServeStoreOption) (*ServeStore, error) {
	store, err := BuildServeStore(loader, baseURL, mods...)
	if err != nil {
		return nil, err
	}
	if err := store.Register(register); err != nil {
		return nil, err
	}
	return store, nil
}

// BuildServeWorkspace constructs a namespace-opening ServeWorkspace without
// registering any HTTP routes.
//
// Open returns namespace-scoped blob stores whose URLs route back through the
// shared handlers registered by this workspace.
func BuildServeWorkspace(stream StreamWorkspace, baseURL *url.URL, mods ...ServeStoreOption) (*ServeWorkspace, error) {
	if stream == nil {
		return nil, fmt.Errorf("stream workspace is required")
	}
	if baseURL == nil {
		return nil, fmt.Errorf("base URL is required")
	}
	opts, err := resolveServeStoreOptions(mods...)
	if err != nil {
		return nil, err
	}
	prefix := normalizePrefix(opts.prefix)
	ws := &ServeWorkspace{
		stream:        stream,
		baseURL:       baseURL,
		prefix:        prefix,
		metadataCodec: opts.metadataCodec,
		metadataStore: opts.metadataStore,
		codec:         opts.codec,
	}
	return ws, nil
}

// Register publishes the workspace's shared upload and download handlers.
func (s *ServeWorkspace) Register(register khttp.RegisterFunc) error {
	if register == nil {
		return fmt.Errorf("register function is required")
	}
	register(s.prefix, s.handleRequest)
	return nil
}

// NewServeWorkspace is a convenience wrapper around BuildServeWorkspace + Register.
func NewServeWorkspace(stream StreamWorkspace, register khttp.RegisterFunc, baseURL *url.URL, mods ...ServeStoreOption) (*ServeWorkspace, error) {
	ws, err := BuildServeWorkspace(stream, baseURL, mods...)
	if err != nil {
		return nil, err
	}
	if err := ws.Register(register); err != nil {
		return nil, err
	}
	return ws, nil
}

func normalizePrefix(prefix string) string {
	normalized := strings.TrimSpace(prefix)
	if normalized == "" {
		normalized = defaultPrefix
	}
	if !strings.HasPrefix(normalized, "/") {
		normalized = "/" + normalized
	}
	if !strings.HasSuffix(normalized, "/") {
		normalized += "/"
	}
	return khttp.CleanPreserve(normalized)
}

func (s *ServeStore) List() ([]Descriptor, error) {
	names, err := s.loader.List()
	if err != nil {
		return nil, err
	}
	descs := make([]Descriptor, len(names))
	for idx, name := range names {
		descs[idx] = Key(name)
	}
	return descs, nil
}

func (s *ServeStore) Stat(desc Descriptor) (Stat, error) {
	if s.metadataStore == nil {
		return Stat{}, ErrMetadataUnsupported
	}
	var state serveStoredState
	if err := s.metadataStore.Read(s.loader, desc.Key(), &state); err != nil {
		return Stat{}, err
	}
	return state.Stat, nil
}

func (s *ServeStore) DownloadURL(desc Descriptor, opts ...TransferOption) (*url.URL, error) {
	return buildTransferURL(s.baseURL, s.prefix, s.codec, transferRead, desc.Key(), opts...)
}

func (s *ServeStore) UploadURL(desc Descriptor, opts ...TransferOption) (*url.URL, error) {
	return buildTransferURL(s.baseURL, s.prefix, s.codec, transferWrite, desc.Key(), opts...)
}

func (s *ServeStore) Delete(desc Descriptor) error {
	if err := s.loader.Delete(desc.Key()); err != nil {
		return err
	}
	if s.metadataStore != nil {
		if err := s.metadataStore.Delete(s.loader, desc.Key()); err != nil {
			return err
		}
	}
	return nil
}

func (s *ServeStore) Close() error {
	return s.loader.Close()
}

func (s *ServeWorkspace) Open(name string, namespace ...string) (Store, error) {
	prefix, err := scopedStorePrefix(s.prefix, name, namespace...)
	if err != nil {
		return nil, err
	}
	loader, err := s.openStream(name, namespace...)
	if err != nil {
		return nil, err
	}
	return BuildServeStore(
		loader,
		s.baseURL,
		WithPrefix(prefix),
		WithMetadataCodec(s.metadataCodec),
		WithMetadataStore(s.metadataStore),
		WithCodec(s.codec),
	)
}

func (s *ServeWorkspace) Close() error {
	s.mu.Lock()
	if s.stream == nil {
		s.mu.Unlock()
		return nil
	}
	stream := s.stream
	s.stream = nil
	s.mu.Unlock()
	return stream.Close()
}

func (s *ServeStore) handleDownloadFromKey(key string, overrides transferOptions, w http.ResponseWriter, r *http.Request) {
	reader, err := s.loader.Reader(key)
	if err != nil {
		if os.IsNotExist(err) {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	state := serveStoredState{}
	data, err := s.metadataCodec.WrapReader(key, reader, &state)
	if err != nil {
		_ = reader.Close()
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	defer data.Close()

	if overrides.Filename != "" {
		state.Metadata.Filename = overrides.Filename
	}
	if overrides.ContentType != "" {
		state.Metadata.ContentType = overrides.ContentType
	}
	if state.Metadata.ContentType != "" {
		w.Header().Set("Content-Type", state.Metadata.ContentType)
	}
	if state.Metadata.Filename != "" {
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": state.Metadata.Filename}))
	}
	if rs, ok := data.(io.ReadSeeker); ok {
		http.ServeContent(w, r, "", time.Time{}, rs)
		return
	}
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	if _, err := io.Copy(w, data); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func (s *ServeStore) handleUploadToKey(key string, queryOpts transferOptions, w http.ResponseWriter, r *http.Request) {
	writer, err := s.loader.Writer(key)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	state := &serveStoredState{Metadata: uploadMetadata(queryOpts, r)}
	wrapped, err := s.metadataCodec.WrapWriter(key, writer, state)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	size, checksum, err := copyAndHash(wrapped, r.Body)
	if err != nil {
		_ = wrapped.Close()
		_ = s.loader.Delete(key)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	state.Stat = Stat{
		Size:              size,
		LastModified:      time.Now(),
		Checksum:          checksum,
		ChecksumAlgorithm: statChecksumAlgorithm,
	}
	if err := s.metadataCodec.CommitWriter(key, wrapped, state); err != nil {
		_ = wrapped.Close()
		_ = s.loader.Delete(key)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if err := wrapped.Close(); err != nil {
		_ = s.loader.Delete(key)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.WriteHeader(http.StatusOK)
}

func (s *ServeStore) handleRequest(w http.ResponseWriter, r *http.Request) {
	op, err := transferOperationForMethod(r.Method)
	if err != nil {
		http.Error(w, err.Error(), http.StatusMethodNotAllowed)
		return
	}
	encodedKey, err := parseKey(r.URL.Path, s.prefix)
	if err != nil {
		http.Error(w, "invalid key", http.StatusBadRequest)
		return
	}
	payload, params, err := s.codec.Decode(encodedKey, r.URL.Query())
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	canonicalPath, err := decodeTransferPayload(op, payload)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	key, err := parseKey(canonicalPath, s.prefix)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	queryOpts := decodeTransferOptions(params)
	if op == transferRead {
		s.handleDownloadFromKey(key, queryOpts, w, r)
		return
	}
	s.handleUploadToKey(key, queryOpts, w, r)
}

func (s *ServeWorkspace) handleRequest(w http.ResponseWriter, r *http.Request) {
	name, namespace, _, err := parseScopedKey(r.URL.Path, s.prefix)
	if err != nil {
		http.Error(w, "invalid key", http.StatusBadRequest)
		return
	}
	prefix, err := scopedStorePrefix(s.prefix, name, namespace...)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	loader, err := s.openStream(name, namespace...)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	store, err := BuildServeStore(
		loader,
		s.baseURL,
		WithPrefix(prefix),
		WithMetadataCodec(s.metadataCodec),
		WithMetadataStore(s.metadataStore),
		WithCodec(s.codec),
	)
	if err != nil {
		_ = loader.Close()
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	defer store.Close()
	store.handleRequest(w, r)
}

func uploadMetadata(queryOpts transferOptions, r *http.Request) Metadata {
	meta := Metadata{
		Filename:    queryOpts.Filename,
		ContentType: queryOpts.ContentType,
	}
	if meta.ContentType == "" {
		meta.ContentType = r.Header.Get("Content-Type")
	}
	if meta.Filename == "" {
		if disp := r.Header.Get("Content-Disposition"); disp != "" {
			_, params, err := mime.ParseMediaType(disp)
			if err == nil {
				meta.Filename = params["filename"]
			}
		}
	}
	return meta
}

func copyAndHash(dst io.Writer, src io.Reader) (int64, string, error) {
	hash := sha256.New()
	size, err := io.Copy(io.MultiWriter(dst, hash), src)
	if err != nil {
		return 0, "", err
	}
	return size, base64.StdEncoding.EncodeToString(hash.Sum(nil)), nil
}

func transferOperationForMethod(method string) (transferOperation, error) {
	switch method {
	case http.MethodGet, http.MethodHead:
		return transferRead, nil
	case http.MethodPut, http.MethodPost:
		return transferWrite, nil
	default:
		return "", fmt.Errorf("method not allowed")
	}
}

func decodeTransferPayload(expected transferOperation, raw string) (string, error) {
	op, canonicalPath, ok := strings.Cut(raw, ":")
	if !ok || canonicalPath == "" {
		return "", fmt.Errorf("invalid transfer payload")
	}
	if transferOperation(op) != expected {
		return "", fmt.Errorf("invalid transfer operation")
	}
	return canonicalPath, nil
}

func (s *ServeWorkspace) openStream(name string, namespace ...string) (StreamLoader, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.stream == nil {
		return nil, fs.ErrClosed
	}
	return s.stream.Open(name, namespace...)
}

func scopedStorePrefix(basePrefix string, name string, namespace ...string) (string, error) {
	scope, err := scopePrefix(name, namespace...)
	if err != nil {
		return "", err
	}
	return khttp.JoinPreserve(basePrefix, scope), nil
}

func buildTransferURL(baseURL *url.URL, prefix string, codec URLCodec, op transferOperation, key string, opts ...TransferOption) (*url.URL, error) {
	canonicalPath := khttp.JoinPreserve(prefix, url.PathEscape(key))
	payload := string(op) + ":" + canonicalPath
	params := encodeTransferOptions(TransferOptions(opts).Apply())
	encoded, encodedParams, err := codec.Encode(payload, params)
	if err != nil {
		return nil, err
	}
	path := khttp.JoinPreserve(prefix, url.PathEscape(encoded))
	u := *baseURL
	u.Path = khttp.JoinPreserve(u.Path, path)
	if len(encodedParams) > 0 {
		u.RawQuery = encodedParams.Encode()
	}
	return &u, nil
}

func parseKey(path, prefix string) (string, error) {
	cleaned := khttp.CleanPreserve(path)
	if !strings.HasPrefix(cleaned, prefix) {
		return "", fmt.Errorf("path %q does not match prefix %q", cleaned, prefix)
	}
	keyEscaped := strings.TrimPrefix(cleaned, prefix)
	if keyEscaped == "" {
		return "", fmt.Errorf("empty key")
	}
	encoded, err := url.PathUnescape(keyEscaped)
	if err != nil {
		return "", err
	}
	return encoded, nil
}

func parseScopedKey(path string, prefix string) (string, []string, string, error) {
	cleaned := khttp.CleanPreserve(path)
	if !strings.HasPrefix(cleaned, prefix) {
		return "", nil, "", fmt.Errorf("path %q does not match prefix %q", cleaned, prefix)
	}
	trimmed := strings.TrimPrefix(cleaned, prefix)
	if trimmed == "" {
		return "", nil, "", fmt.Errorf("empty scoped key")
	}
	parts := strings.Split(trimmed, "/")
	if len(parts) < 2 {
		return "", nil, "", fmt.Errorf("scoped path must include name and key")
	}
	decoded := make([]string, len(parts))
	for i, part := range parts {
		if part == "" {
			return "", nil, "", fmt.Errorf("invalid empty path segment")
		}
		value, err := url.PathUnescape(part)
		if err != nil {
			return "", nil, "", err
		}
		decoded[i] = value
	}
	name := decoded[0]
	if name == "" {
		return "", nil, "", fmt.Errorf("empty scoped name")
	}
	encodedKey := decoded[len(decoded)-1]
	if encodedKey == "" {
		return "", nil, "", fmt.Errorf("empty key")
	}
	namespace := append([]string(nil), decoded[1:len(decoded)-1]...)
	return name, namespace, encodedKey, nil
}
