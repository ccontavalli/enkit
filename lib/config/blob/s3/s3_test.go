package s3

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/ccontavalli/enkit/lib/config"
	"github.com/ccontavalli/enkit/lib/config/blob"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const firstListPage = `<?xml version="1.0" encoding="UTF-8"?>
<ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/">
  <Name>bucket</Name>
  <Prefix>base/</Prefix>
  <KeyCount>1</KeyCount>
  <MaxKeys>1000</MaxKeys>
  <IsTruncated>true</IsTruncated>
  <Contents><Key>base/path%2Fone</Key><Size>1</Size></Contents>
  <NextContinuationToken>next</NextContinuationToken>
</ListBucketResult>`

const secondListPage = `<?xml version="1.0" encoding="UTF-8"?>
<ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/">
  <Name>bucket</Name>
  <Prefix>base/</Prefix>
  <KeyCount>1</KeyCount>
  <MaxKeys>1000</MaxKeys>
  <IsTruncated>false</IsTruncated>
  <Contents><Key>base/two</Key><Size>1</Size></Contents>
</ListBucketResult>`

func newListTestStore(t *testing.T, handler http.Handler) *Store {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	store, err := New(
		WithBucket("bucket"),
		WithRegion("us-east-1"),
		WithEndpoint(server.URL),
		WithPathStyle(true),
		WithCredentials("access", "secret", ""),
		WithPrefix("base/"),
	)
	require.NoError(t, err)
	return store
}

func TestObjectKey(t *testing.T) {
	s := &Store{prefix: "base/", codec: config.DefaultKeyCodec()}
	key, err := s.objectKey("key")
	require.NoError(t, err)
	assert.Equal(t, "base/key", key)
	key, err = s.objectKey("path/key%")
	require.NoError(t, err)
	assert.Equal(t, "base/path%2Fkey%25", key)
}

func TestWorkspaceSeparatesHierarchyFromFlatKey(t *testing.T) {
	workspace := &Workspace{
		store:      &Store{prefix: "base/", codec: config.DefaultKeyCodec()},
		scopeCodec: config.DefaultKeyCodec(),
	}
	opened, err := workspace.Open("app/name", "users/all")
	require.NoError(t, err)
	store := opened.(*Store)
	assert.Equal(t, "base/app%2Fname/users%2Fall/", store.prefix)
	key, err := store.objectKey("avatars/alice.jpg")
	require.NoError(t, err)
	assert.Equal(t, "base/app%2Fname/users%2Fall/avatars%2Falice.jpg", key)
}

func TestWorkspaceRejectsEmptyScopeComponents(t *testing.T) {
	workspace := &Workspace{
		store:      &Store{codec: config.DefaultKeyCodec()},
		scopeCodec: config.DefaultKeyCodec(),
	}
	_, err := workspace.Open("")
	require.EqualError(t, err, "workspace app name cannot be empty")
	_, err = workspace.Open("app", "namespace", "")
	require.EqualError(t, err, "workspace namespace component 1 cannot be empty")
}

func TestListStreamsDecodedKeysAcrossPages(t *testing.T) {
	var calls atomic.Int32
	store := newListTestStore(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/xml")
		if r.URL.Query().Get("continuation-token") == "" {
			_, _ = io.WriteString(w, firstListPage)
			return
		}
		_, _ = io.WriteString(w, secondListPage)
	}))
	var keys []string

	descs, err := store.List(blob.WithKey(func(desc blob.Descriptor, _ []byte) error {
		keys = append(keys, desc.Key())
		return nil
	}))

	require.NoError(t, err)
	assert.NotNil(t, descs)
	assert.Empty(t, descs)
	assert.Equal(t, []string{"path/one", "two"}, keys)
	assert.Equal(t, int32(2), calls.Load())
}

func TestListStopsPagingOnCallbackError(t *testing.T) {
	var calls atomic.Int32
	store := newListTestStore(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/xml")
		_, _ = io.WriteString(w, firstListPage)
	}))
	want := errors.New("stop")

	descs, err := store.List(blob.WithKey(func(blob.Descriptor, []byte) error { return want }))

	assert.ErrorIs(t, err, want)
	assert.Nil(t, descs)
	assert.Equal(t, int32(1), calls.Load())
}

func TestUploadURLReturnsSignedHeaders(t *testing.T) {
	store := newListTestStore(t, http.NotFoundHandler())

	upload, headers, err := store.UploadURL(
		blob.Key("report.pdf"),
		blob.WithUploadContentType("application/pdf"),
		blob.WithUploadFilename("report.pdf"),
		blob.WithUploadHeader("X-Amz-Meta-Robots", "noindex"),
	)

	require.NoError(t, err)
	assert.Equal(t, "application/pdf", headers.Get("Content-Type"))
	assert.Equal(t, `attachment; filename=report.pdf`, headers.Get("Content-Disposition"))
	assert.Equal(t, "noindex", headers.Get("X-Amz-Meta-Robots"))
	assert.Equal(t, upload.Host, headers.Get("Host"))
	signed := upload.Query().Get("X-Amz-SignedHeaders")
	assert.Contains(t, signed, "content-type")
	assert.Contains(t, signed, "content-disposition")
	assert.Contains(t, signed, "x-amz-meta-robots")
}

func TestDownloadURLMapsResponseHeaderOverrides(t *testing.T) {
	store := newListTestStore(t, http.NotFoundHandler())
	expires := time.Date(2030, time.January, 2, 3, 4, 5, 0, time.UTC)

	download, err := store.DownloadURL(
		blob.Key("report.pdf"),
		blob.WithDownloadContentType("application/pdf"),
		blob.WithDownloadFilename("download.pdf"),
		blob.WithDownloadHeader("Cache-Control", "private"),
		blob.WithDownloadHeader("Expires", expires.Format(http.TimeFormat)),
	)

	require.NoError(t, err)
	query := download.Query()
	assert.Equal(t, "application/pdf", query.Get("response-content-type"))
	assert.Equal(t, `attachment; filename=download.pdf`, query.Get("response-content-disposition"))
	assert.Equal(t, "private", query.Get("response-cache-control"))
	assert.Equal(t, expires.Format(http.TimeFormat), query.Get("response-expires"))
}

func TestDownloadURLRejectsUnsupportedResponseHeaders(t *testing.T) {
	store := newListTestStore(t, http.NotFoundHandler())

	_, err := store.DownloadURL(blob.Key("report.pdf"), blob.WithDownloadHeader("X-Robots-Tag", "noindex"))
	assert.EqualError(t, err, `S3 download does not support response header "X-Robots-Tag"`)
}

func TestUploadURLPassesArbitraryHeadersToS3Signer(t *testing.T) {
	store := newListTestStore(t, http.NotFoundHandler())

	upload, headers, err := store.UploadURL(
		blob.Key("report.pdf"),
		blob.WithUploadHeader("X-Robots-Tag", "noindex"),
		blob.WithUploadHeader("X-Amz-Copy-Source", "/private/source"),
	)

	require.NoError(t, err)
	assert.Equal(t, "noindex", headers.Get("X-Robots-Tag"))
	assert.Equal(t, "/private/source", headers.Get("X-Amz-Copy-Source"))
	signed := upload.Query().Get("X-Amz-SignedHeaders")
	assert.Contains(t, signed, "x-robots-tag")
	assert.Contains(t, signed, "x-amz-copy-source")
}

func TestUploadURLAllowsExplicitPutObjectAmzHeaders(t *testing.T) {
	store := newListTestStore(t, http.NotFoundHandler())

	upload, headers, err := store.UploadURL(
		blob.Key("report.pdf"),
		blob.WithUploadHeader("X-Amz-Storage-Class", "STANDARD_IA"),
		blob.WithUploadHeader("X-Amz-Tagging", "classification=internal"),
	)

	require.NoError(t, err)
	assert.Equal(t, "STANDARD_IA", headers.Get("X-Amz-Storage-Class"))
	assert.Equal(t, "classification=internal", headers.Get("X-Amz-Tagging"))
	signed := upload.Query().Get("X-Amz-SignedHeaders")
	assert.Contains(t, signed, "x-amz-storage-class")
	assert.Contains(t, signed, "x-amz-tagging")
}

func TestUploadURLPassesMultipleHeaderValuesToS3Signer(t *testing.T) {
	store := newListTestStore(t, http.NotFoundHandler())

	_, headers, err := store.UploadURL(
		blob.Key("report.pdf"),
		blob.WithUploadHeader("Cache-Control", "private", "no-store"),
	)

	require.NoError(t, err)
	assert.Equal(t, []string{"private", "no-store"}, headers.Values("Cache-Control"))
}

func TestFromFlags(t *testing.T) {
	flags := &Flags{
		Bucket:    "bucket",
		Region:    "us-east-1",
		Prefix:    "prefix/",
		Endpoint:  "https://s3.example.com",
		PathStyle: true,
	}
	opts := options{}
	err := FromFlags(flags)(&opts)
	assert.NoError(t, err)
	assert.Equal(t, "bucket", opts.bucket)
	assert.Equal(t, "us-east-1", opts.region)
	assert.Equal(t, "prefix/", opts.prefix)
	assert.Equal(t, "https://s3.example.com", opts.endpoint)
	assert.True(t, opts.pathStyle)
}

func TestStatFromHeadUsesBackendChecksum(t *testing.T) {
	checksum := "abc123"
	size := int64(42)
	modified := time.Unix(123, 0)
	stat, err := statFromHead(&awss3.HeadObjectOutput{
		ChecksumCRC64NVME: &checksum,
		ContentLength:     &size,
		LastModified:      &modified,
	})
	assert.NoError(t, err)
	assert.Equal(t, blob.Stat{Size: size, LastModified: modified, Checksum: checksum, ChecksumAlgorithm: "crc64nvme"}, stat)
}

func TestStatFromHeadAllowsMissingChecksum(t *testing.T) {
	size := int64(42)
	modified := time.Unix(123, 0)
	stat, err := statFromHead(&awss3.HeadObjectOutput{
		ContentLength: &size,
		LastModified:  &modified,
	})

	assert.NoError(t, err)
	assert.Equal(t, blob.Stat{Size: size, LastModified: modified}, stat)
}

func TestStatFromHeadIgnoresClientProvidedChecksumKinds(t *testing.T) {
	checksum := "sha256value"
	size := int64(42)
	stat, err := statFromHead(&awss3.HeadObjectOutput{
		ChecksumSHA256: &checksum,
		ContentLength:  &size,
	})

	assert.NoError(t, err)
	assert.Equal(t, blob.Stat{Size: size}, stat)
}

func TestDeleteUsesAtomicExistenceCondition(t *testing.T) {
	store := newListTestStore(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodDelete, r.Method)
		assert.Equal(t, "*", r.Header.Get("If-Match"))
		w.WriteHeader(http.StatusNoContent)
	}))

	err := store.Delete(blob.Key("item"))

	assert.NoError(t, err)
}

func TestDeleteMissingObjectReturnsNotExist(t *testing.T) {
	store := newListTestStore(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `<Error><Code>NoSuchKey</Code><Message>missing</Message></Error>`)
	}))

	err := store.Delete(blob.Key("missing"))

	assert.ErrorIs(t, err, os.ErrNotExist)
}

func TestStatMissingObjectReturnsNotExist(t *testing.T) {
	store := newListTestStore(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(http.StatusNotFound)
	}))

	_, err := store.Stat(blob.Key("missing"))

	assert.ErrorIs(t, err, os.ErrNotExist)
}
