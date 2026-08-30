package blob

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"

	"github.com/ccontavalli/enkit/lib/khttp/kclient"
	"github.com/ccontavalli/enkit/lib/khttp/krequest"
)

const maxServeClientErrorBody = 64 << 10

// ServeClientWorkspace opens remote clients for ServeWorkspace endpoints.
// GET and PUT transfer payloads, HEAD returns stored Stat metadata, and DELETE
// removes an object. List uses a store-scoped GET returning
// application/x-ndjson. Keys are unpadded base64url so every Go string can
// round-trip. Key records have the form {"key_base64":"..."}; the stream
// finishes with {"end":true}, and a backend failure is an {"error":"..."}
// record. The terminal record distinguishes completion from truncation. List,
// Stat, and Delete can use a separate base URL and path prefix from upload and
// download.
type ServeClientWorkspace struct {
	mu                    sync.RWMutex
	uploadDownloadBaseURL *url.URL
	statListDeleteBaseURL *url.URL
	uploadDownloadPrefix  string
	statListDeletePrefix  string
	codec                 URLCodec
	httpClient            *http.Client
	requestOptions        krequest.Modifiers
}

// ServeClientStore accesses one remotely served blob scope.
type ServeClientStore struct {
	uploadDownloadBaseURL *url.URL
	statListDeleteBaseURL *url.URL
	uploadDownloadPrefix  string
	statListDeletePrefix  string
	codec                 URLCodec
	httpClient            *http.Client
	requestOptions        krequest.Modifiers
}

// NewServeClientWorkspace creates a client for a remotely served blob workspace.
func NewServeClientWorkspace(baseURL *url.URL, mods ...ServeOption) (*ServeClientWorkspace, error) {
	if baseURL == nil {
		return nil, fmt.Errorf("base URL is required")
	}
	opts, err := resolveServeOptions(mods...)
	if err != nil {
		return nil, err
	}
	statListDeleteEndpoint := baseURL
	if opts.statListDeleteBaseURL != nil {
		statListDeleteEndpoint = opts.statListDeleteBaseURL
	}
	uploadDownloadPrefix := normalizePrefix(opts.prefix)
	statListDeletePrefix := uploadDownloadPrefix
	if configured := resolveStatListDeletePrefix(uploadDownloadPrefix, opts.statListDeletePrefix); configured != nil {
		statListDeletePrefix = *configured
	}
	client := opts.httpClient
	if client == nil {
		client, err = kclient.New(opts.httpClientOptions...)
		if err != nil {
			return nil, err
		}
	}
	return &ServeClientWorkspace{
		uploadDownloadBaseURL: baseURL,
		statListDeleteBaseURL: statListDeleteEndpoint,
		uploadDownloadPrefix:  uploadDownloadPrefix,
		statListDeletePrefix:  statListDeletePrefix,
		codec:                 opts.codec,
		httpClient:            client,
		requestOptions:        opts.requestOptions,
	}, nil
}

// Open returns a remote client scoped by application and namespace.
func (w *ServeClientWorkspace) Open(name string, namespace ...string) (Store, error) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	if w.uploadDownloadBaseURL == nil {
		return nil, fs.ErrClosed
	}
	uploadDownloadPrefix, err := scopedStorePrefix(w.uploadDownloadPrefix, name, namespace...)
	if err != nil {
		return nil, err
	}
	statListDeletePrefix, err := scopedStorePrefix(w.statListDeletePrefix, name, namespace...)
	if err != nil {
		return nil, err
	}
	return &ServeClientStore{
		uploadDownloadBaseURL: w.uploadDownloadBaseURL,
		statListDeleteBaseURL: w.statListDeleteBaseURL,
		uploadDownloadPrefix:  uploadDownloadPrefix,
		statListDeletePrefix:  statListDeletePrefix,
		codec:                 w.codec,
		httpClient:            w.httpClient,
		requestOptions:        w.requestOptions,
	}, nil
}

// Close prevents the workspace from opening additional stores.
func (w *ServeClientWorkspace) Close() error {
	w.mu.Lock()
	w.uploadDownloadBaseURL = nil
	w.statListDeleteBaseURL = nil
	w.mu.Unlock()
	return nil
}

func (s *ServeClientStore) request(method string, target *url.URL, body io.Reader, headers http.Header) (*http.Response, error) {
	req, err := http.NewRequest(method, target.String(), body)
	if err != nil {
		return nil, err
	}
	if headers != nil {
		req.Header = headers
	}
	if err := s.requestOptions.Apply(req); err != nil {
		return nil, err
	}
	return s.httpClient.Do(req)
}

func serveClientResponseError(resp *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxServeClientErrorBody))
	detail := strings.TrimSpace(string(body))
	if detail == "" {
		detail = resp.Status
	}
	switch resp.StatusCode {
	case http.StatusNotFound:
		return fmt.Errorf("%s: %w", detail, os.ErrNotExist)
	case http.StatusNotImplemented:
		return fmt.Errorf("%s: %w", detail, ErrMetadataUnsupported)
	default:
		return fmt.Errorf("served blob request failed (%s): %s", resp.Status, detail)
	}
}

func (s *ServeClientStore) List(mods ...ListModifier) ([]Descriptor, error) {
	opts := &ListOptions{}
	if err := ListModifiers(mods).Apply(opts); err != nil {
		return nil, err
	}
	target, err := buildCollectionURL(s.statListDeleteBaseURL, s.statListDeletePrefix, s.codec, transferList)
	if err != nil {
		return nil, err
	}
	resp, err := s.request(http.MethodGet, target, nil, http.Header{"Accept": {"application/x-ndjson"}})
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, serveClientResponseError(resp)
	}

	decoder := json.NewDecoder(resp.Body)
	var descs []Descriptor
	complete := false
	for {
		var item serveListRecord
		err := decoder.Decode(&item)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		if item.Error != "" {
			return nil, fmt.Errorf("served blob list failed: %s", item.Error)
		}
		if item.End {
			complete = true
			break
		}
		if item.Key == "" {
			return nil, fmt.Errorf("served blob list returned an invalid record")
		}
		key, err := base64.RawURLEncoding.DecodeString(item.Key)
		if err != nil {
			return nil, fmt.Errorf("invalid served blob key: %w", err)
		}
		desc := Key(string(key))
		if opts.Key != nil {
			if err := opts.Key(desc, nil); err != nil {
				return nil, err
			}
		} else {
			descs = append(descs, desc)
		}
	}
	if !complete {
		return nil, io.ErrUnexpectedEOF
	}
	return opts.Finalize(descs)
}

func parseRepresentationDigest(value string) (checksum, algorithm string, err error) {
	if strings.TrimSpace(value) == "" {
		return "", "", nil
	}
	for _, entry := range strings.Split(value, ",") {
		name, encoded, ok := strings.Cut(strings.TrimSpace(entry), "=")
		name = strings.TrimSpace(name)
		encoded = strings.TrimSpace(encoded)
		if !ok || name == "" || len(encoded) <= 2 || encoded[0] != ':' || encoded[len(encoded)-1] != ':' {
			return "", "", fmt.Errorf("invalid Repr-Digest")
		}
		value := encoded[1 : len(encoded)-1]
		if _, err := base64.StdEncoding.DecodeString(value); err != nil {
			return "", "", fmt.Errorf("invalid Repr-Digest: %w", err)
		}
		return value, strings.ReplaceAll(name, "-", ""), nil
	}
	return "", "", nil
}

func (s *ServeClientStore) Stat(desc Descriptor) (Stat, error) {
	target, err := buildTransferURL(s.statListDeleteBaseURL, s.statListDeletePrefix, s.codec, transferStat, desc.Key(), nil)
	if err != nil {
		return Stat{}, err
	}
	resp, err := s.request(http.MethodHead, target, nil, nil)
	if err != nil {
		return Stat{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Stat{}, serveClientResponseError(resp)
	}
	checksum, algorithm, err := parseRepresentationDigest(resp.Header.Get("Repr-Digest"))
	if err != nil {
		return Stat{}, err
	}
	size := resp.ContentLength
	if size < 0 {
		size, err = strconv.ParseInt(resp.Header.Get("Content-Length"), 10, 64)
		if err != nil {
			return Stat{}, fmt.Errorf("invalid Content-Length: %w", err)
		}
	}
	stat := Stat{Size: size, Checksum: checksum, ChecksumAlgorithm: algorithm}
	if modified := resp.Header.Get("Last-Modified"); modified != "" {
		stat.LastModified, err = http.ParseTime(modified)
		if err != nil {
			return Stat{}, fmt.Errorf("invalid Last-Modified: %w", err)
		}
	}
	return stat, nil
}

func (s *ServeClientStore) DownloadURL(desc Descriptor, mods ...DownloadModifier) (*url.URL, error) {
	opts := &DownloadOptions{Headers: http.Header{}}
	if err := DownloadModifiers(mods).Apply(opts); err != nil {
		return nil, err
	}
	if err := checkSupportedServeHeaders("download", opts.Headers, serveDownloadHeaders); err != nil {
		return nil, err
	}
	return buildTransferURL(s.uploadDownloadBaseURL, s.uploadDownloadPrefix, s.codec, transferRead, desc.Key(), opts.Headers)
}

func (s *ServeClientStore) UploadURL(desc Descriptor, mods ...UploadModifier) (*url.URL, http.Header, error) {
	opts := &UploadOptions{Headers: http.Header{}}
	if err := UploadModifiers(mods).Apply(opts); err != nil {
		return nil, nil, err
	}
	if err := checkSupportedServeHeaders("upload", opts.Headers, serveUploadHeaders); err != nil {
		return nil, nil, err
	}
	target, err := buildTransferURL(s.uploadDownloadBaseURL, s.uploadDownloadPrefix, s.codec, transferWrite, desc.Key(), opts.Headers)
	if err != nil {
		return nil, nil, err
	}
	return target, opts.Headers, nil
}

func (s *ServeClientStore) Delete(desc Descriptor) error {
	target, err := buildTransferURL(s.statListDeleteBaseURL, s.statListDeletePrefix, s.codec, transferDelete, desc.Key(), nil)
	if err != nil {
		return err
	}
	resp, err := s.request(http.MethodDelete, target, nil, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK {
		return serveClientResponseError(resp)
	}
	_, err = io.Copy(io.Discard, resp.Body)
	return err
}

func (*ServeClientStore) Close() error { return nil }

var _ Workspace = (*ServeClientWorkspace)(nil)
var _ Store = (*ServeClientStore)(nil)
