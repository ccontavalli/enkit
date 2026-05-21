package s3

import (
	"testing"
	"time"

	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/ccontavalli/enkit/lib/config/blob"
	"github.com/stretchr/testify/assert"
)

func TestCleanPrefix(t *testing.T) {
	assert.Equal(t, "", cleanPrefix(""))
	assert.Equal(t, "foo/", cleanPrefix("foo"))
	assert.Equal(t, "foo/", cleanPrefix("foo/"))
}

func TestObjectKey(t *testing.T) {
	s := &Store{prefix: "base/"}
	assert.Equal(t, "base/key", s.objectKey("key"))
	assert.Equal(t, "base/path/key", s.objectKey("path/key"))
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
