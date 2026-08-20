package s3

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"sync"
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

func TestContentDisposition(t *testing.T) {
	assert.Equal(t, "attachment; filename=\"report.pdf\"", contentDisposition("report.pdf"))
	assert.Equal(t, "attachment; filename=\"badname\"", contentDisposition("bad\"name"))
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

func TestStatFromHeadRequiresChecksum(t *testing.T) {
	_, err := statFromHead(&awss3.HeadObjectOutput{})
	assert.EqualError(t, err, "object has no backend checksum metadata")
}

func TestStatFromHeadRejectsClientProvidedChecksumKinds(t *testing.T) {
	checksum := "sha256value"
	_, err := statFromHead(&awss3.HeadObjectOutput{ChecksumSHA256: &checksum})
	assert.EqualError(t, err, "object has no backend checksum metadata")
}

func TestMultipartCompositionSurvivesCompletionReplay(t *testing.T) {
	var mu sync.Mutex
	sources := map[string][]byte{
		"base/one": []byte("012345"),
		"base/two": []byte("abcdef"),
	}
	parts := map[int][]byte{}
	composeToken := ""
	completed := []byte(nil)
	uploadComplete := false

	store := newListTestStore(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := strings.TrimPrefix(r.URL.Path, "/bucket/")
		query := r.URL.Query()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/bucket" && query.Has("uploads"):
			w.Header().Set("Content-Type", "application/xml")
			_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?><ListMultipartUploadsResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Bucket>bucket</Bucket><MaxUploads>1000</MaxUploads><IsTruncated>false</IsTruncated></ListMultipartUploadsResult>`)
		case r.Method == http.MethodPost && query.Has("uploads"):
			mu.Lock()
			composeToken = r.Header.Get("X-Amz-Meta-Enkit-Compose-Id")
			mu.Unlock()
			w.Header().Set("Content-Type", "application/xml")
			_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?><InitiateMultipartUploadResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Bucket>bucket</Bucket><Key>base/target</Key><UploadId>upload-1</UploadId></InitiateMultipartUploadResult>`)
		case r.Method == http.MethodGet && query.Get("uploadId") == "upload-1":
			mu.Lock()
			done := uploadComplete
			partNumbers := make([]int, 0, len(parts))
			for number := range parts {
				partNumbers = append(partNumbers, number)
			}
			sort.Ints(partNumbers)
			var body strings.Builder
			for _, number := range partNumbers {
				fmt.Fprintf(&body, "<Part><PartNumber>%d</PartNumber><LastModified>2026-08-20T00:00:00Z</LastModified><ETag>&quot;etag-%d&quot;</ETag><Size>%d</Size></Part>", number, number, len(parts[number]))
			}
			mu.Unlock()
			if done {
				w.Header().Set("Content-Type", "application/xml")
				w.WriteHeader(http.StatusNotFound)
				_, _ = io.WriteString(w, `<Error><Code>NoSuchUpload</Code><Message>missing</Message></Error>`)
				return
			}
			w.Header().Set("Content-Type", "application/xml")
			fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?><ListPartsResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Bucket>bucket</Bucket><Key>base/target</Key><UploadId>upload-1</UploadId><PartNumberMarker>0</PartNumberMarker><NextPartNumberMarker>0</NextPartNumberMarker><MaxParts>1000</MaxParts><IsTruncated>false</IsTruncated>%s</ListPartsResult>`, body.String())
		case r.Method == http.MethodPut && query.Get("uploadId") == "upload-1":
			number, _ := strconv.Atoi(query.Get("partNumber"))
			body, _ := io.ReadAll(r.Body)
			mu.Lock()
			parts[number] = body
			mu.Unlock()
			w.Header().Set("ETag", fmt.Sprintf("\"etag-%d\"", number))
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPost && query.Get("uploadId") == "upload-1":
			mu.Lock()
			partNumbers := make([]int, 0, len(parts))
			for number := range parts {
				partNumbers = append(partNumbers, number)
			}
			sort.Ints(partNumbers)
			completed = completed[:0]
			for _, number := range partNumbers {
				completed = append(completed, parts[number]...)
			}
			uploadComplete = true
			mu.Unlock()
			w.Header().Set("Content-Type", "application/xml")
			_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?><CompleteMultipartUploadResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Location>http://example.test/target</Location><Bucket>bucket</Bucket><Key>base/target</Key><ETag>&quot;complete&quot;</ETag></CompleteMultipartUploadResult>`)
		case r.Method == http.MethodHead && key == "base/target":
			mu.Lock()
			body := append([]byte(nil), completed...)
			token := composeToken
			mu.Unlock()
			if body == nil {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Length", strconv.Itoa(len(body)))
			w.Header().Set("X-Amz-Meta-Enkit-Compose-Id", token)
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodDelete && query.Get("uploadId") == "upload-1":
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `<Error><Code>NoSuchUpload</Code><Message>missing</Message></Error>`)
		case r.Method == http.MethodGet:
			mu.Lock()
			body, ok := sources[key]
			mu.Unlock()
			if !ok {
				http.NotFound(w, r)
				return
			}
			var start, end int
			if _, err := fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-%d", &start, &end); err != nil || start < 0 || end < start || end >= len(body) {
				http.Error(w, "bad range", http.StatusRequestedRangeNotSatisfiable)
				return
			}
			w.Header().Set("Content-Length", strconv.Itoa(end-start+1))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(body[start : end+1])
		default:
			http.Error(w, "unexpected request", http.StatusBadRequest)
		}
	}))

	ctx := context.Background()
	session, err := store.BeginCompose(ctx, blob.Key("target"), blob.WithContentType("application/zip"))
	require.NoError(t, err)
	size, err := store.ComposePart(ctx, session, 1, []blob.ComposeSource{
		{Descriptor: blob.Key("one"), Offset: 1, Size: 3},
		{Descriptor: blob.Key("two"), Offset: 2, Size: 2},
	})
	require.NoError(t, err)
	assert.Equal(t, int64(5), size)
	stat, err := store.CompleteCompose(ctx, session, 1)
	require.NoError(t, err)
	assert.Equal(t, int64(5), stat.Size)
	stat, err = store.CompleteCompose(ctx, session, 1)
	require.NoError(t, err)
	assert.Equal(t, int64(5), stat.Size)
	require.NoError(t, store.AbortCompose(ctx, session, 1))

	mu.Lock()
	assert.Equal(t, []byte("123cd"), completed)
	assert.NotEmpty(t, composeToken)
	mu.Unlock()
}
