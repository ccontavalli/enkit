package file

import (
	"context"
	"flag"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ccontavalli/enkit/lib/kflags"
	enkitlogger "github.com/ccontavalli/enkit/lib/logger"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLoggerWritesPlainText(t *testing.T) {
	path := filepath.Join(t.TempDir(), "logs", "app.log")
	log, err := New("test-app", WithPath(path))
	require.NoError(t, err)
	log.Infof("plain 100%% message")
	enkitlogger.ToStructured(log).Info(nil, "structured message", "request", 42)
	require.NoError(t, log.Shutdown(context.Background()))

	content, err := os.ReadFile(path)
	require.NoError(t, err)
	text := string(content)
	assert.Contains(t, text, "INFO")
	assert.Contains(t, text, "test-app")
	assert.Contains(t, text, "plain 100% message")
	assert.Contains(t, text, "request=42")
	assert.False(t, strings.HasPrefix(strings.TrimSpace(text), "{"), "file log is JSON: %q", text)
}

func TestLoggerRotates(t *testing.T) {
	directory := t.TempDir()
	path := filepath.Join(directory, "app.log")
	log, err := New("test", WithPath(path), WithMaxSize(1), WithCompression(false))
	require.NoError(t, err)
	message := strings.Repeat("x", 700*1024)
	log.Infof("%s", message)
	log.Infof("%s", message)
	require.NoError(t, log.Shutdown(context.Background()))

	backups, err := filepath.Glob(filepath.Join(directory, "app-*.log"))
	require.NoError(t, err)
	assert.NotEmpty(t, backups, "file logger did not rotate after exceeding the configured size")
}

func TestNewRejectsInvalidConfiguration(t *testing.T) {
	tests := []Modifier{
		WithPath(""),
		WithMaxSize(0),
		WithMaxBackups(-1),
		WithMaxAge(-1),
	}
	for _, modifier := range tests {
		mods := []Modifier{WithPath(filepath.Join(t.TempDir(), "app.log")), modifier}
		_, err := New("test", mods...)
		assert.Error(t, err)
	}
}

func TestFlagsRegisterFileNames(t *testing.T) {
	set := flag.NewFlagSet("test", flag.ContinueOnError)
	DefaultFlags().Register(&kflags.GoFlagSet{FlagSet: set}, "")
	for _, name := range []string{
		"level",
		"path",
		"max-size",
		"max-backups",
		"max-age",
		"compress",
	} {
		assert.NotNil(t, set.Lookup(name), "flag --%s was not registered", name)
	}
}

func TestFromFlagsAppliesLevel(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.log")
	flags := DefaultFlags()
	flags.Path = path
	flags.Level = "error"
	log, err := New("test", FromFlags(flags))
	require.NoError(t, err)
	log.Infof("hidden")
	log.Errorf("visible")
	require.NoError(t, log.Shutdown(context.Background()))

	content, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.NotContains(t, string(content), "hidden")
	assert.Contains(t, string(content), "visible")
}

func TestLoggerHonorsMinimumBelowDebug(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.log")
	minimum := slog.LevelDebug - 4
	log, err := New("test", WithPath(path), WithMinimum(minimum))
	require.NoError(t, err)
	ctx := context.Background()
	assert.True(t, log.Enabled(ctx, minimum))

	record := slog.NewRecord(time.Now(), minimum, "below debug", 0)
	require.NoError(t, log.Handle(ctx, record))
	require.NoError(t, log.Shutdown(ctx))

	content, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Contains(t, string(content), "below debug")
}
