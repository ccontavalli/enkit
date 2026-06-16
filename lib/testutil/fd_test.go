package testutil

import (
	"os"
	"os/exec"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var leakedFD *os.File

func TestCheckNoFDLeaksAllowsClosedFDs(t *testing.T) {
	CheckNoFDLeaks(t)

	file, err := os.Open("/dev/null")
	require.NoError(t, err)
	require.NoError(t, file.Close())
}

func TestCheckNoFDLeaksDetectsLeaks(t *testing.T) {
	if _, err := openFDCount(); err != nil {
		t.Skipf("file descriptor leak check unavailable: %v", err)
	}

	cmd := exec.Command(os.Args[0], "-test.run=^TestCheckNoFDLeaksHelper$")
	cmd.Env = append(os.Environ(), "TESTUTIL_FD_LEAK_HELPER=1")
	output, err := cmd.CombinedOutput()

	require.Error(t, err, "helper test should fail after leaking an fd")
	text := string(output)
	assert.Contains(t, text, "file descriptor leak")
	assert.Contains(t, text, "started with")
	assert.Contains(t, text, "finished with")
}

func TestCheckNoFDLeaksHelper(t *testing.T) {
	if os.Getenv("TESTUTIL_FD_LEAK_HELPER") != "1" {
		return
	}

	CheckNoFDLeaks(t)
	var err error
	leakedFD, err = os.Open("/dev/null")
	require.NoError(t, err)
}
