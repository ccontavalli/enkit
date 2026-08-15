package blob

import (
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/ccontavalli/enkit/lib/config"
	"github.com/ccontavalli/enkit/lib/khttp"
)

// ServeStore publishes upload/download URLs and serves blob content.
//
// Recommended usage:
// - Use a URL codec that encrypts or signs keys and parameters to prevent
//   tampering (for example TokenCodec).
// - Use separate encoders for keys and parameters so each can be rotated
//   independently.
// - If you need deterministic URLs for caching, request deterministic
//   encryption. This uses AES-SIV and reveals repeated plaintexts.
//
// Example: serve blob URLs with header metadata.
//
//    mux := http.NewServeMux()
//    baseURL, _ := url.Parse("https://example.com")
//    layout, _ := blob.NewHeaderLayout(loader, nil)
//    store, _ := blob.NewServeStore(layout, mux.HandleFunc, baseURL,
//        blob.WithPrefix("/blobs/"))
//
//    // In a handler:
//    url, _ := store.DownloadURL(blob.Key("report.pdf"),
//        blob.WithDownloadFilename("report.pdf"),
//        blob.WithDownloadContentType("application/pdf"))
//    // embed url.String() in HTML or JSON response

const (
	// DefaultServePrefix is the default HTTP path prefix for served blob URLs.
	DefaultServePrefix = "/blobs/"

	queryHeaderPrefix = "header."
)

type ServeStore struct {
	layout  ObjectLayout
	baseURL *url.URL
	prefix  string
	codec   URLCodec
}

type ServeWorkspace struct {
	mu        sync.RWMutex
	workspace ObjectWorkspace
	baseURL   *url.URL
	prefix    string
	codec     URLCodec
}

type ServeStoreOption func(*serveStoreOptions)

type serveStoreOptions struct {
	prefix string
	codec  URLCodec
	err    error
}

type serveObjectMetadata struct {
	Metadata Metadata `json:"metadata,omitempty"`
	Stat     Stat     `json:"stat,omitempty"`
}

type transferOperation string

const (
	transferRead  transferOperation = "read"
	transferWrite transferOperation = "write"
)

func WithPrefix(prefix string) ServeStoreOption {
	return func(o *serveStoreOptions) {
		o.prefix = prefix
	}
}

func WithCodec(codec URLCodec) ServeStoreOption {
	return func(o *serveStoreOptions) {
		o.codec = codec
	}
}

func resolveServeStoreOptions(mods ...ServeStoreOption) (serveStoreOptions, error) {
	opts := serveStoreOptions{
		prefix: DefaultServePrefix,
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
	return opts, nil
}

// BuildServeStore constructs a ServeStore without registering any HTTP routes.
func BuildServeStore(layout ObjectLayout, baseURL *url.URL, mods ...ServeStoreOption) (*ServeStore, error) {
	if layout == nil {
		return nil, fmt.Errorf("object layout is required")
	}
	if baseURL == nil {
		return nil, fmt.Errorf("base URL is required")
	}
	opts, err := resolveServeStoreOptions(mods...)
	if err != nil {
		return nil, err
	}
	prefix := normalizePrefix(opts.prefix)
	store := &ServeStore{
		layout:  layout,
		baseURL: baseURL,
		prefix:  prefix,
		codec:   opts.codec,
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
func NewServeStore(layout ObjectLayout, register khttp.RegisterFunc, baseURL *url.URL, mods ...ServeStoreOption) (*ServeStore, error) {
	store, err := BuildServeStore(layout, baseURL, mods...)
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
// This is the lower-level serving constructor. Use it when the caller already
// has a complete ObjectWorkspace, such as a custom layout stack or an
// ObjectWorkspace built with NewHeaderLayoutWorkspace, NewSidecarLayoutWorkspace,
// or NewStreamLayoutWorkspace. For ordinary application-managed storage backed
// by payload and metadata workspaces, prefer NewLayoutServeWorkspace.
//
// Open returns namespace-scoped blob stores whose URLs route back through the
// shared handlers registered by this workspace.
func BuildServeWorkspace(workspace ObjectWorkspace, baseURL *url.URL, mods ...ServeStoreOption) (*ServeWorkspace, error) {
	if workspace == nil {
		return nil, fmt.Errorf("object workspace is required")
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
		workspace: workspace,
		baseURL:   baseURL,
		prefix:    prefix,
		codec:     opts.codec,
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

// NewServeWorkspace is a convenience wrapper around BuildServeWorkspace +
// Register.
//
// Use NewServeWorkspace when you already have a complete ObjectWorkspace and
// only need to expose it through upload/download HTTP handlers. If you have a
// payload StreamWorkspace and want the library to choose and assemble the
// standard header, sidecar, or stream object workspace, use
// NewLayoutServeWorkspace instead.
func NewServeWorkspace(workspace ObjectWorkspace, register khttp.RegisterFunc, baseURL *url.URL, mods ...ServeStoreOption) (*ServeWorkspace, error) {
	ws, err := BuildServeWorkspace(workspace, baseURL, mods...)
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
		normalized = DefaultServePrefix
	}
	if !strings.HasPrefix(normalized, "/") {
		normalized = "/" + normalized
	}
	if !strings.HasSuffix(normalized, "/") {
		normalized += "/"
	}
	return khttp.CleanPreserve(normalized)
}

func (s *ServeStore) List(mods ...ListModifier) ([]Descriptor, error) {
	opts := &ListOptions{}
	if err := ListModifiers(mods).Apply(opts); err != nil {
		return nil, err
	}
	layoutMods := []ListModifier{}
	if opts.Key != nil {
		layoutMods = append(layoutMods, WithKey(func(desc Descriptor, _ []byte) error {
			return opts.Key(desc, nil)
		}))
	}
	names, err := s.layout.List(layoutMods...)
	if err != nil {
		return nil, err
	}
	descs := make([]Descriptor, len(names))
	for idx, name := range names {
		descs[idx] = Key(name)
	}
	return opts.Finalize(descs)
}

func (s *ServeStore) Stat(desc Descriptor) (Stat, error) {
	return s.layout.Stat(desc.Key())
}

func (s *ServeStore) DownloadURL(desc Descriptor, mods ...DownloadModifier) (*url.URL, error) {
	opts := &DownloadOptions{Headers: http.Header{}}
	if err := DownloadModifiers(mods).Apply(opts); err != nil {
		return nil, err
	}
	if err := checkSupportedServeHeaders("download", opts.Headers, serveDownloadHeaders); err != nil {
		return nil, err
	}
	return buildTransferURL(s.baseURL, s.prefix, s.codec, transferRead, desc.Key(), opts.Headers)
}

func (s *ServeStore) UploadURL(desc Descriptor, mods ...UploadModifier) (*url.URL, http.Header, error) {
	opts := &UploadOptions{Headers: http.Header{}}
	if err := UploadModifiers(mods).Apply(opts); err != nil {
		return nil, nil, err
	}
	if err := checkSupportedServeHeaders("upload", opts.Headers, serveUploadHeaders); err != nil {
		return nil, nil, err
	}
	u, err := buildTransferURL(s.baseURL, s.prefix, s.codec, transferWrite, desc.Key(), opts.Headers)
	if err != nil {
		return nil, nil, err
	}
	return u, opts.Headers.Clone(), nil
}

func (s *ServeStore) Delete(desc Descriptor) error {
	return s.layout.Delete(desc.Key())
}

func (s *ServeStore) Close() error {
	return s.layout.Close()
}

func (s *ServeWorkspace) Open(name string, namespace ...string) (Store, error) {
	prefix, err := scopedStorePrefix(s.prefix, name, namespace...)
	if err != nil {
		return nil, err
	}
	layout, err := s.openLayout(name, namespace...)
	if err != nil {
		return nil, err
	}
	return BuildServeStore(
		layout,
		s.baseURL,
		WithPrefix(prefix),
		WithCodec(s.codec),
	)
}

func (s *ServeWorkspace) Close() error {
	s.mu.Lock()
	if s.workspace == nil {
		s.mu.Unlock()
		return nil
	}
	workspace := s.workspace
	s.workspace = nil
	s.mu.Unlock()
	return workspace.Close()
}

func (s *ServeStore) handleDownloadFromKey(key string, overrides http.Header, w http.ResponseWriter, r *http.Request) {
	reader, err := s.layout.Reader(key)
	if err != nil {
		if os.IsNotExist(err) {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	defer reader.Close()

	state := serveObjectMetadata{}
	if err := reader.Metadata(&state); err != nil && !missingObjectMetadata(err) {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	data := reader.Payload()

	headers := state.Metadata.Headers.Clone()
	if headers == nil {
		headers = http.Header{}
	}
	if err := checkSupportedServeHeaders("stored metadata", headers, serveUploadHeaders); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	for name, values := range overrides {
		headers[name] = append([]string(nil), values...)
	}
	for name, values := range headers {
		w.Header()[name] = append([]string(nil), values...)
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

func (s *ServeStore) handleUploadToKey(
	key string,
	metadataHeaders http.Header,
	w http.ResponseWriter,
	r *http.Request,
) {
	writer, err := s.layout.Writer(key)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	abortPending := true
	defer func() {
		if abortPending {
			_ = writer.Abort()
		}
	}()

	payload := writer.Payload()

	size, checksum, err := copyAndHash(payload, r.Body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	state := &serveObjectMetadata{Metadata: uploadMetadata(metadataHeaders, r)}
	state.Stat = Stat{
		Size:              size,
		LastModified:      time.Now(),
		Checksum:          checksum,
		ChecksumAlgorithm: statChecksumAlgorithm,
	}
	if err := writer.Metadata(state); err != nil && !errors.Is(err, ErrMetadataUnsupported) {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	abortPending = false
	if err := writer.Commit(); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.WriteHeader(http.StatusOK)
}

func missingObjectMetadata(err error) bool {
	return errors.Is(err, ErrMetadataUnsupported) || os.IsNotExist(err)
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
	headers := decodeTransferHeaders(params)
	if op == transferRead {
		if err := checkSupportedServeHeaders("download", headers, serveDownloadHeaders); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		s.handleDownloadFromKey(key, headers, w, r)
		return
	}
	if err := checkSupportedServeHeaders("upload", headers, serveUploadHeaders); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.handleUploadToKey(key, headers, w, r)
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
	layout, err := s.openLayout(name, namespace...)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	store, err := BuildServeStore(
		layout,
		s.baseURL,
		WithPrefix(prefix),
		WithCodec(s.codec),
	)
	if err != nil {
		_ = layout.Close()
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	defer store.Close()
	store.handleRequest(w, r)
}

func uploadMetadata(expected http.Header, r *http.Request) Metadata {
	headers := expected.Clone()
	if headers == nil {
		headers = http.Header{}
	}
	if headers.Get("Content-Type") == "" {
		if contentType := r.Header.Get("Content-Type"); contentType != "" {
			headers.Set("Content-Type", contentType)
		}
	}
	if headers.Get("Content-Disposition") == "" {
		if disposition := r.Header.Get("Content-Disposition"); disposition != "" {
			headers.Set("Content-Disposition", disposition)
		}
	}

	return Metadata{Headers: headers}
}

var serveUploadHeaders = map[string]bool{
	"Cache-Control":       true,
	"Content-Disposition": true,
	"Content-Encoding":    true,
	"Content-Language":    true,
	"Content-Type":        true,
	"Expires":             true,
}

var serveDownloadHeaders = map[string]bool{
	"Cache-Control":       true,
	"Content-Disposition": true,
	"Content-Encoding":    true,
	"Content-Language":    true,
	"Content-Type":        true,
	"Expires":             true,
	"X-Robots-Tag":        true,
}

func checkSupportedServeHeaders(operation string, headers http.Header, supported map[string]bool) error {
	for name := range headers {
		canonical := http.CanonicalHeaderKey(name)
		if !supported[canonical] {
			return fmt.Errorf("served %s does not support header %q", operation, name)
		}
	}
	return nil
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

func (s *ServeWorkspace) openLayout(name string, namespace ...string) (ObjectLayout, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.workspace == nil {
		return nil, fs.ErrClosed
	}
	return s.workspace.Open(name, namespace...)
}

func scopedStorePrefix(basePrefix string, name string, namespace ...string) (string, error) {
	if err := config.ValidateScope(name, namespace...); err != nil {
		return "", err
	}
	parts := []string{url.PathEscape(name)}
	for _, component := range namespace {
		parts = append(parts, url.PathEscape(component))
	}
	scope := strings.Join(parts, "/") + "/"
	return khttp.JoinPreserve(basePrefix, scope), nil
}

func buildTransferURL(baseURL *url.URL, prefix string, codec URLCodec, op transferOperation, key string, headers http.Header) (*url.URL, error) {
	canonicalPath := khttp.JoinPreserve(prefix, url.PathEscape(key))
	payload := string(op) + ":" + canonicalPath
	params := encodeTransferHeaders(headers)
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
