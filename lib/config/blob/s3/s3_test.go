package s3

import (
	"testing"
	"time"

	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/ccontavalli/enkit/lib/config"
	"github.com/ccontavalli/enkit/lib/config/blob"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCleanPrefix(t *testing.T) {
	assert.Equal(t, "", cleanPrefix(""))
	assert.Equal(t, "foo/", cleanPrefix("foo"))
	assert.Equal(t, "foo/", cleanPrefix("foo/"))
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
