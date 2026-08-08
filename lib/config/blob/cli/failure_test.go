package blobcli

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ccontavalli/enkit/lib/config/blob"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCopyOneRecordsSourceReadFailure(t *testing.T) {
	readErr := errors.New("source read failed")
	put := &recordingPut{}
	source := &stubObjectStore{
		openReader: func(context.Context, blob.Descriptor) (io.ReadCloser, storedMetadata, error) {
			return &errorReadCloser{
				Reader: io.MultiReader(strings.NewReader(strings.Repeat("x", 600)), errorReader{err: readErr}),
			}, storedMetadata{}, nil
		},
	}
	destination := missingDestination(put)

	result := copyOne(
		context.Background(),
		source,
		destination,
		testStoreFlags("source"),
		testStoreFlags("destination"),
		copyMapping{source: blob.Key("key"), destination: blob.Key("key")},
		"checksum",
	)

	assert.Equal(t, "failed", result.Status)
	assert.ErrorContains(t, errors.New(result.Error), readErr.Error())
	assert.True(t, put.called)
}

func TestCopyOneRecordsPutFailure(t *testing.T) {
	putErr := errors.New("put failed")
	put := &recordingPut{putErr: putErr}
	source := bytesSourceStore("payload", nil)
	destination := missingDestination(put)

	result := copyOne(
		context.Background(),
		source,
		destination,
		testStoreFlags("source"),
		testStoreFlags("destination"),
		copyMapping{source: blob.Key("key"), destination: blob.Key("key")},
		"checksum",
	)

	assert.Equal(t, "failed", result.Status)
	assert.ErrorContains(t, errors.New(result.Error), putErr.Error())
	assert.True(t, put.called)
}

func TestCopyOneIncludesSourceCloseFailure(t *testing.T) {
	closeErr := errors.New("source close failed")
	put := &recordingPut{}
	source := bytesSourceStore("payload", closeErr)
	destination := missingDestination(put)

	result := copyOne(
		context.Background(),
		source,
		destination,
		testStoreFlags("source"),
		testStoreFlags("destination"),
		copyMapping{source: blob.Key("key"), destination: blob.Key("key")},
		"checksum",
	)

	assert.Equal(t, "failed", result.Status)
	assert.ErrorContains(t, errors.New(result.Error), closeErr.Error())
	assert.True(t, put.called)
}

func TestCopyOneDoesNotOverwriteDifferentDestination(t *testing.T) {
	putCalled := false
	destination := &stubObjectStore{
		openReader: func(context.Context, blob.Descriptor) (io.ReadCloser, storedMetadata, error) {
			return io.NopCloser(strings.NewReader("corrupt")), storedMetadata{}, nil
		},
		put: func(context.Context, blob.Descriptor, io.Reader, blob.Metadata, time.Time, int64) (int64, error) {
			putCalled = true
			return 0, nil
		},
	}

	result := copyOne(
		context.Background(),
		bytesSourceStore("payload", nil),
		destination,
		testStoreFlags("source"),
		testStoreFlags("destination"),
		copyMapping{source: blob.Key("key"), destination: blob.Key("key")},
		"payload",
	)

	assert.Equal(t, "destination_conflict", result.Status)
	assert.False(t, putCalled)
}

func TestCopyOneChecksumComparisonAvoidsPayloadReads(t *testing.T) {
	sum := sha256.Sum256([]byte("payload"))
	stat := blob.Stat{
		Size:              int64(len("payload")),
		Checksum:          base64.StdEncoding.EncodeToString(sum[:]),
		ChecksumAlgorithm: "sha256",
	}
	store := func() objectStore {
		return &stubObjectStore{
			openReader: func(context.Context, blob.Descriptor) (io.ReadCloser, storedMetadata, error) {
				return &errorReadCloser{Reader: errorReader{err: errors.New("payload read")}}, storedMetadata{}, nil
			},
			inspect: func(context.Context, blob.Descriptor) (blob.Stat, blob.Metadata, bool, error) {
				return stat, blob.Metadata{}, true, nil
			},
		}
	}

	result := copyOne(
		context.Background(),
		store(),
		store(),
		testStoreFlags("source"),
		testStoreFlags("destination"),
		copyMapping{source: blob.Key("key"), destination: blob.Key("key")},
		"checksum",
	)

	assert.Equal(t, "equal", result.Status)
	assert.Empty(t, result.Error)
}

func TestCopyOneChecksumWithoutAlgorithmsFallsBackToPayload(t *testing.T) {
	stat := blob.Stat{
		Size:     int64(len("source")),
		Checksum: "unqualified-checksum",
	}
	store := func(payload string) objectStore {
		return &stubObjectStore{
			openReader: func(context.Context, blob.Descriptor) (io.ReadCloser, storedMetadata, error) {
				return io.NopCloser(strings.NewReader(payload)), storedMetadata{}, nil
			},
			inspect: func(context.Context, blob.Descriptor) (blob.Stat, blob.Metadata, bool, error) {
				return stat, blob.Metadata{}, true, nil
			},
		}
	}

	result := copyOne(
		context.Background(),
		store("source"),
		store("differ"),
		testStoreFlags("source"),
		testStoreFlags("destination"),
		copyMapping{source: blob.Key("key"), destination: blob.Key("key")},
		"checksum",
	)

	assert.Equal(t, "destination_conflict", result.Status)
}

func TestCopyOneMetadataOnlyComparisonIsExplicitlyPayloadBlind(t *testing.T) {
	state := storedMetadata{
		Metadata: blob.Metadata{Headers: http.Header{
			"Content-Disposition": {"attachment; filename=item.txt"},
			"Content-Type":        {"text/plain"},
		}},
		MetadataAvailable: true,
	}
	source := &stubObjectStore{
		openReader: func(context.Context, blob.Descriptor) (io.ReadCloser, storedMetadata, error) {
			return io.NopCloser(strings.NewReader("source")), state, nil
		},
	}
	destination := &stubObjectStore{
		openReader: func(context.Context, blob.Descriptor) (io.ReadCloser, storedMetadata, error) {
			return io.NopCloser(strings.NewReader("different")), state, nil
		},
	}

	result := copyOne(
		context.Background(),
		source,
		destination,
		testStoreFlags("source"),
		testStoreFlags("destination"),
		copyMapping{source: blob.Key("key"), destination: blob.Key("key")},
		"metadata",
	)

	assert.Equal(t, "equal", result.Status)
}

func TestEqualStoredMetadataCanonicalizesContentDisposition(t *testing.T) {
	unquoted := storedMetadata{Metadata: blob.Metadata{Headers: http.Header{
		"Content-Disposition": {`attachment; filename=item.txt`},
	}}}
	quoted := storedMetadata{Metadata: blob.Metadata{Headers: http.Header{
		"Content-Disposition": {`attachment; filename="item.txt"`},
	}}}

	assert.True(t, equalStoredMetadata(unquoted, quoted))
	assert.True(t, equalStoredMetadata(quoted, unquoted))
}

func TestEqualStoredMetadataCoalescesHeaderValues(t *testing.T) {
	separate := storedMetadata{Metadata: blob.Metadata{Headers: http.Header{
		"Cache-Control": {"private", "no-store"},
	}}}
	coalesced := storedMetadata{Metadata: blob.Metadata{Headers: http.Header{
		"Cache-Control": {"private,no-store"},
	}}}

	assert.True(t, equalStoredMetadata(separate, coalesced))
	assert.True(t, equalStoredMetadata(coalesced, separate))
}

type codedAPIError struct {
	code string
}

func (e codedAPIError) Error() string     { return e.code }
func (e codedAPIError) ErrorCode() string { return e.code }

type statErrorBlobStore struct {
	blob.Store
	err error
}

func (s statErrorBlobStore) Stat(blob.Descriptor) (blob.Stat, error) {
	return blob.Stat{}, s.err
}

func TestRemoteInspectionMapsNotFoundToMissingStatus(t *testing.T) {
	store := &remoteObjectStore{
		store: statErrorBlobStore{
			err: fmt.Errorf("head object: %w", codedAPIError{code: "NotFound"}),
		},
	}

	record := verifyObject(
		context.Background(),
		store,
		testStoreFlags("source"),
		blob.Key("missing"),
	)

	assert.Equal(t, "missing", record.Status)
	_, _, _, err := store.Inspect(context.Background(), blob.Key("missing"))
	assert.ErrorIs(t, err, os.ErrNotExist)
}

func TestStubObjectStoreStreamsMillionDescriptors(t *testing.T) {
	const total = 1_000_000
	store := &stubObjectStore{
		list: func(ctx context.Context, callback func(blob.Descriptor) error) error {
			desc := blob.Key("key")
			for range total {
				if err := callback(desc); err != nil {
					return err
				}
			}
			return nil
		},
	}
	count := 0
	require.NoError(t, store.List(context.Background(), func(blob.Descriptor) error {
		count++
		return nil
	}))
	assert.Equal(t, total, count)
}

func TestBackupStreamsOnceAndPreservesOpaqueBackendChecksum(t *testing.T) {
	const payload = "payload"
	openCount := 0
	store := &stubObjectStore{
		list: func(_ context.Context, callback func(blob.Descriptor) error) error {
			return callback(blob.Key("key"))
		},
		inspect: func(context.Context, blob.Descriptor) (blob.Stat, blob.Metadata, bool, error) {
			return blob.Stat{
				Size:              int64(len(payload)),
				Checksum:          "backend-owned-value",
				ChecksumAlgorithm: "backend-specific-algorithm",
			}, blob.Metadata{}, false, nil
		},
		openReader: func(context.Context, blob.Descriptor) (io.ReadCloser, storedMetadata, error) {
			openCount++
			return io.NopCloser(strings.NewReader(payload)), storedMetadata{Stat: blob.Stat{Size: int64(len(payload))}}, nil
		},
	}
	var archive bytes.Buffer
	var objectCount, totalBytes int64
	require.NoError(t, writeBackup(
		context.Background(),
		&archive,
		store,
		testStoreFlags("app"),
		func(size int64) {
			objectCount++
			totalBytes += size
		},
	))
	assert.Equal(t, 1, openCount)
	assert.Equal(t, int64(1), objectCount)
	assert.Equal(t, int64(len(payload)), totalBytes)

	tr := tar.NewReader(bytes.NewReader(archive.Bytes()))
	header, err := tr.Next()
	require.NoError(t, err)
	assert.Equal(t, "format.json", header.Name)
	var format archiveFormat
	require.NoError(t, decodeTarJSON(tr, header.Size, &format))
	assert.Equal(t, archiveFormatVersion, format.Version)
	assert.Equal(t, "app", format.App)

	header, err = tr.Next()
	require.NoError(t, err)
	var record archiveObject
	require.NoError(t, decodeTarJSON(tr, header.Size, &record))
	assert.Equal(t, "backend-owned-value", record.Checksum)
	assert.Equal(t, "backend-specific-algorithm", record.ChecksumAlgorithm)

	header, err = tr.Next()
	require.NoError(t, err)
	data, err := io.ReadAll(tr)
	require.NoError(t, err)
	assert.Equal(t, payload, string(data))
}

func TestBackupRestorePreservesMetadataHeaders(t *testing.T) {
	const payload = "compressed payload"
	want := blob.Metadata{
		Headers: http.Header{
			"Cache-Control":       {"private, max-age=60"},
			"Content-Disposition": {"attachment; filename=payload.txt.gz"},
			"Content-Encoding":    {"gzip"},
			"Content-Language":    {"en"},
			"Content-Type":        {"text/plain"},
			"X-Amz-Meta-Team":     {"storage"},
		},
	}
	source := &stubObjectStore{
		list: func(_ context.Context, callback func(blob.Descriptor) error) error {
			return callback(blob.Key("key"))
		},
		openReader: func(context.Context, blob.Descriptor) (io.ReadCloser, storedMetadata, error) {
			return io.NopCloser(strings.NewReader(payload)), storedMetadata{
				Metadata:          want,
				Stat:              blob.Stat{Size: int64(len(payload))},
				MetadataAvailable: true,
			}, nil
		},
	}
	var archive bytes.Buffer
	require.NoError(t, writeBackup(
		context.Background(),
		&archive,
		source,
		testStoreFlags("source"),
		nil,
	))

	var restored blob.Metadata
	destination := &stubObjectStore{
		put: func(
			ctx context.Context,
			_ blob.Descriptor,
			reader io.Reader,
			metadata blob.Metadata,
			_ time.Time,
			_ int64,
		) (int64, error) {
			restored = metadata
			return copyContext(ctx, io.Discard, reader)
		},
	}
	require.NoError(t, restoreArchive(
		context.Background(),
		bytes.NewReader(archive.Bytes()),
		destination,
		"payload",
		nil,
	))

	assert.Equal(t, want, restored)
}

func TestSelfServeMetadataKeepsOnlyPortableHeaders(t *testing.T) {
	metadata := blob.Metadata{
		Headers: http.Header{
			"Cache-Control":       {"private"},
			"Content-Disposition": {"attachment; filename=item.txt"},
			"Content-Type":        {"text/plain"},
			"Expires":             {"Thu, 30 Jul 2026 20:00:00 GMT"},
			"X-Amz-Meta-Team":     {"storage"},
			"X-Goog-Meta-Project": {"enkit"},
		},
	}

	filtered := selfServeMetadata(metadata)

	assert.Equal(t, blob.Metadata{
		Headers: http.Header{
			"Cache-Control":       {"private"},
			"Content-Disposition": {"attachment; filename=item.txt"},
			"Content-Type":        {"text/plain"},
			"Expires":             {"Thu, 30 Jul 2026 20:00:00 GMT"},
		},
	}, filtered)
}

func TestBackupRejectsUnknownSizeWithoutReadingPayload(t *testing.T) {
	read := false
	store := &stubObjectStore{
		list: func(_ context.Context, callback func(blob.Descriptor) error) error {
			return callback(blob.Key("key"))
		},
		openReader: func(context.Context, blob.Descriptor) (io.ReadCloser, storedMetadata, error) {
			return io.NopCloser(readerFunc(func([]byte) (int, error) {
				read = true
				return 0, io.EOF
			})), storedMetadata{Stat: blob.Stat{Size: unknownPayloadSize}}, nil
		},
	}
	err := writeBackup(
		context.Background(),
		io.Discard,
		store,
		testStoreFlags("app"),
		nil,
	)
	assert.ErrorContains(t, err, "does not report its logical size")
	assert.False(t, read)
}

func TestRestoreRejectsArchiveWithoutSummary(t *testing.T) {
	var archive bytes.Buffer
	tw := tar.NewWriter(&archive)
	require.NoError(t, writeTarJSON(tw, "format.json", archiveFormat{
		Type:      "enkit_blob_backup",
		Version:   archiveFormatVersion,
		CreatedAt: time.Now().UTC(),
		App:       "app",
	}))
	require.NoError(t, tw.Close())

	err := restoreArchive(
		context.Background(),
		bytes.NewReader(archive.Bytes()),
		&stubObjectStore{},
		"payload",
		nil,
	)
	assert.ErrorContains(t, err, "missing summary.json")
}

func TestRestoreRejectsTruncatedArchive(t *testing.T) {
	var archive bytes.Buffer
	tw := tar.NewWriter(&archive)
	require.NoError(t, writeTarJSON(tw, "format.json", archiveFormat{
		Type:      "enkit_blob_backup",
		Version:   archiveFormatVersion,
		CreatedAt: time.Now().UTC(),
		App:       "app",
	}))
	require.NoError(t, writeTarJSON(tw, "summary.json", archiveSummary{}))
	require.NoError(t, tw.Close())
	data := archive.Bytes()

	err := restoreArchive(
		context.Background(),
		bytes.NewReader(data[:len(data)-700]),
		&stubObjectStore{},
		"payload",
		nil,
	)
	require.Error(t, err)
}

func TestRestoreRejectsCorruptPayloadBeforePutCompletes(t *testing.T) {
	const payload = "payload"
	var archive bytes.Buffer
	tw := tar.NewWriter(&archive)
	require.NoError(t, writeTarJSON(tw, "format.json", archiveFormat{
		Type:      "enkit_blob_backup",
		Version:   archiveFormatVersion,
		CreatedAt: time.Now().UTC(),
		App:       "app",
	}))
	require.NoError(t, writeTarJSON(tw, "objects/000000000001.json", archiveObject{
		Sequence:          1,
		Key:               "key",
		Size:              int64(len(payload)),
		Checksum:          base64.StdEncoding.EncodeToString(make([]byte, sha256.Size)),
		ChecksumAlgorithm: "sha256",
		LastModified:      time.Now().UTC(),
	}))
	require.NoError(t, tw.WriteHeader(&tar.Header{
		Name:     "objects/000000000001.data",
		Mode:     0o600,
		Size:     int64(len(payload)),
		Typeflag: tar.TypeReg,
	}))
	_, err := io.WriteString(tw, payload)
	require.NoError(t, err)
	require.NoError(t, tw.Close())

	putCalled := false
	store := &stubObjectStore{
		put: func(ctx context.Context, _ blob.Descriptor, source io.Reader, _ blob.Metadata, _ time.Time, _ int64) (int64, error) {
			putCalled = true
			return copyContext(ctx, io.Discard, source)
		},
	}
	err = restoreArchive(
		context.Background(),
		bytes.NewReader(archive.Bytes()),
		store,
		"payload",
		nil,
	)

	assert.True(t, putCalled)
	assert.ErrorContains(t, err, "checksum does not match")
}

func TestRestoreRejectsVersionOneArchive(t *testing.T) {
	var archive bytes.Buffer
	tw := tar.NewWriter(&archive)
	require.NoError(t, writeTarJSON(tw, "format.json", archiveFormat{
		Type:      "enkit_blob_backup",
		Version:   1,
		CreatedAt: time.Now().UTC(),
		App:       "app",
	}))
	require.NoError(t, tw.Close())

	err := restoreArchive(
		context.Background(),
		bytes.NewReader(archive.Bytes()),
		&stubObjectStore{},
		"payload",
		nil,
	)

	assert.ErrorContains(t, err, "unsupported blob backup format")
}

func TestExactSizeReaderRejectsMismatchedInput(t *testing.T) {
	for _, test := range []struct {
		name     string
		payload  string
		expected int64
		wantErr  bool
	}{
		{name: "exact", payload: "payload", expected: 7},
		{name: "empty", payload: "", expected: 0},
		{name: "short", payload: "short", expected: 7, wantErr: true},
		{name: "long", payload: "too long", expected: 7, wantErr: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			reader := &exactSizeReader{
				source:    strings.NewReader(test.payload),
				expected:  test.expected,
				remaining: test.expected,
			}
			_, err := io.ReadAll(reader)
			if test.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestRemoteOpenReaderCapturesS3MetadataHeaders(t *testing.T) {
	expires := time.Date(2030, time.January, 2, 3, 4, 5, 0, time.UTC)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("Content-Type", "application/octet-stream")
		writer.Header().Set("Expires", expires.Format(http.TimeFormat))
		writer.Header().Set("X-Amz-Meta-Team", "storage")
		_, _ = io.WriteString(writer, "payload")
	}))
	defer server.Close()
	download, err := url.Parse(server.URL)
	require.NoError(t, err)
	store := &remoteObjectStore{
		store:  &downloadURLStore{download: download},
		client: server.Client(),
	}

	reader, state, err := store.OpenReader(context.Background(), blob.Key("key"))
	require.NoError(t, err)
	body, readErr := io.ReadAll(reader)
	require.NoError(t, errors.Join(readErr, reader.Close()))

	assert.Equal(t, "payload", string(body))
	assert.Equal(t, expires.Format(http.TimeFormat), state.Metadata.Headers.Get("Expires"))
	assert.Equal(t, "storage", state.Metadata.Headers.Get("X-Amz-Meta-Team"))
}

func TestRemotePutUsesFixedLengthHTTPRequests(t *testing.T) {
	for _, payload := range []string{"", "payload"} {
		t.Run(fmt.Sprintf("size-%d", len(payload)), func(t *testing.T) {
			type requestState struct {
				contentLength    int64
				transferEncoding []string
				payload          string
				readErr          error
			}
			requests := make(chan requestState, 1)
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				body, err := io.ReadAll(request.Body)
				requests <- requestState{
					contentLength:    request.ContentLength,
					transferEncoding: append([]string(nil), request.TransferEncoding...),
					payload:          string(body),
					readErr:          err,
				}
				writer.WriteHeader(http.StatusOK)
			}))
			defer server.Close()

			upload, err := url.Parse(server.URL)
			require.NoError(t, err)
			uploadStore := &uploadURLStore{upload: upload}
			store := &remoteObjectStore{
				store:  uploadStore,
				client: server.Client(),
			}
			written, err := store.Put(
				context.Background(),
				blob.Key("key"),
				strings.NewReader(payload),
				blob.Metadata{Headers: http.Header{
					"X-Amz-Meta-Team": {"storage"},
				}},
				time.Time{},
				int64(len(payload)),
			)
			require.NoError(t, err)

			request := <-requests
			require.NoError(t, request.readErr)
			assert.Equal(t, int64(len(payload)), request.contentLength)
			assert.Empty(t, request.transferEncoding)
			assert.Equal(t, payload, request.payload)
			assert.Equal(t, int64(len(payload)), written)
			assert.Equal(t, "storage", uploadStore.headers.Get("X-Amz-Meta-Team"))
		})
	}
}

func TestRemotePutRejectsUnknownSize(t *testing.T) {
	store := &remoteObjectStore{}
	_, err := store.Put(
		context.Background(),
		blob.Key("key"),
		strings.NewReader("payload"),
		blob.Metadata{},
		time.Time{},
		unknownPayloadSize,
	)
	require.ErrorContains(t, err, "known payload size")
}

type stubObjectStore struct {
	list       func(context.Context, func(blob.Descriptor) error) error
	openReader func(context.Context, blob.Descriptor) (io.ReadCloser, storedMetadata, error)
	put        func(context.Context, blob.Descriptor, io.Reader, blob.Metadata, time.Time, int64) (int64, error)
	inspect    func(context.Context, blob.Descriptor) (blob.Stat, blob.Metadata, bool, error)
	delete     func(context.Context, blob.Descriptor) error
	close      func() error
}

type uploadURLStore struct {
	blob.Store
	upload  *url.URL
	headers http.Header
}

func (s *uploadURLStore) UploadURL(
	_ blob.Descriptor,
	mods ...blob.UploadModifier,
) (*url.URL, http.Header, error) {
	opts := &blob.UploadOptions{Headers: http.Header{}}
	if err := blob.UploadModifiers(mods).Apply(opts); err != nil {
		return nil, nil, err
	}
	s.headers = opts.Headers.Clone()
	return s.upload, s.headers.Clone(), nil
}

type downloadURLStore struct {
	blob.Store
	download *url.URL
}

func (s *downloadURLStore) DownloadURL(blob.Descriptor, ...blob.DownloadModifier) (*url.URL, error) {
	return s.download, nil
}

func (s *stubObjectStore) List(ctx context.Context, callback func(blob.Descriptor) error) error {
	if s.list == nil {
		return nil
	}
	return s.list(ctx, callback)
}

func (s *stubObjectStore) OpenReader(ctx context.Context, desc blob.Descriptor) (io.ReadCloser, storedMetadata, error) {
	if s.openReader == nil {
		return nil, storedMetadata{}, os.ErrNotExist
	}
	return s.openReader(ctx, desc)
}

func (s *stubObjectStore) Put(
	ctx context.Context,
	desc blob.Descriptor,
	source io.Reader,
	metadata blob.Metadata,
	modified time.Time,
	expectedSize int64,
) (int64, error) {
	if s.put == nil {
		return 0, errors.New("put unsupported")
	}
	return s.put(ctx, desc, source, metadata, modified, expectedSize)
}

func (s *stubObjectStore) Inspect(ctx context.Context, desc blob.Descriptor) (blob.Stat, blob.Metadata, bool, error) {
	if s.inspect == nil {
		return blob.Stat{}, blob.Metadata{}, false, blob.ErrMetadataUnsupported
	}
	return s.inspect(ctx, desc)
}

func (s *stubObjectStore) Delete(ctx context.Context, desc blob.Descriptor) error {
	if s.delete == nil {
		return nil
	}
	return s.delete(ctx, desc)
}

func (s *stubObjectStore) Close() error {
	if s.close == nil {
		return nil
	}
	return s.close()
}

type recordingPut struct {
	bytes.Buffer
	putErr error
	called bool
}

func (p *recordingPut) Put(ctx context.Context, source io.Reader) (int64, error) {
	p.called = true
	size, err := copyContext(ctx, &p.Buffer, source)
	return size, errors.Join(err, p.putErr)
}

type errorReadCloser struct {
	io.Reader
	closeErr error
}

func (r *errorReadCloser) Close() error { return r.closeErr }

type errorReader struct{ err error }

func (r errorReader) Read([]byte) (int, error) { return 0, r.err }

type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(buffer []byte) (int, error) { return f(buffer) }

func bytesSourceStore(payload string, closeErr error) objectStore {
	return &stubObjectStore{
		openReader: func(context.Context, blob.Descriptor) (io.ReadCloser, storedMetadata, error) {
			return &errorReadCloser{Reader: strings.NewReader(payload), closeErr: closeErr}, storedMetadata{}, nil
		},
	}
}

func missingDestination(put *recordingPut) objectStore {
	return &stubObjectStore{
		openReader: func(context.Context, blob.Descriptor) (io.ReadCloser, storedMetadata, error) {
			return nil, storedMetadata{}, os.ErrNotExist
		},
		put: func(ctx context.Context, _ blob.Descriptor, source io.Reader, _ blob.Metadata, _ time.Time, _ int64) (int64, error) {
			return put.Put(ctx, source)
		},
	}
}

func testStoreFlags(app string) *StoreFlags {
	flags := defaultStoreFlags()
	flags.App = app
	return flags
}
