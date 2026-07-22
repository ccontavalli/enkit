package async

import (
	"context"
	"errors"
	"flag"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/ccontavalli/enkit/lib/kflags"
	"github.com/ccontavalli/enkit/lib/logger"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type blockingLogger struct {
	started chan struct{}
	release chan struct{}
	once    sync.Once

	lock        sync.Mutex
	events      []logger.Event
	shutdownErr error
}

func newBlockingLogger() *blockingLogger {
	return &blockingLogger{
		started: make(chan struct{}),
		release: make(chan struct{}),
	}
}

func (l *blockingLogger) Debugf(format string, args ...interface{}) {
	l.LogEvent(newEvent(logger.DebugPriority, format, args...))
}

func (l *blockingLogger) Infof(format string, args ...interface{}) {
	l.LogEvent(newEvent(logger.InfoPriority, format, args...))
}

func (l *blockingLogger) Warnf(format string, args ...interface{}) {
	l.LogEvent(newEvent(logger.WarnPriority, format, args...))
}

func (l *blockingLogger) Errorf(format string, args ...interface{}) {
	l.LogEvent(newEvent(logger.ErrorPriority, format, args...))
}

func (l *blockingLogger) LogEvent(event logger.Event) {
	l.once.Do(func() {
		close(l.started)
		<-l.release
	})
	l.lock.Lock()
	defer l.lock.Unlock()
	l.events = append(l.events, event)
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

	event := logger.Event{
		Time:     time.Date(2020, 2, 3, 4, 5, 6, 7, time.UTC),
		Priority: logger.InfoPriority,
		Message:  "message",
	}
	log.LogEvent(event)
	require.NoError(t, log.Shutdown(context.Background()))

	destination.lock.Lock()
	defer destination.lock.Unlock()
	require.Len(t, destination.events, 1)
	assert.Equal(t, event.Time, destination.events[0].Time)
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
