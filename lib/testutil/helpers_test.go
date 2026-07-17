package testutil

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTempDirUsesBazelTestTmpdir(t *testing.T) {
	root := t.TempDir()
	t.Setenv("TEST_TMPDIR", root)

	var dir string
	t.Run("create", func(t *testing.T) {
		dir = TempDir(t)
		require.Equal(t, root, filepath.Dir(dir))
	})

	_, err := os.Stat(dir)
	require.ErrorIs(t, err, fs.ErrNotExist)
}
