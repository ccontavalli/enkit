package testutil

import (
	"fmt"
	"os"
	"testing"

	"github.com/bazelbuild/rules_go/go/tools/bazel"
	"github.com/stretchr/testify/require"
)

// TempDir creates a temporary directory in the test runner's designated
// scratch space and removes it when the test completes.
func TempDir(t testing.TB) string {
	t.Helper()

	root := os.Getenv("TEST_TMPDIR")
	if root == "" {
		return t.TempDir()
	}

	dir, err := os.MkdirTemp(root, "enkit-test-*")
	require.NoErrorf(t, err, "create temporary directory in %q", root)
	t.Cleanup(func() {
		require.NoErrorf(t, os.RemoveAll(dir),
			"remove temporary directory %q", dir)
	})
	return dir
}

func MustRunfile(path string) string {
	p, err := bazel.Runfile(path)
	if err != nil {
		panic(fmt.Sprintf("unable to find runfile %q: %v", path, err))
	}
	return p
}
