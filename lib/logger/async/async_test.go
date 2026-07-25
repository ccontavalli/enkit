package async

import (
	"context"
	"errors"
	"flag"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/ccontavalli/enkit/lib/kflags"
	"github.com/ccontavalli/enkit/lib/logger"
	"github.com/ccontavalli/enkit/lib/multierror"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type blockingLogger struct {
	started chan struct{}
	release chan struct{}
	once    sync.Once

	lock        sync.Mutex
	events      []slog.Record
	contexts    []context.Context
	shutdownErr error
}

type transientErrorLogger struct {
	logger.NilLogger
	handleErr   error
	shutdownErr error
	calls       int
	failures    int
}

func (*transientErrorLogger) Enabled(context.Context, slog.Level) bool { return true }

func (l *transientErrorLogger) Handle(context.Context, slog.Record) error {
	l.calls++
	if l.calls <= l.failures {
		return l.handleErr
	}
	return nil
}

func (l *transientErrorLogger) Shutdown(context.Context) error {
	return l.shutdownErr
}

func newBlockingLogger() *blockingLogger {
	return &blockingLogger{
		started: make(chan struct{}),
		release: make(chan struct{}),
	}
}

func (l *blockingLogger) Debugf(format string, args ...interface{}) {
	logger.Logf(l, logger.DebugPriority, format, args...)
}

func (l *blockingLogger) Infof(format string, args ...interface{}) {
	logger.Logf(l, logger.InfoPriority, format, args...)
}

func (l *blockingLogger) Warnf(format string, args ...interface{}) {
	logger.Logf(l, logger.WarnPriority, format, args...)
}

func (l *blockingLogger) Errorf(format string, args ...interface{}) {
	logger.Logf(l, logger.ErrorPriority, format, args...)
}

func (l *blockingLogger) Enabled(context.Context, slog.Level) bool { return true }

func (l *blockingLogger) Handle(ctx context.Context, record slog.Record) error {
	l.once.Do(func() {
		close(l.started)
		<-l.release
	})
	l.lock.Lock()
	defer l.lock.Unlock()
	l.events = append(l.events, record.Clone())
	l.contexts = append(l.contexts, ctx)
	return nil
}

func (l *blockingLogger) SetOutput(io.Writer) {
}

func (l *blockingLogger) Shutdown(context.Context) error {
	return l.shutdownErr
}

func (l *blockingLogger) messages() []string {
	l.lock.Lock()
	defer l.lock.Unlock()
	result := make([]string, 0, len(l.events))
	for _, event := range l.events {
		result = append(result, event.Message)
	}
	return result
}

func TestLoggerDoesNotBlockAndDropsNewest(t *testing.T) {
	destination := newBlockingLogger()
	log, err := New(destination, WithQueueSize(1))
	require.NoError(t, err)

	log.Infof("first")
	<-destination.started
	log.Infof("second")

	returned := make(chan struct{})
	go func() {
		log.Infof("third")
		close(returned)
	}()
	select {
	case <-returned:
	case <-time.After(time.Second):
		require.FailNow(t, "logging blocked when the queue was full")
	}
	assert.Equal(t, uint64(1), log.Dropped())

	close(destination.release)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	require.NoError(t, log.Shutdown(ctx))

	messages := destination.messages()
	require.Len(t, messages, 3)
	assert.Equal(t, "first", messages[0])
	assert.Equal(t, "second", messages[2])
	assert.Contains(t, messages[1], "dropped 1 messages")
}

func TestLoggerRateLimitsDropReports(t *testing.T) {
	destination := newBlockingLogger()
	close(destination.release)
	interval := 20 * time.Millisecond
	log, err := New(destination, WithQueueSize(1), WithDropReportInterval(interval))
	require.NoError(t, err)

	reported := uint64(0)
	lastReport := time.Time{}
	log.dropped.Add(1)
	reported, lastReport = log.deliverDropped(reported, lastReport)
	log.dropped.Add(1)
	reported, lastReport = log.deliverDropped(reported, lastReport)
	assert.Len(t, destination.messages(), 1)
	time.Sleep(interval)
	log.deliverDropped(reported, lastReport)
	assert.Len(t, destination.messages(), 2)
	require.NoError(t, log.Shutdown(context.Background()))
}

func TestLoggerShutdownHonorsContext(t *testing.T) {
	destination := newBlockingLogger()
	log, err := New(destination, WithQueueSize(1))
	require.NoError(t, err)

	log.Infof("blocked")
	<-destination.started

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	assert.ErrorIs(t, log.Shutdown(ctx), context.DeadlineExceeded)

	close(destination.release)
	ctx, cancel = context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	require.NoError(t, log.Shutdown(ctx))
}

func TestLoggerPreservesEventTime(t *testing.T) {
	destination := newBlockingLogger()
	close(destination.release)
	log, err := New(destination, WithQueueSize(1))
	require.NoError(t, err)

	event := slog.NewRecord(
		time.Date(2020, 2, 3, 4, 5, 6, 7, time.UTC),
		logger.InfoPriority,
		"message",
		0,
	)
	event.AddAttrs(slog.String("request", "value"))
	require.NoError(t, log.Handle(nil, event))
	require.NoError(t, log.Shutdown(context.Background()))

	destination.lock.Lock()
	defer destination.lock.Unlock()
	require.Len(t, destination.events, 1)
	require.Len(t, destination.contexts, 1)
	assert.NotNil(t, destination.contexts[0])
	assert.Equal(t, event.Time, destination.events[0].Time)
	attrs := map[string]string{}
	destination.events[0].Attrs(func(attr slog.Attr) bool {
		attrs[attr.Key] = attr.Value.String()
		return true
	})
	assert.Equal(t, "value", attrs["request"])
}

func TestNewRejectsInvalidConfiguration(t *testing.T) {
	_, err := New(nil)
	assert.Error(t, err)
	_, err = New(logger.Nil, WithQueueSize(0))
	assert.Error(t, err)
	_, err = New(logger.Nil, WithDropReportInterval(0))
	assert.Error(t, err)
	flags := DefaultFlags()
	flags.QueueSize = 0
	_, err = New(logger.Nil, FromFlags(flags))
	assert.Error(t, err)
}

func TestFlagsRegisterAsyncNames(t *testing.T) {
	set := flag.NewFlagSet("test", flag.ContinueOnError)
	DefaultFlags().Register(&kflags.GoFlagSet{FlagSet: set}, "")
	for _, name := range []string{
		"queue-size",
		"drop-report-interval",
	} {
		assert.NotNil(t, set.Lookup(name), "flag --%s was not registered", name)
	}
}

func TestLoggerShutsDownDestination(t *testing.T) {
	destination := newBlockingLogger()
	close(destination.release)
	destination.shutdownErr = errors.New("shutdown failed")
	log, err := New(destination, WithQueueSize(1))
	require.NoError(t, err)

	assert.ErrorIs(t, log.Shutdown(context.Background()), destination.shutdownErr)
}

func TestLoggerDoesNotWrapErrorForSuccessfulRecords(t *testing.T) {
	destination := &transientErrorLogger{
		handleErr: errors.New("transient failure"),
		failures:  1,
	}
	const records = 64
	log, err := New(destination, WithQueueSize(records))
	require.NoError(t, err)

	for range records {
		log.Infof("message")
	}
	shutdownErr := log.Shutdown(context.Background())
	require.ErrorIs(t, shutdownErr, destination.handleErr)
	assert.Zero(t, log.Dropped())

	summary, ok := shutdownErr.(*multierror.Bounded)
	require.True(t, ok)
	assert.Equal(t, uint64(1), summary.Count())
}

func TestLoggerCollectsHandleAndShutdownErrorsTogether(t *testing.T) {
	destination := &transientErrorLogger{
		handleErr:   errors.New("handle failure"),
		shutdownErr: errors.New("shutdown failure"),
		failures:    1,
	}
	log, err := New(destination, WithQueueSize(1))
	require.NoError(t, err)

	log.Infof("message")
	shutdownErr := log.Shutdown(context.Background())
	require.ErrorIs(t, shutdownErr, destination.handleErr)
	require.ErrorIs(t, shutdownErr, destination.shutdownErr)

	summary, ok := shutdownErr.(*multierror.Bounded)
	require.True(t, ok)
	assert.Equal(t, uint64(2), summary.Count())
}

func TestLoggerBoundsPersistentSinkErrors(t *testing.T) {
	const records = 1024
	destination := &transientErrorLogger{
		handleErr: errors.New("persistent failure"),
		failures:  records,
	}
	log, err := New(destination, WithQueueSize(records))
	require.NoError(t, err)

	for range records {
		log.Infof("message")
	}
	shutdownErr := log.Shutdown(context.Background())
	require.ErrorIs(t, shutdownErr, destination.handleErr)
	assert.Zero(t, log.Dropped())

	summary, ok := shutdownErr.(*multierror.Bounded)
	require.True(t, ok)
	assert.Equal(t, uint64(records), summary.Count())
	retained := 0
	summary.Visit(func(err error, _ multierror.Position) bool {
		assert.ErrorIs(t, err, destination.handleErr)
		retained++
		return false
	})
	assert.Equal(t, 10, retained)
	assert.Contains(t, summary.Error(), "... 1014 errors omitted ...")
}
