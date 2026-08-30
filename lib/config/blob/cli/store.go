package blobcli

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ccontavalli/enkit/lib/config"
	"github.com/ccontavalli/enkit/lib/config/blob"
	blobfactory "github.com/ccontavalli/enkit/lib/config/blob/factory"
	"github.com/ccontavalli/enkit/lib/kflags"
	"github.com/ccontavalli/enkit/lib/khttp/kclient"
	"github.com/ccontavalli/enkit/lib/khttp/krequest"
	"github.com/ccontavalli/enkit/lib/srand"
)

type storedMetadata struct {
	Metadata                 blob.Metadata `json:"metadata,omitempty"`
	Stat                     blob.Stat     `json:"stat,omitempty"`
	MetadataAvailable        bool          `json:"-"`
	LastModifiedTransferable bool          `json:"-"`
}

const unknownPayloadSize int64 = -1

type objectStore interface {
	List(context.Context, func(blob.Descriptor) error) error
	OpenReader(context.Context, blob.Descriptor) (io.ReadCloser, storedMetadata, error)
	Put(context.Context, blob.Descriptor, io.Reader, blob.Metadata, time.Time, int64) (int64, error)
	Inspect(context.Context, blob.Descriptor) (blob.Stat, blob.Metadata, bool, error)
	Delete(context.Context, blob.Descriptor) error
	Close() error
}

type StoreFlags struct {
	Flags     *blobfactory.Flags
	App       string
	Namespace []string
	Prefix    string
}

func defaultStoreFlags() *StoreFlags {
	flags := blobfactory.DefaultFlags()
	client := flags.ServeClient.Client.HTTP
	client.TLSHandshakeTimeout = 15 * time.Second
	client.ResponseHeaderTimeout = 30 * time.Second
	client.MaxIdleConns = 32
	return &StoreFlags{Flags: flags}
}

func (f *StoreFlags) register(set kflags.FlagSet, prefix string) {
	f.Prefix = prefix
	f.Flags.Register(set, prefix)
	set.StringVar(&f.App, prefix+"app", f.App, "Blob store application name")
	set.StringArrayVar(&f.Namespace, prefix+"namespace", f.Namespace, "Blob store namespace component (repeatable)")
}

func (f *StoreFlags) open(ctx context.Context, client *http.Client) (objectStore, error) {
	if f.App == "" {
		return nil, kflags.NewUsageErrorf("must specify --%sapp", f.Prefix)
	}
	if err := validateBlobScope(f.App, f.Namespace); err != nil {
		return nil, err
	}

	codec, err := blobfactory.KeyCodecByName(f.Flags.KeyCodec)
	if err != nil {
		return nil, err
	}

	switch f.Flags.Backend {
	case "", blobfactory.BackendSelfServe:
		workspace, err := blobfactory.NewSelfServeObjectWorkspace(
			srand.Default,
			blobfactory.FromSelfServeFlags(f.Flags.SelfServe),
			blobfactory.WithSelfServeKeyCodec(codec),
		)
		if err != nil {
			return nil, err
		}
		layout, err := workspace.Open(f.App, f.Namespace...)
		if err != nil {
			return nil, errors.Join(err, workspace.Close())
		}
		return &directObjectStore{layout: layout, workspace: workspace}, nil
	case blobfactory.BackendS3, blobfactory.BackendServeClient:
		var workspace blob.Workspace
		operationClient := client
		var requestOptions krequest.Modifiers
		if f.Flags.Backend == blobfactory.BackendS3 {
			workspace, err = blobfactory.NewRemoteWorkspace(
				srand.Default,
				f.Flags.Backend,
				blobfactory.FromRemoteFlags(f.Flags.Remote),
				blobfactory.WithRemoteKeyCodec(codec),
			)
		} else {
			requestOptions, err = krequest.FromFlags(f.Flags.ServeClient.Request)
			if err != nil {
				return nil, err
			}
			operationClient, err = kclient.New(kclient.FromFlags(f.Flags.ServeClient.Client))
			if err != nil {
				return nil, err
			}
			workspace, err = blobfactory.NewServeClientWorkspace(
				srand.Default,
				blobfactory.FromServeClientFlags(f.Flags.ServeClient),
				blobfactory.WithServeClientHTTPClient(operationClient),
			)
		}
		if err != nil {
			return nil, err
		}
		store, err := workspace.Open(f.App, f.Namespace...)
		if err != nil {
			return nil, errors.Join(err, workspace.Close())
		}
		return &remoteObjectStore{
			store:     store,
			workspace: workspace,
			client:    operationClient,
			request:   requestOptions,
		}, nil
	default:
		return nil, fmt.Errorf("unknown blob backend: %s", f.Flags.Backend)
	}
}

func validateBlobScope(app string, namespace []string) error {
	if err := config.ValidateScope(app, namespace...); err != nil {
		return err
	}
	for i, component := range append([]string{app}, namespace...) {
		if component == "." || component == ".." ||
			filepath.IsAbs(component) ||
			strings.ContainsAny(component, "/\\\x00") {
			return fmt.Errorf("invalid blob scope component %d: %q", i, component)
		}
	}
	return nil
}

type directObjectStore struct {
	layout    blob.ObjectLayout
	workspace blob.ObjectWorkspace
}

func (s *directObjectStore) List(ctx context.Context, callback func(blob.Descriptor) error) error {
	_, err := s.layout.List(blob.WithKey(func(desc blob.Descriptor, _ []byte) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		return callback(desc)
	}))
	return err
}

type objectReaderCloser struct {
	io.Reader
	close func() error
}

func (r *objectReaderCloser) Close() error { return r.close() }

func (s *directObjectStore) OpenReader(_ context.Context, desc blob.Descriptor) (io.ReadCloser, storedMetadata, error) {
	reader, err := s.layout.Reader(desc.Key())
	if err != nil {
		return nil, storedMetadata{}, err
	}
	payload := reader.Payload()
	metadata := storedMetadata{Stat: blob.Stat{Size: unknownPayloadSize}}
	if err := reader.Metadata(&metadata); err != nil {
		if !errors.Is(err, blob.ErrMetadataUnsupported) {
			return nil, storedMetadata{}, errors.Join(err, reader.Close())
		}
	} else {
		metadata.MetadataAvailable = true
		metadata.LastModifiedTransferable = true
	}
	if metadata.Stat.Size < 0 {
		if statter, ok := payload.(interface{ Stat() (os.FileInfo, error) }); ok {
			if info, statErr := statter.Stat(); statErr == nil && info.Mode().IsRegular() {
				metadata.Stat.Size = info.Size()
			}
		}
	}
	return &objectReaderCloser{Reader: payload, close: reader.Close}, metadata, nil
}

func (s *directObjectStore) Put(
	ctx context.Context,
	desc blob.Descriptor,
	source io.Reader,
	metadata blob.Metadata,
	modified time.Time,
	expectedSize int64,
) (int64, error) {
	writer, err := s.layout.Writer(desc.Key())
	if err != nil {
		return 0, err
	}
	abort := func(err error) (int64, error) {
		return 0, errors.Join(err, writer.Abort())
	}
	hash := sha256.New()
	size, err := copyContext(ctx, io.MultiWriter(writer.Payload(), hash), source)
	if err != nil {
		return abort(err)
	}
	if expectedSize >= 0 && size != expectedSize {
		return abort(fmt.Errorf("payload size mismatch: wrote %d bytes, expected %d", size, expectedSize))
	}
	metadata = selfServeMetadata(metadata)
	state := storedMetadata{
		Metadata: metadata,
		Stat: blob.Stat{
			Size:              size,
			LastModified:      modified.UTC(),
			Checksum:          base64.StdEncoding.EncodeToString(hash.Sum(nil)),
			ChecksumAlgorithm: "sha256",
		},
	}
	if err := writer.Metadata(&state); err != nil && !errors.Is(err, blob.ErrMetadataUnsupported) {
		return abort(err)
	}
	if err := writer.Commit(); err != nil {
		return 0, err
	}
	return size, nil
}

var selfServeMetadataHeaders = map[string]bool{
	"Cache-Control":       true,
	"Content-Disposition": true,
	"Content-Encoding":    true,
	"Content-Language":    true,
	"Content-Type":        true,
	"Expires":             true,
}

func selfServeMetadata(metadata blob.Metadata) blob.Metadata {
	filtered := blob.Metadata{
		Headers: http.Header{},
	}
	for name, values := range metadata.Headers {
		canonical := http.CanonicalHeaderKey(name)
		if selfServeMetadataHeaders[canonical] {
			filtered.Headers[canonical] = values
		}
	}
	return filtered
}

func (s *directObjectStore) Inspect(_ context.Context, desc blob.Descriptor) (
	stat blob.Stat,
	metadata blob.Metadata,
	available bool,
	retErr error,
) {
	stat, err := s.layout.Stat(desc.Key())
	if err != nil {
		return blob.Stat{}, blob.Metadata{}, false, err
	}
	reader, err := s.layout.Reader(desc.Key())
	if err != nil {
		return blob.Stat{}, blob.Metadata{}, false, err
	}
	defer closeInto(&retErr, reader.Close)
	var state storedMetadata
	if err := reader.Metadata(&state); err != nil {
		if errors.Is(err, blob.ErrMetadataUnsupported) {
			return stat, blob.Metadata{}, false, nil
		}
		return blob.Stat{}, blob.Metadata{}, false, err
	}
	return stat, state.Metadata, true, nil
}

func (s *directObjectStore) Delete(_ context.Context, desc blob.Descriptor) error {
	return s.layout.Delete(desc.Key())
}

func (s *directObjectStore) Close() error {
	return errors.Join(s.layout.Close(), s.workspace.Close())
}

type remoteObjectStore struct {
	store     blob.Store
	workspace blob.Workspace
	client    *http.Client
	request   krequest.Modifiers
}

func (s *remoteObjectStore) List(ctx context.Context, callback func(blob.Descriptor) error) error {
	_, err := s.store.List(blob.WithKey(func(desc blob.Descriptor, _ []byte) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		return callback(desc)
	}))
	return err
}

func (s *remoteObjectStore) OpenReader(ctx context.Context, desc blob.Descriptor) (io.ReadCloser, storedMetadata, error) {
	download, err := s.store.DownloadURL(desc)
	if err != nil {
		return nil, storedMetadata{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, download.String(), nil)
	if err != nil {
		return nil, storedMetadata{}, err
	}
	req.Header.Set("Accept-Encoding", "identity")
	if err := s.request.Apply(req); err != nil {
		return nil, storedMetadata{}, err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, storedMetadata{}, err
	}
	if err := requireHTTPStatus(resp, http.StatusOK); err != nil {
		return nil, storedMetadata{}, err
	}
	state := storedMetadata{
		Metadata: blob.Metadata{
			Headers: http.Header{},
		},
		Stat: blob.Stat{
			Size: resp.ContentLength,
		},
		MetadataAvailable: true,
	}
	for _, name := range []string{
		"Cache-Control",
		"Content-Disposition",
		"Content-Encoding",
		"Content-Language",
		"Content-Type",
		"Expires",
	} {
		if values := resp.Header.Values(name); len(values) > 0 {
			state.Metadata.Headers[name] = values
		}
	}
	for name, values := range resp.Header {
		if strings.HasPrefix(strings.ToLower(name), "x-amz-meta-") {
			state.Metadata.Headers[http.CanonicalHeaderKey(name)] = values
		}
	}
	if modified, err := http.ParseTime(resp.Header.Get("Last-Modified")); err == nil {
		state.Stat.LastModified = modified.UTC()
	}
	return resp.Body, state, nil
}

func (s *remoteObjectStore) Put(
	ctx context.Context,
	desc blob.Descriptor,
	source io.Reader,
	metadata blob.Metadata,
	_ time.Time,
	expectedSize int64,
) (int64, error) {
	if expectedSize < 0 {
		return 0, fmt.Errorf("remote upload requires a known payload size")
	}
	options := []blob.UploadModifier{}
	for name, values := range metadata.Headers {
		options = append(options, blob.WithUploadHeader(name, values...))
	}
	upload, uploadHeaders, err := s.store.UploadURL(desc, options...)
	if err != nil {
		return 0, err
	}
	exact := &exactSizeReader{source: source, expected: expectedSize, remaining: expectedSize}
	var body io.ReadCloser
	if expectedSize == 0 {
		var probe [1]byte
		if _, err := exact.Read(probe[:]); !errors.Is(err, io.EOF) {
			return 0, err
		}
		body = http.NoBody
	} else {
		body = io.NopCloser(exact)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, upload.String(), body)
	if err != nil {
		return 0, errors.Join(err, body.Close())
	}
	req.ContentLength = expectedSize
	req.Header = uploadHeaders
	if err := s.request.Apply(req); err != nil {
		return 0, errors.Join(err, body.Close())
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return 0, err
	}
	if err := requireHTTPStatus(resp, http.StatusOK, http.StatusCreated, http.StatusNoContent); err != nil {
		return 0, err
	}
	if err := resp.Body.Close(); err != nil {
		return 0, err
	}
	return expectedSize, nil
}

type exactSizeReader struct {
	source    io.Reader
	expected  int64
	remaining int64
	validate  func() error
	validated bool
}

func (r *exactSizeReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if r.validated {
		return 0, io.EOF
	}
	if r.remaining == 0 {
		if err := r.validateEnd(); err != nil {
			return 0, err
		}
		return 0, io.EOF
	}
	if int64(len(p)) > r.remaining {
		p = p[:r.remaining]
	}
	n, err := r.source.Read(p)
	r.remaining -= int64(n)
	if err != nil && !errors.Is(err, io.EOF) {
		if r.remaining == 0 {
			return 0, err
		}
		return n, err
	}
	if r.remaining == 0 {
		if endErr := r.validateEnd(); endErr != nil {
			return 0, endErr
		}
		return n, nil
	}
	if errors.Is(err, io.EOF) {
		return n, fmt.Errorf(
			"payload size mismatch: read %d bytes, expected %d: %w",
			r.expected-r.remaining,
			r.expected,
			io.ErrUnexpectedEOF,
		)
	}
	return n, err
}

func (r *exactSizeReader) validateEnd() error {
	var extra [1]byte
	for emptyReads := 0; ; emptyReads++ {
		n, err := r.source.Read(extra[:])
		if n > 0 {
			return fmt.Errorf("payload exceeds expected size of %d bytes", r.expected)
		}
		if errors.Is(err, io.EOF) {
			if r.validate != nil {
				if err := r.validate(); err != nil {
					return err
				}
			}
			r.validated = true
			return nil
		}
		if err != nil {
			return err
		}
		if emptyReads >= 99 {
			return io.ErrNoProgress
		}
	}
}

func withStore(
	ctx context.Context,
	flags *StoreFlags,
	client *http.Client,
	run func(objectStore) error,
) (retErr error) {
	store, err := flags.open(ctx, client)
	if err != nil {
		return err
	}
	defer closeInto(&retErr, store.Close)
	return run(store)
}

func (s *remoteObjectStore) Inspect(_ context.Context, desc blob.Descriptor) (blob.Stat, blob.Metadata, bool, error) {
	stat, err := s.store.Stat(desc)
	if err == nil || errors.Is(err, os.ErrNotExist) {
		return stat, blob.Metadata{}, false, err
	}
	var apiErr interface{ ErrorCode() string }
	if !errors.As(err, &apiErr) {
		return stat, blob.Metadata{}, false, err
	}
	switch strings.ToLower(strings.TrimSpace(apiErr.ErrorCode())) {
	case "notfound", "nosuchkey":
		err = errors.Join(os.ErrNotExist, err)
	default:
	}
	return stat, blob.Metadata{}, false, err
}

func (s *remoteObjectStore) Delete(_ context.Context, desc blob.Descriptor) error {
	return s.store.Delete(desc)
}

func (s *remoteObjectStore) Close() error {
	return errors.Join(s.store.Close(), s.workspace.Close())
}

func requireHTTPStatus(resp *http.Response, accepted ...int) error {
	if resp == nil {
		return fmt.Errorf("missing HTTP response")
	}
	ok := false
	for _, status := range accepted {
		if resp.StatusCode == status {
			ok = true
			break
		}
	}
	if ok {
		return nil
	}
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, 4096))
	closeErr := resp.Body.Close()
	message := strings.TrimSpace(string(body))
	if message == "" {
		message = http.StatusText(resp.StatusCode)
	}
	if resp.StatusCode == http.StatusNotFound {
		return errors.Join(
			fmt.Errorf("%w: remote object: %s", os.ErrNotExist, message),
			readErr,
			closeErr,
		)
	}
	return errors.Join(
		fmt.Errorf("remote object request failed with HTTP %d: %s", resp.StatusCode, message),
		readErr,
		closeErr,
	)
}
