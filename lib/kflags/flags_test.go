package kflags

import (
	"bytes"
	"flag"
	"os"
	"path/filepath"
	"testing"

	"github.com/ccontavalli/enkit/lib/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func writeTestFile(t *testing.T, contents string) string {
	t.Helper()

	path := filepath.Join(testutil.TempDir(t), "testfile")
	require.NoError(t, os.WriteFile(path, []byte(contents), 0600))
	return path
}

// Verifies flag registration and help screen.
func TestBinaryFileRendering(t *testing.T) {
	fs := flag.NewFlagSet("test", flag.ContinueOnError)

	dest := []byte{}
	fs.Var(NewByteFileFlag(&dest, ""), "file", "loads a file")
	err := fs.Parse([]string{})
	assert.Nil(t, err)
	assert.Equal(t, []byte{}, dest)

	buffer := bytes.Buffer{}
	fs.SetOutput(&buffer)
	fs.PrintDefaults()

	assert.Equal(t, "  -file value\n    \tloads a file\n", buffer.String())
	buffer.Reset()

	fs = flag.NewFlagSet("test", flag.ContinueOnError)
	fs.SetOutput(&buffer)
	fs.Var(NewByteFileFlag(&dest, "/tmp/test"), "file", "loads a file")
	fs.PrintDefaults()

	assert.Equal(t, "  -file value\n    \tloads a file (default /tmp/test)\n", buffer.String())
	buffer.Reset()
}

// Test that actually causes the flag to attempt to read a file.
func TestBinaryFileRead(t *testing.T) {
	quote := "An ounce of action is worth a ton of theory."
	fpath := writeTestFile(t, quote)

	dest := []byte{}
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	fs.Var(NewByteFileFlag(&dest, "/tmp/test"), "file", "loads a file")
	err := fs.Parse([]string{"-file", "/does/not/exist/for/sure00000"})
	assert.NotNil(t, err)

	fs = flag.NewFlagSet("test", flag.ContinueOnError)
	fs.Var(NewByteFileFlag(&dest, "/tmp/test"), "file", "loads a file")
	err = fs.Parse([]string{"-file", fpath})
	assert.Nil(t, err)
	assert.Equal(t, []byte(quote), dest)
}

func TestBinaryFileDefault(t *testing.T) {
	quote := "Those who do not move, do not notice their chains."
	fpath := writeTestFile(t, quote)

	dest := []byte{}
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	fs.Var(NewByteFileFlag(&dest, fpath), "file", "loads a file")
	err := fs.Parse([]string{})
	assert.Nil(t, err)
	assert.Equal(t, []byte(quote), dest)
}

func TestBinaryFilePreservesDefaultContent(t *testing.T) {
	dest := []byte("embedded content")
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	fs.Var(NewByteFileFlag(&dest, ""), "file", "loads a file")

	err := fs.Parse([]string{})

	assert.Nil(t, err)
	assert.Equal(t, []byte("embedded content"), dest)
}

func TestBinaryFileDefaultFileOverridesDefaultContent(t *testing.T) {
	quote := "The philosophers have only interpreted the world."
	fpath := writeTestFile(t, quote)

	dest := []byte("embedded content")
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	fs.Var(NewByteFileFlag(&dest, fpath), "file", "loads a file")
	err := fs.Parse([]string{})

	assert.Nil(t, err)
	assert.Equal(t, []byte(quote), dest)
}

func TestBinaryFileSetContentOverridesDefaultContent(t *testing.T) {
	dest := []byte("embedded content")
	flag := NewByteFileFlag(&dest, "")

	err := flag.SetContent("asset-key", []byte("asset content"))

	assert.Nil(t, err)
	assert.Equal(t, []byte("asset content"), dest)
	assert.Equal(t, "asset-key", flag.String())
}
