package client

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBaseFlagsInitializesLoggerOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.log")
	flags := DefaultBaseFlags("test", "test")
	flags.File.Path = path
	flags.Console.Level = "error"
	flags.Syslog.Level = "error"
	flags.Log.Infof("startup message")

	require.NoError(t, flags.Init())
	active := flags.Log.Logger
	assert.Error(t, flags.Init())
	assert.Same(t, active, flags.Log.Logger)

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	require.NoError(t, flags.Log.Shutdown(ctx))
	content, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Contains(t, string(content), "startup message")
}
