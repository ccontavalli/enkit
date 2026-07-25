package syslog

import (
	"context"
	"flag"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/ccontavalli/enkit/lib/kflags"
	"github.com/ccontavalli/enkit/lib/logger"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFlagsUseCallerNamespace(t *testing.T) {
	set := flag.NewFlagSet("test", flag.ContinueOnError)
	DefaultFlags().Register(&kflags.GoFlagSet{FlagSet: set}, "")
	if Supported {
		assert.NotNil(t, set.Lookup("level"))
	} else {
		assert.Nil(t, set.Lookup("level"))
	}
	assert.Nil(t, set.Lookup("syslog-level"))
}

type blockingCloser struct {
	started chan struct{}
	release chan struct{}
	once    sync.Once
	closes  int
}

func (c *blockingCloser) Close() error {
	c.once.Do(func() {
		close(c.started)
		<-c.release
		c.closes++
	})
	return nil
}

func (c *blockingCloser) Debug(string) error   { return nil }
func (c *blockingCloser) Info(string) error    { return nil }
func (c *blockingCloser) Warning(string) error { return nil }
func (c *blockingCloser) Err(string) error     { return nil }

func TestShutdownHonorsContextAndClosesOnce(t *testing.T) {
	closer := &blockingCloser{
		started: make(chan struct{}),
		release: make(chan struct{}),
	}
	log := newLogger(logger.DebugPriority, closer)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	assert.ErrorIs(t, log.Shutdown(ctx), context.DeadlineExceeded)
	close(closer.release)
	require.NoError(t, log.Shutdown(context.Background()))
	assert.Equal(t, 1, closer.closes)
}

type recordingWriter struct {
	warnings []string
}

func (w *recordingWriter) Debug(string) error { return nil }
func (w *recordingWriter) Info(string) error  { return nil }
func (w *recordingWriter) Warning(message string) error {
	w.warnings = append(w.warnings, message)
	return nil
}
func (w *recordingWriter) Err(string) error { return nil }
func (w *recordingWriter) Close() error     { return nil }

func TestLoggerWritesPlainStructuredRecords(t *testing.T) {
	writer := &recordingWriter{}
	log := newLogger(logger.DebugPriority, writer)
	record := slog.NewRecord(time.Date(2020, 2, 3, 4, 5, 6, 7, time.UTC), slog.LevelWarn, "message", 0)
	record.AddAttrs(
		slog.Int("request", 42),
		slog.Group("detail", slog.Bool("cached", true)),
	)
	require.NoError(t, log.Handle(context.Background(), record))
	require.Len(t, writer.warnings, 1)
	assert.Equal(t, `message "request"="42" "detail.cached"="true"`, writer.warnings[0])
}
