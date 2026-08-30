package blobcli

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"mime"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ccontavalli/enkit/lib/config/blob"
	blobfactory "github.com/ccontavalli/enkit/lib/config/blob/factory"
	"github.com/ccontavalli/enkit/lib/config/memory"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDirectoryBlobCommandsRoundTripLogicalObjects(t *testing.T) {
	sourceDir := t.TempDir()
	restoreDir := t.TempDir()
	copyPayloadDir := t.TempDir()
	copyMetadataDir := t.TempDir()
	archive := filepath.Join(t.TempDir(), "backup.tar")
	key := "folder/item%one"
	payload := "hello blob\n"

	runBlobCommand(t, payload, "put", key,
		"--dst-app=photos",
		"--dst-namespace=originals",
		"--dst-blob-selfserve-payload-config-store-directory-path="+sourceDir,
		"--filename=item.txt",
	)
	assert.FileExists(t, filepath.Join(sourceDir, "photos", "originals", "folder%2Fitem%25one"))

	list := runBlobCommand(t, "", "list",
		"--src-app=photos",
		"--src-namespace=originals",
		"--src-blob-selfserve-payload-config-store-directory-path="+sourceDir,
	)
	assert.Equal(t, key+"\n", list)

	statJSON := runBlobCommand(t, "", "stat", key, "--json",
		"--src-app=photos",
		"--src-namespace=originals",
		"--src-blob-selfserve-payload-config-store-directory-path="+sourceDir,
	)
	var stat statOutput
	require.NoError(t, json.Unmarshal([]byte(statJSON), &stat))
	assert.Equal(t, int64(len(payload)), stat.Size)
	assert.Equal(t, "sha256", stat.ChecksumAlgorithm)
	assert.Equal(t, sha256Base64(payload), stat.Checksum)
	assert.Equal(t, "item.txt", stat.Filename)
	assert.True(t, stat.TransferMetadataAvailable)

	verifyJSON := runBlobCommand(t, "", "verify", key, "--results=jsonl",
		"--src-app=photos",
		"--src-namespace=originals",
		"--src-blob-selfserve-payload-config-store-directory-path="+sourceDir,
	)
	var verification verifyRecord
	require.NoError(t, json.Unmarshal([]byte(verifyJSON), &verification))
	assert.Equal(t, "verified", verification.Status)

	err := runBlobCommandError(t, payload, "put", key,
		"--dst-app=photos",
		"--dst-namespace=originals",
		"--dst-blob-selfserve-payload-config-store-directory-path="+sourceDir,
	)
	assert.ErrorContains(t, err, "use --force")

	runBlobCommand(t, "", "backup", "--output="+archive,
		"--src-app=photos",
		"--src-namespace=originals",
		"--src-blob-selfserve-payload-config-store-directory-path="+sourceDir,
	)
	runBlobCommand(t, "", "restore", "--input="+archive,
		"--dst-app=photos",
		"--dst-namespace=restored",
		"--dst-blob-selfserve-payload-config-store-directory-path="+restoreDir,
	)
	runBlobCommand(t, "", "restore", "--input="+archive,
		"--dst-app=photos",
		"--dst-namespace=restored",
		"--dst-blob-selfserve-payload-config-store-directory-path="+restoreDir,
	)
	got := runBlobCommand(t, "", "get", key, "--output=-",
		"--src-app=photos",
		"--src-namespace=restored",
		"--src-blob-selfserve-payload-config-store-directory-path="+restoreDir,
	)
	assert.Equal(t, payload, got)

	runBlobCommand(t, "", "copy", key,
		"--src-app=photos",
		"--src-namespace=originals",
		"--src-blob-selfserve-payload-config-store-directory-path="+sourceDir,
		"--dst-app=photos",
		"--dst-namespace=converted",
		"--dst-blob-selfserve-layout=sidecar",
		"--dst-blob-selfserve-payload-config-store-directory-path="+copyPayloadDir,
		"--dst-blob-selfserve-metadata-config-store-directory-path="+copyMetadataDir,
	)
	runBlobCommand(t, "", "copy", key,
		"--src-app=photos",
		"--src-namespace=originals",
		"--src-blob-selfserve-payload-config-store-directory-path="+sourceDir,
		"--dst-app=photos",
		"--dst-namespace=converted",
		"--dst-blob-selfserve-layout=sidecar",
		"--dst-blob-selfserve-payload-config-store-directory-path="+copyPayloadDir,
		"--dst-blob-selfserve-metadata-config-store-directory-path="+copyMetadataDir,
	)

	runBlobCommand(t, "changed source", "put", key, "--force",
		"--dst-app=photos",
		"--dst-namespace=originals",
		"--dst-blob-selfserve-payload-config-store-directory-path="+sourceDir,
	)
	runBlobCommandError(t, "", "copy", key,
		"--src-app=photos",
		"--src-namespace=originals",
		"--src-blob-selfserve-payload-config-store-directory-path="+sourceDir,
		"--dst-app=photos",
		"--dst-namespace=converted",
		"--dst-blob-selfserve-layout=sidecar",
		"--dst-blob-selfserve-payload-config-store-directory-path="+copyPayloadDir,
		"--dst-blob-selfserve-metadata-config-store-directory-path="+copyMetadataDir,
	)
	got = runBlobCommand(t, "", "get", key, "--output=-",
		"--src-app=photos",
		"--src-namespace=converted",
		"--src-blob-selfserve-layout=sidecar",
		"--src-blob-selfserve-payload-config-store-directory-path="+copyPayloadDir,
		"--src-blob-selfserve-metadata-config-store-directory-path="+copyMetadataDir,
	)
	assert.Equal(t, payload, got)
}

func TestSameStoreCopyIsIdempotentAndSupportsRenames(t *testing.T) {
	base := t.TempDir()
	runBlobCommand(t, "stream payload", "put", "item",
		"--dst-app=app",
		"--dst-namespace=objects",
		"--dst-blob-selfserve-layout=stream",
		"--dst-blob-selfserve-payload-config-store-directory-path="+base,
	)
	runBlobCommand(t, "", "copy", "item",
		"--src-app=app",
		"--src-namespace=objects",
		"--src-blob-selfserve-layout=stream",
		"--src-blob-selfserve-payload-config-store-directory-path="+base,
		"--dst-app=app",
		"--dst-namespace=objects",
		"--dst-blob-selfserve-layout=stream",
		"--dst-blob-selfserve-payload-config-store-directory-path="+base,
	)
	runBlobCommand(t, "", "copy", "item", "item-copy",
		"--src-app=app",
		"--src-namespace=objects",
		"--src-blob-selfserve-layout=stream",
		"--src-blob-selfserve-payload-config-store-directory-path="+base,
		"--dst-app=app",
		"--dst-namespace=objects",
		"--dst-blob-selfserve-layout=stream",
		"--dst-blob-selfserve-payload-config-store-directory-path="+base,
	)
	got := runBlobCommand(t, "", "get", "item-copy", "--output=-",
		"--src-app=app",
		"--src-namespace=objects",
		"--src-blob-selfserve-layout=stream",
		"--src-blob-selfserve-payload-config-store-directory-path="+base,
	)
	assert.Equal(t, "stream payload", got)
}

func TestStreamLayoutBackupDoesNotRequireStoredChecksums(t *testing.T) {
	source := t.TempDir()
	destination := t.TempDir()
	archive := filepath.Join(t.TempDir(), "backup.tar")
	const payload = "stream payload"

	runBlobCommand(t, payload, "put", "item",
		"--dst-app=app",
		"--dst-namespace=objects",
		"--dst-blob-selfserve-layout=stream",
		"--dst-blob-selfserve-payload-config-store-directory-path="+source,
	)
	runBlobCommand(t, "", "backup", "--output="+archive,
		"--src-app=app",
		"--src-namespace=objects",
		"--src-blob-selfserve-layout=stream",
		"--src-blob-selfserve-payload-config-store-directory-path="+source,
	)
	runBlobCommand(t, "", "restore", "--input="+archive,
		"--dst-app=app",
		"--dst-namespace=objects",
		"--dst-blob-selfserve-payload-config-store-directory-path="+destination,
	)
	got := runBlobCommand(t, "", "get", "item", "--output=-",
		"--src-app=app",
		"--src-namespace=objects",
		"--src-blob-selfserve-payload-config-store-directory-path="+destination,
	)
	assert.Equal(t, payload, got)
}

func TestCopyMultipleInputKeysAndVerifyWalk(t *testing.T) {
	source := t.TempDir()
	destination := t.TempDir()
	payloads := map[string]string{
		"alpha": "first payload",
		"beta":  "second payload",
		"gamma": "third payload",
	}
	for key, payload := range payloads {
		runBlobCommand(t, payload, "put", key,
			"--dst-app=app",
			"--dst-namespace=source",
			"--dst-blob-selfserve-payload-config-store-directory-path="+source,
		)
	}

	keys := []string{"alpha", "beta", "gamma"}
	input := strings.Join(keys, "\n") + "\n"
	copyOutput := runBlobCommand(t, input, "copy",
		"--input=-",
		"--jobs=3",
		"--results=jsonl",
		"--no-progress",
		"--src-app=app",
		"--src-namespace=source",
		"--src-blob-selfserve-payload-config-store-directory-path="+source,
		"--dst-app=app",
		"--dst-namespace=destination",
		"--dst-blob-selfserve-payload-config-store-directory-path="+destination,
	)
	var copied []string
	decoder := json.NewDecoder(strings.NewReader(copyOutput))
	for decoder.More() {
		var record copyRecord
		require.NoError(t, decoder.Decode(&record))
		assert.Equal(t, "copied", record.Status)
		assert.Equal(t, record.Source.Key, record.Destination.Key)
		copied = append(copied, record.Source.Key)
	}
	sort.Strings(copied)
	assert.Equal(t, keys, copied)

	equalOutput := runBlobCommand(t, input, "copy",
		"--input=-",
		"--jobs=2",
		"--results=text",
		"--no-progress",
		"--src-app=app",
		"--src-namespace=source",
		"--src-blob-selfserve-payload-config-store-directory-path="+source,
		"--dst-app=app",
		"--dst-namespace=destination",
		"--dst-blob-selfserve-payload-config-store-directory-path="+destination,
	)
	for _, line := range strings.Split(strings.TrimSpace(equalOutput), "\n") {
		assert.True(t, strings.HasPrefix(line, "equal\t"), line)
	}

	verifyOutput := runBlobCommand(t, "", "verify",
		"--jobs=3",
		"--results=jsonl",
		"--no-progress",
		"--src-app=app",
		"--src-namespace=destination",
		"--src-blob-selfserve-payload-config-store-directory-path="+destination,
	)
	var verified []string
	decoder = json.NewDecoder(strings.NewReader(verifyOutput))
	for decoder.More() {
		var record verifyRecord
		require.NoError(t, decoder.Decode(&record))
		assert.Equal(t, "verified", record.Status)
		verified = append(verified, record.Key)
	}
	sort.Strings(verified)
	assert.Equal(t, keys, verified)

	for key, payload := range payloads {
		got := runBlobCommand(t, "", "get", key, "--output=-",
			"--src-app=app",
			"--src-namespace=destination",
			"--src-blob-selfserve-payload-config-store-directory-path="+destination,
		)
		assert.Equal(t, payload, got)
	}
}

func TestCopyCommandRejectsAmbiguousAndInvalidInputModes(t *testing.T) {
	for _, test := range []struct {
		name string
		args []string
		want string
	}{
		{
			name: "invalid workers",
			args: []string{"copy", "--input=-", "--jobs=0"},
			want: "--jobs must be between 1 and 64",
		},
		{
			name: "ambiguous input",
			args: []string{"copy", "key", "--input=-"},
			want: "exactly once",
		},
		{
			name: "conflicting encodings",
			args: []string{"copy", "--input=-", "--null", "--raw"},
			want: "mutually exclusive",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := runBlobCommandError(t, "", test.args...)
			assert.ErrorContains(t, err, test.want)
		})
	}
}

func TestBackupRestoreStreamsAndComparesExistingObjects(t *testing.T) {
	source := t.TempDir()
	destination := t.TempDir()
	for key, payload := range map[string]string{
		"one": "payload one",
		"two": "payload two",
	} {
		runBlobCommand(t, payload, "put", key,
			"--dst-app=app",
			"--dst-namespace=objects",
			"--dst-blob-selfserve-payload-config-store-directory-path="+source,
			"--content-type=text/plain",
			"--filename="+key+".txt",
		)
	}

	archive := runBlobCommand(t, "", "backup",
		"--output=-",
		"--no-progress",
		"--src-app=app",
		"--src-namespace=objects",
		"--src-blob-selfserve-payload-config-store-directory-path="+source,
	)
	restoreArgs := []string{
		"restore",
		"--input=-",
		"--no-progress",
		"--dst-app=app",
		"--dst-namespace=restored",
		"--dst-blob-selfserve-payload-config-store-directory-path=" + destination,
	}
	runBlobCommand(t, archive, restoreArgs...)
	runBlobCommand(t, archive, append(restoreArgs, "--compare=payload-metadata")...)
	runBlobCommand(t, archive, append(restoreArgs, "--compare=metadata")...)

	runBlobCommand(t, "changed payload", "put", "one", "--force",
		"--dst-app=app",
		"--dst-namespace=restored",
		"--dst-blob-selfserve-payload-config-store-directory-path="+destination,
	)
	err := runBlobCommandError(t, archive, append(restoreArgs, "--compare=payload")...)
	assert.ErrorContains(t, err, `existing destination object "one" differs from archive`)
	assert.Equal(t, "changed payload", runBlobCommand(t, "", "get", "one", "--output=-",
		"--src-app=app",
		"--src-namespace=restored",
		"--src-blob-selfserve-payload-config-store-directory-path="+destination,
	))

	list := strings.Fields(runBlobCommand(t, "", "list",
		"--src-app=app",
		"--src-namespace=restored",
		"--src-blob-selfserve-payload-config-store-directory-path="+destination,
	))
	sort.Strings(list)
	assert.Equal(t, []string{"one", "two"}, list)
}

func TestVerifyReportsCorruptPayloadThroughCommand(t *testing.T) {
	base := t.TempDir()
	runBlobCommand(t, "original payload", "put", "corrupt",
		"--dst-app=app",
		"--dst-namespace=objects",
		"--dst-blob-selfserve-payload-config-store-directory-path="+base,
	)
	path := filepath.Join(base, "app", "objects", "corrupt")
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	data[len(data)-1] ^= 0xff
	require.NoError(t, os.WriteFile(path, data, 0o600))

	cmd := NewCommand()
	var output bytes.Buffer
	cmd.SetIn(strings.NewReader(""))
	cmd.SetOut(&output)
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs([]string{
		"verify", "corrupt",
		"--results=jsonl",
		"--no-progress",
		"--src-app=app",
		"--src-namespace=objects",
		"--src-blob-selfserve-payload-config-store-directory-path=" + base,
	})
	err = cmd.Execute()
	require.Error(t, err)
	assert.ErrorContains(t, err, "verification(s) failed")
	var record verifyRecord
	require.NoError(t, json.Unmarshal(output.Bytes(), &record))
	assert.Equal(t, "checksum_mismatch", record.Status)
}

func TestDeleteCommandRemovesObjectAndReportsMissing(t *testing.T) {
	base := t.TempDir()
	flags := []string{
		"--src-app=app",
		"--src-namespace=objects",
		"--src-blob-selfserve-payload-config-store-directory-path=" + base,
	}
	runBlobCommand(t, "payload", "put", "item",
		"--dst-app=app",
		"--dst-namespace=objects",
		"--dst-blob-selfserve-payload-config-store-directory-path="+base,
	)
	runBlobCommand(t, "", append([]string{"delete", "item"}, flags...)...)
	err := runBlobCommandError(t, "", append([]string{"delete", "item"}, flags...)...)
	assert.ErrorIs(t, err, os.ErrNotExist)
}

func TestFileUploadDownloadStatAndListFormats(t *testing.T) {
	base := t.TempDir()
	input := filepath.Join(t.TempDir(), "payload.txt")
	output := filepath.Join(t.TempDir(), "downloaded.txt")
	const payload = "payload from file\n"
	const key = "line\tkey"
	require.NoError(t, os.WriteFile(input, []byte(payload), 0o600))

	runBlobCommand(t, "", "put", key,
		"--input="+input,
		"--size=18",
		"--last-modified=2026-01-02T03:04:05Z",
		"--content-type=text/plain",
		"--filename=payload.txt",
		"--dst-app=app",
		"--dst-namespace=objects",
		"--dst-blob-selfserve-payload-config-store-directory-path="+base,
	)
	stat := runBlobCommand(t, "", "stat", key,
		"--src-app=app",
		"--src-namespace=objects",
		"--src-blob-selfserve-payload-config-store-directory-path="+base,
	)
	assert.Contains(t, stat, "app/objects/line\tkey")
	assert.Contains(t, stat, "size: 18")
	assert.Contains(t, stat, "last-modified: 2026-01-02T03:04:05Z")
	assert.Contains(t, stat, "content-type: text/plain")
	assert.Contains(t, stat, "filename: payload.txt")

	listArgs := []string{
		"list",
		"--src-app=app",
		"--src-namespace=objects",
		"--src-blob-selfserve-payload-config-store-directory-path=" + base,
	}
	assert.Equal(t, "line\\tkey\n", runBlobCommand(t, "", listArgs...))
	assert.Equal(t, key+"\n", runBlobCommand(t, "", append(listArgs, "--raw")...))
	assert.Equal(t, key+"\x00", runBlobCommand(t, "", append(listArgs, "--null")...))
	var listed objectReference
	require.NoError(t, json.Unmarshal(
		[]byte(runBlobCommand(t, "", append(listArgs, "--json")...)),
		&listed,
	))
	assert.Equal(t, key, listed.Key)

	runBlobCommand(t, "", "get", key,
		"--output="+output,
		"--src-app=app",
		"--src-namespace=objects",
		"--src-blob-selfserve-payload-config-store-directory-path="+base,
	)
	downloaded, err := os.ReadFile(output)
	require.NoError(t, err)
	assert.Equal(t, payload, string(downloaded))
}

func TestS3CommandsRoundTripThroughPresignedURLs(t *testing.T) {
	backend := &fakeS3Backend{objects: map[string]fakeS3Object{}}
	server := httptest.NewServer(backend)
	defer server.Close()
	const payload = "remote payload"

	runBlobCommand(t, payload, "put", "remote",
		"--size=14",
		"--content-type=text/plain",
		"--filename=remote.txt",
		"--dst-blob-backend=s3",
		"--dst-blob-s3-bucket=bucket",
		"--dst-blob-s3-region=us-east-1",
		"--dst-blob-s3-endpoint="+server.URL,
		"--dst-blob-s3-path-style",
		"--dst-blob-s3-access-key=access",
		"--dst-blob-s3-secret-key=secret",
		"--dst-app=app",
		"--dst-namespace=objects",
	)
	sourceFlags := []string{
		"--src-blob-backend=s3",
		"--src-blob-s3-bucket=bucket",
		"--src-blob-s3-region=us-east-1",
		"--src-blob-s3-endpoint=" + server.URL,
		"--src-blob-s3-path-style",
		"--src-blob-s3-access-key=access",
		"--src-blob-s3-secret-key=secret",
		"--src-app=app",
		"--src-namespace=objects",
	}

	assert.Equal(t, "remote\n", runBlobCommand(t, "", append([]string{"list"}, sourceFlags...)...))
	var stat statOutput
	require.NoError(t, json.Unmarshal([]byte(runBlobCommand(
		t,
		"",
		append([]string{"stat", "remote", "--json"}, sourceFlags...)...,
	)), &stat))
	assert.Equal(t, int64(len(payload)), stat.Size)
	assert.Equal(t, "crc64nvme", stat.ChecksumAlgorithm)
	assert.NotEmpty(t, stat.Checksum)

	got := runBlobCommand(t, "", append([]string{"get", "remote", "--output=-"}, sourceFlags...)...)
	assert.Equal(t, payload, got)
	runBlobCommand(t, "", append([]string{"verify", "remote", "--no-progress"}, sourceFlags...)...)
	runBlobCommand(t, "", append([]string{"delete", "remote"}, sourceFlags...)...)
	assert.Empty(t, runBlobCommand(t, "", append([]string{"list"}, sourceFlags...)...))
}

func TestServeClientCommandsRoundTripThroughHTTP(t *testing.T) {
	publicMux := http.NewServeMux()
	var publicRequests atomic.Int32
	var invalidPublicRequests atomic.Int32
	publicServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		publicRequests.Add(1)
		if r.Header.Get("X-Blob-CLI") != "configured" || r.Header.Get("Cookie") != "session=cookie" {
			invalidPublicRequests.Add(1)
		}
		publicMux.ServeHTTP(w, r)
	}))
	defer publicServer.Close()
	privateMux := http.NewServeMux()
	var privateAttempts atomic.Int32
	privateServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if privateAttempts.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		privateMux.ServeHTTP(w, r)
	}))
	defer privateServer.Close()
	baseURL, err := url.Parse(publicServer.URL)
	require.NoError(t, err)
	raw, err := memory.NewMarshal(memory.WithRng(rand.New(rand.NewSource(7))))
	require.NoError(t, err)
	serve, err := blob.BuildServeWorkspace(
		blob.NewHeaderLayoutWorkspace(blob.WrapLoaderWorkspace(raw), nil),
		baseURL,
	)
	require.NoError(t, err)
	defer serve.Close()
	require.NoError(t, serve.RegisterUploadDownload(publicMux.HandleFunc))
	require.NoError(t, serve.RegisterStatListDelete(privateMux.HandleFunc))

	const payload = "served remotely"
	destination := []string{
		"--dst-blob-backend=serveclient",
		"--dst-blob-serveclient-base-url=" + publicServer.URL,
		"--dst-blob-serveclient-stat-list-delete-base-url=" + privateServer.URL,
		"--dst-blob-serveclient-http-header=X-Blob-CLI: configured",
		"--dst-blob-serveclient-http-cookie=session=cookie",
		"--dst-app=app",
		"--dst-namespace=objects",
	}
	source := []string{
		"--src-blob-backend=serveclient",
		"--src-blob-serveclient-base-url=" + publicServer.URL,
		"--src-blob-serveclient-stat-list-delete-base-url=" + privateServer.URL,
		"--src-blob-serveclient-http-retry-at-most=2",
		"--src-blob-serveclient-http-retry-wait=0s",
		"--src-blob-serveclient-http-retry-fuzzy=0s",
		"--src-blob-serveclient-http-header=X-Blob-CLI: configured",
		"--src-blob-serveclient-http-cookie=session=cookie",
		"--src-app=app",
		"--src-namespace=objects",
	}
	runBlobCommand(t, payload, append([]string{"put", "remote", "--size=15"}, destination...)...)
	assert.Equal(t, "remote\n", runBlobCommand(t, "", append([]string{"list"}, source...)...))
	assert.Equal(t, int32(2), privateAttempts.Load())
	assert.Equal(t, payload, runBlobCommand(t, "", append([]string{"get", "remote", "--output=-"}, source...)...))
	runBlobCommand(t, "", append([]string{"delete", "remote"}, source...)...)
	assert.Empty(t, runBlobCommand(t, "", append([]string{"list"}, source...)...))
	assert.GreaterOrEqual(t, publicRequests.Load(), int32(2))
	assert.Zero(t, invalidPublicRequests.Load())
}

func TestCopyInputEscapingAndNULMappings(t *testing.T) {
	var mappings []copyMapping
	require.NoError(t, readTextMappings(
		strings.NewReader(`source\tkey	destination\nkey`+"\n"),
		true,
		false,
		func(mapping copyMapping) error {
			mappings = append(mappings, mapping)
			return nil
		},
	))
	require.Len(t, mappings, 1)
	assert.Equal(t, "source\tkey", mappings[0].source.Key())
	assert.Equal(t, "destination\nkey", mappings[0].destination.Key())

	mappings = nil
	require.NoError(t, readNULMappings(
		strings.NewReader("src\tkey\x00dst\nkey\x00"),
		true,
		func(mapping copyMapping) error {
			mappings = append(mappings, mapping)
			return nil
		},
	))
	require.Len(t, mappings, 1)
	assert.Equal(t, "src\tkey", mappings[0].source.Key())
	assert.Equal(t, "dst\nkey", mappings[0].destination.Key())

	original := "日本語/line\tone\nline\\two"
	decoded, err := unescapeKey(escapeKey(original))
	require.NoError(t, err)
	assert.Equal(t, original, decoded)
}

func TestBackupRejectsOutputInsideSourceScope(t *testing.T) {
	base := t.TempDir()
	runBlobCommand(t, "payload", "put", "item",
		"--dst-app=app",
		"--dst-namespace=objects",
		"--dst-blob-selfserve-payload-config-store-directory-path="+base,
	)
	output := filepath.Join(base, "app", "objects", "backup.tar")
	err := runBlobCommandError(t, "", "backup", "--output="+output,
		"--src-app=app",
		"--src-namespace=objects",
		"--src-blob-selfserve-payload-config-store-directory-path="+base,
	)
	assert.ErrorContains(t, err, "inside the selected source scope")
	assert.NoFileExists(t, output)
}

func TestBackupOverlapUsesScopeCodecNotKeyCodec(t *testing.T) {
	base := t.TempDir()
	output := filepath.Join(base, "app%25name", "objects%25", "backup.tar")
	err := runBlobCommandError(t, "", "backup", "--output="+output,
		"--src-app=app%name",
		"--src-namespace=objects%",
		"--src-blob-key-codec=raw",
		"--src-blob-selfserve-payload-config-store-directory-path="+base,
	)
	assert.ErrorContains(t, err, "inside the selected source scope")
	assert.NoFileExists(t, output)
}

func TestCommandAndServeStoreMetadataCompatibility(t *testing.T) {
	base := t.TempDir()
	runBlobCommand(t, "written offline", "put", "offline",
		"--dst-app=app",
		"--dst-namespace=objects",
		"--dst-blob-selfserve-payload-config-store-directory-path="+base,
		"--content-type=text/plain",
		"--filename=offline.txt",
	)

	mux := http.NewServeMux()
	server := httptest.NewServer(mux)
	defer server.Close()
	flags := blobfactory.DefaultSelfServeFlags()
	flags.BaseURL = server.URL
	flags.StreamStore.StoreType = "directory"
	flags.StreamStore.Directory.Path = base
	workspace, err := blobfactory.NewSelfServeWorkspace(
		rand.New(rand.NewSource(1)),
		mux.HandleFunc,
		blobfactory.FromSelfServeFlags(flags),
	)
	require.NoError(t, err)

	store, err := workspace.Open("app", "objects")
	require.NoError(t, err)
	download, err := store.DownloadURL(blob.Key("offline"))
	require.NoError(t, err)
	response, err := server.Client().Get(download.String())
	require.NoError(t, err)
	body, readErr := io.ReadAll(response.Body)
	require.NoError(t, errors.Join(readErr, response.Body.Close()))
	assert.Equal(t, http.StatusOK, response.StatusCode)
	assert.Equal(t, "written offline", string(body))
	assert.Equal(t, "text/plain", response.Header.Get("Content-Type"))
	assert.Contains(t, response.Header.Get("Content-Disposition"), "offline.txt")

	upload, uploadHeaders, err := store.UploadURL(
		blob.Key("served"),
		blob.WithUploadContentType("application/octet-stream"),
		blob.WithUploadFilename("served.bin"),
	)
	require.NoError(t, err)
	request, err := http.NewRequest(http.MethodPut, upload.String(), strings.NewReader("written through HTTP"))
	require.NoError(t, err)
	request.Header = uploadHeaders
	response, err = server.Client().Do(request)
	require.NoError(t, err)
	require.NoError(t, response.Body.Close())
	assert.Equal(t, http.StatusOK, response.StatusCode)
	require.NoError(t, store.Close())
	require.NoError(t, workspace.Close())

	statJSON := runBlobCommand(t, "", "stat", "served", "--json",
		"--src-app=app",
		"--src-namespace=objects",
		"--src-blob-selfserve-payload-config-store-directory-path="+base,
	)
	var stat statOutput
	require.NoError(t, json.Unmarshal([]byte(statJSON), &stat))
	assert.Equal(t, int64(len("written through HTTP")), stat.Size)
	assert.Equal(t, sha256Base64("written through HTTP"), stat.Checksum)
	assert.Equal(t, "application/octet-stream", stat.ContentType)
	assert.Equal(t, "served.bin", stat.Filename)

	runBlobCommand(t, "", "verify", "served",
		"--src-app=app",
		"--src-namespace=objects",
		"--src-blob-selfserve-payload-config-store-directory-path="+base,
	)
}

func TestRawDirectoryListIsShallow(t *testing.T) {
	base := t.TempDir()
	scope := filepath.Join(base, "app", "namespace")
	require.NoError(t, os.MkdirAll(filepath.Join(scope, "nested"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(scope, "top"), []byte("top"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(scope, "nested", "legacy"), []byte("legacy"), 0o600))

	list := runBlobCommand(t, "", "list",
		"--src-app=app",
		"--src-namespace=namespace",
		"--src-blob-key-codec=raw",
		"--src-blob-selfserve-layout=stream",
		"--src-blob-selfserve-payload-config-store-directory-path="+base,
	)
	assert.Equal(t, "top\n", list)
}

func TestCRC64NVMEKnownVector(t *testing.T) {
	hasher, encode, err := checksumHasher("crc64nvme")
	require.NoError(t, err)
	_, err = hasher.Write([]byte("hello world"))
	require.NoError(t, err)
	assert.Equal(t, "jSnVw/bqjr4=", encode(hasher.Sum(nil)))

	decoded, err := base64.StdEncoding.DecodeString("jSnVw/bqjr4=")
	require.NoError(t, err)
	assert.Equal(t, hasher.Sum(nil), decoded)
}

func TestAddCommandsRegistersOnArbitraryRoot(t *testing.T) {
	root := &cobra.Command{Use: "root"}
	AddCommands(root)
	found, _, err := root.Find([]string{"verify"})
	require.NoError(t, err)
	assert.Equal(t, "verify", found.Name())
}

func sha256Base64(value string) string {
	sum := sha256.Sum256([]byte(value))
	return base64.StdEncoding.EncodeToString(sum[:])
}

func runBlobCommand(t *testing.T, input string, args ...string) string {
	t.Helper()
	cmd := NewCommand()
	var output bytes.Buffer
	var stderr bytes.Buffer
	cmd.SetIn(strings.NewReader(input))
	cmd.SetOut(&output)
	cmd.SetErr(&stderr)
	cmd.SetArgs(args)
	require.NoError(t, cmd.Execute(), "stderr: %s", stderr.String())
	return output.String()
}

func runBlobCommandError(t *testing.T, input string, args ...string) error {
	t.Helper()
	cmd := NewCommand()
	cmd.SetIn(strings.NewReader(input))
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs(args)
	err := cmd.Execute()
	require.Error(t, err)
	return err
}

type fakeS3Object struct {
	payload     []byte
	contentType string
	filename    string
	modified    time.Time
}

type fakeS3Backend struct {
	mu      sync.Mutex
	objects map[string]fakeS3Object
}

func (s *fakeS3Backend) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	if request.Method == http.MethodGet &&
		strings.TrimSuffix(request.URL.Path, "/") == "/bucket" &&
		request.URL.Query().Get("list-type") == "2" {
		s.list(writer, request)
		return
	}
	key, ok := strings.CutPrefix(request.URL.Path, "/bucket/")
	if !ok || key == "" {
		http.Error(writer, "invalid S3 object path", http.StatusBadRequest)
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	switch request.Method {
	case http.MethodPut:
		payload, err := io.ReadAll(request.Body)
		if err != nil {
			http.Error(writer, err.Error(), http.StatusInternalServerError)
			return
		}
		filename := ""
		if disposition := request.Header.Get("Content-Disposition"); disposition != "" {
			_, params, _ := mime.ParseMediaType(disposition)
			filename = params["filename"]
		}
		s.objects[key] = fakeS3Object{
			payload:     payload,
			contentType: request.Header.Get("Content-Type"),
			filename:    filename,
			modified:    time.Now().UTC().Truncate(time.Second),
		}
		writer.WriteHeader(http.StatusOK)
	case http.MethodGet, http.MethodHead:
		object, found := s.objects[key]
		if !found {
			http.Error(writer, "NoSuchKey", http.StatusNotFound)
			return
		}
		s.writeObjectHeaders(writer, object)
		if request.Method == http.MethodGet {
			_, _ = writer.Write(object.payload)
		}
	case http.MethodDelete:
		delete(s.objects, key)
		writer.WriteHeader(http.StatusNoContent)
	default:
		http.Error(writer, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *fakeS3Backend) list(writer http.ResponseWriter, request *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	prefix := request.URL.Query().Get("prefix")
	keys := make([]string, 0, len(s.objects))
	for key := range s.objects {
		if strings.HasPrefix(key, prefix) {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	writer.Header().Set("Content-Type", "application/xml")
	_, _ = fmt.Fprintf(
		writer,
		"<?xml version=\"1.0\" encoding=\"UTF-8\"?><ListBucketResult><Name>bucket</Name><Prefix>%s</Prefix><KeyCount>%d</KeyCount><MaxKeys>1000</MaxKeys><IsTruncated>false</IsTruncated>",
		prefix,
		len(keys),
	)
	for _, key := range keys {
		_, _ = fmt.Fprintf(
			writer,
			"<Contents><Key>%s</Key><Size>%d</Size></Contents>",
			key,
			len(s.objects[key].payload),
		)
	}
	_, _ = io.WriteString(writer, "</ListBucketResult>")
}

func (s *fakeS3Backend) writeObjectHeaders(writer http.ResponseWriter, object fakeS3Object) {
	hasher, encode, _ := checksumHasher("crc64nvme")
	_, _ = hasher.Write(object.payload)
	writer.Header().Set("Content-Length", fmt.Sprint(len(object.payload)))
	writer.Header().Set("Content-Type", object.contentType)
	writer.Header().Set("Last-Modified", object.modified.Format(http.TimeFormat))
	writer.Header().Set("X-Amz-Checksum-Crc64nvme", encode(hasher.Sum(nil)))
	if object.filename != "" {
		writer.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", object.filename))
	}
}
