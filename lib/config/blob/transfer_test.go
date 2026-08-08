package blob

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUploadModifiersApplyInOrderAndCopyValues(t *testing.T) {
	values := []string{"first"}
	opts := &UploadOptions{Headers: http.Header{}}

	err := UploadModifiers{
		WithUploadHeader("X-Amz-Meta-Name", values...),
		WithUploadHeader("X-Amz-Meta-Name", "second"),
	}.Apply(opts)

	require.NoError(t, err)
	values[0] = "changed"
	assert.Equal(t, http.Header{"X-Amz-Meta-Name": {"second"}}, opts.Headers)
}

func TestDownloadModifiersUseTheSameHeadersField(t *testing.T) {
	opts := &DownloadOptions{Headers: http.Header{}}

	err := DownloadModifiers{
		WithDownloadContentType("text/plain"),
		WithDownloadFilename("report.txt"),
	}.Apply(opts)

	require.NoError(t, err)
	assert.Equal(t, "text/plain", opts.Headers.Get("Content-Type"))
	assert.Equal(t, "attachment; filename=report.txt", opts.Headers.Get("Content-Disposition"))
}

func TestHeaderModifiersReplaceValuesCaseInsensitively(t *testing.T) {
	upload := &UploadOptions{Headers: http.Header{}}
	err := UploadModifiers{
		WithUploadHeader("Content-Type", "first"),
		WithUploadHeader("content-type", "second"),
	}.Apply(upload)
	require.NoError(t, err)
	assert.Equal(t, http.Header{"Content-Type": {"second"}}, upload.Headers)

	download := &DownloadOptions{Headers: http.Header{}}
	err = DownloadModifiers{
		WithDownloadHeader("CACHE-CONTROL", "first"),
		WithDownloadHeader("cache-control", "second"),
	}.Apply(download)
	require.NoError(t, err)
	assert.Equal(t, http.Header{"Cache-Control": {"second"}}, download.Headers)
}

func TestHeaderModifiersLeaveValidationToBackends(t *testing.T) {
	upload := &UploadOptions{Headers: http.Header{}}
	err := UploadModifiers{
		WithUploadHeader("Provider Header", "first", "second"),
		func(opts *UploadOptions) error {
			opts.Headers["provider header"] = []string{"duplicate"}
			return nil
		},
	}.Apply(upload)

	require.NoError(t, err)
	assert.Equal(t, http.Header{
		"Provider Header": {"first", "second"},
		"provider header": {"duplicate"},
	}, upload.Headers)

	download := &DownloadOptions{Headers: http.Header{}}
	err = DownloadModifiers{
		WithDownloadHeader("Provider-Value", "provider-specific\x7fvalue"),
	}.Apply(download)
	require.NoError(t, err)
	assert.Equal(t, []string{"provider-specific\x7fvalue"}, download.Headers["Provider-Value"])
}

func TestTransferHeaderCodecPreservesDuplicateValues(t *testing.T) {
	encoded := encodeTransferHeaders(http.Header{
		"X-Provider-Value": {"first", "second"},
		"x-provider-value": {"duplicate"},
	})

	headers := decodeTransferHeaders(encoded)

	assert.ElementsMatch(t, []string{"first", "second", "duplicate"}, headers.Values("X-Provider-Value"))
}
