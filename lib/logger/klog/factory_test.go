package klog

import (
	"context"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ccontavalli/enkit/lib/kflags"
	"github.com/ccontavalli/enkit/lib/logger"
	logasync "github.com/ccontavalli/enkit/lib/logger/async"
	logfile "github.com/ccontavalli/enkit/lib/logger/file"
	logsyslog "github.com/ccontavalli/enkit/lib/logger/syslog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type countingStringer struct {
	calls int
}

func (s *countingStringer) String() string {
	s.calls++
	return "formatted"
}

func TestFileLoggerWritesPlainTextAndFiltersLevels(t *testing.T) {
	path := filepath.Join(t.TempDir(), "logs", "app.log")
	flags := DefaultFlags()
	flags.File.Path = path
	flags.Console.Level = "error"
	flags.Syslog.Level = "error"

	log, err := New("test-app", FromFlags(flags))
	require.NoError(t, err)
	log.Debugf("hidden")
	log.Infof("plain 100%% message")
	require.NoError(t, log.Shutdown(context.Background()))

	content, err := os.ReadFile(path)
	require.NoError(t, err)
	text := string(content)
	assert.NotContains(t, text, "hidden")
	assert.Contains(t, text, "INFO")
	assert.Contains(t, text, "test-app")
	assert.Contains(t, text, "plain 100% message")
	assert.False(t, strings.HasPrefix(strings.TrimSpace(text), "{"), "file log is JSON: %q", text)
}

func TestFromFlagsValidatesAsyncConfiguration(t *testing.T) {
	tests := []struct {
		name   string
		change func(*Flags)
	}{
		{
			name: "unknown sink",
			change: func(flags *Flags) {
				flags.AsyncSinks = []string{"database"}
			},
		},
		{
			name: "empty level",
			change: func(flags *Flags) {
				flags.Console.Level = ""
			},
		},
		{
			name: "invalid rotation size",
			change: func(flags *Flags) {
				flags.File.Path = filepath.Join(t.TempDir(), "app.log")
				flags.File.MaxSize = 0
			},
		},
		{
			name: "negative verbosity",
			change: func(flags *Flags) {
				flags.Verbosity = -1
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			flags := DefaultFlags()
			test.change(flags)
			_, err := New("test", FromFlags(flags))
			assert.Error(t, err)
		})
	}
}

func TestAsyncSinkSelection(t *testing.T) {
	flags := DefaultFlags()
	flags.File.Path = filepath.Join(t.TempDir(), "app.log")
	flags.AsyncSinks = []string{"console,file"}
	configured := &options{}
	require.NoError(t, FromFlags(flags)(configured))
	assert.True(t, configured.async[asyncSinkConsole])
	assert.True(t, configured.async[asyncSinkFile])
	assert.False(t, configured.async[asyncSinkSyslog])
	log, err := New("test", FromFlags(flags))
	require.NoError(t, err)
	require.NoError(t, log.Shutdown(context.Background()))
}

func TestAsyncNoneDisablesWrappers(t *testing.T) {
	flags := DefaultFlags()
	flags.File.Path = filepath.Join(t.TempDir(), "app.log")
	flags.AsyncSinks = []string{"none"}
	configured := &options{}
	require.NoError(t, FromFlags(flags)(configured))
	assert.Empty(t, configured.async)
	log, err := New("test", FromFlags(flags))
	require.NoError(t, err)
	require.NoError(t, log.Shutdown(context.Background()))
}

func TestDisabledMessagesAreNotFormatted(t *testing.T) {
	flags := DefaultFlags()
	flags.Console.Level = "error"
	flags.Syslog.Level = "error"
	flags.File.Level = "error"

	log, err := New("test", FromFlags(flags))
	require.NoError(t, err)
	t.Cleanup(func() {
		assert.NoError(t, log.Shutdown(context.Background()))
	})

	value := &countingStringer{}
	log.Debugf("%s", value)
	assert.Zero(t, value.calls)
}

func TestVerbosityIsFactoryPolicyAndQuietWins(t *testing.T) {
	flags := DefaultFlags()
	flags.Console.Level = "warn"
	flags.Syslog.Level = "warn"
	flags.File.Level = "warn"
	flags.Verbosity = 1

	configured := &options{}
	require.NoError(t, FromFlags(flags)(configured))
	assert.Equal(t, logger.InfoPriority, configured.minConsole)
	assert.Equal(t, logger.InfoPriority, configured.minSyslog)
	assert.Equal(t, logger.InfoPriority, configured.minFile)

	flags.Console.Quiet = true
	require.NoError(t, FromFlags(flags)(configured))
	assert.Equal(t, logger.ErrorPriority, configured.minConsole)
}

func TestFilePathFailureHappensBeforeSinkConstruction(t *testing.T) {
	parent := filepath.Join(t.TempDir(), "not-a-directory")
	require.NoError(t, os.WriteFile(parent, []byte("file"), 0o600))
	flags := DefaultFlags()
	flags.File.Path = filepath.Join(parent, "app.log")

	_, err := New("test", FromFlags(flags))
	require.Error(t, err)
	assert.ErrorContains(t, err, "log directory")
}

func TestFileOptionsOverrideFlagOptionsInApplicationOrder(t *testing.T) {
	original := filepath.Join(t.TempDir(), "original.log")
	override := filepath.Join(t.TempDir(), "override.log")
	flags := DefaultFlags()
	flags.File.Path = original
	flags.Console.Level = "error"
	flags.Syslog.Level = "error"

	log, err := New("test", FromFlags(flags), WithFileOptions(logfile.WithPath(override)))
	require.NoError(t, err)
	log.Infof("message")
	require.NoError(t, log.Shutdown(context.Background()))
	_, err = os.Stat(override)
	require.NoError(t, err)
	_, err = os.Stat(original)
	assert.True(t, os.IsNotExist(err), "flag log path unexpectedly used: %v", err)
}

func TestAsyncOptionsOverrideFlagOptionsInApplicationOrder(t *testing.T) {
	flags := DefaultFlags()
	flags.File.Path = filepath.Join(t.TempDir(), "app.log")
	flags.Async.QueueSize = 0

	log, err := New("test", FromFlags(flags), WithAsyncOptions(logasync.WithQueueSize(1)))
	require.NoError(t, err)
	require.NoError(t, log.Shutdown(context.Background()))
}

func TestFlagsRegisterCanonicalSinkNamespaces(t *testing.T) {
	set := flag.NewFlagSet("test", flag.ContinueOnError)
	DefaultFlags().Register(&kflags.GoFlagSet{FlagSet: set}, "")
	for _, name := range []string{
		"log-console-level",
		"log-console-quiet",
		"log-file-level",
		"log-file-path",
		"log-file-max-size",
		"log-async",
		"log-async-queue-size",
	} {
		assert.NotNil(t, set.Lookup(name), "flag --%s was not registered", name)
	}
	if logsyslog.Supported {
		assert.NotNil(t, set.Lookup("log-syslog-level"))
	}
	for _, old := range []string{"loglevel-console", "loglevel-file", "loglevel-syslog", "log-file", "quiet"} {
		assert.Nil(t, set.Lookup(old), "legacy flag --%s unexpectedly registered", old)
	}
}
