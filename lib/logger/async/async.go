package async

import (
	"context"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ccontavalli/enkit/lib/logger"
)

type options struct {
	queueSize          int
	dropReportInterval time.Duration
}

type Modifier func(*options) error

type Modifiers []Modifier

func (mods Modifiers) Apply(options *options) error {
	for _, modifier := range mods {
		if err := modifier(options); err != nil {
			return err
		}
	}
	return nil
}

func WithQueueSize(size int) Modifier {
	return func(options *options) error {
		options.queueSize = size
		return nil
	}
}

func WithDropReportInterval(interval time.Duration) Modifier {
	return func(options *options) error {
		options.dropReportInterval = interval
		return nil
	}
}

// Logger forwards accepted events from a bounded in-memory queue. Each
// instance owns one queue and one worker. Logging never waits for the
// downstream logger; events are dropped when the queue is full, and Dropped
// reports their count. Logging after shutdown begins is invalid.
type Logger struct {
	inner              logger.Logger
	queue              chan logger.Event
	done               chan struct{}
	dropReportInterval time.Duration

	stopOnce    sync.Once
	dropped     atomic.Uint64
	shutdownErr error
}

func New(inner logger.Logger, mods ...Modifier) (*Logger, error) {
	if inner == nil {
		return nil, fmt.Errorf("async logger requires a downstream logger")
	}
	options := &options{
		queueSize:          defaultQueueSize,
		dropReportInterval: defaultDropReportInterval,
	}
	if err := Modifiers(mods).Apply(options); err != nil {
		return nil, err
	}
	if options.queueSize <= 0 {
		return nil, fmt.Errorf("async logger queue size must be positive")
	}
	if options.dropReportInterval <= 0 {
		return nil, fmt.Errorf("async logger drop report interval must be positive")
	}
	log := &Logger{
		inner:              inner,
		queue:              make(chan logger.Event, options.queueSize),
		done:               make(chan struct{}),
		dropReportInterval: options.dropReportInterval,
	}
	go log.run()
	return log, nil
}

func (l *Logger) Debugf(format string, args ...interface{}) {
	l.LogEvent(newEvent(logger.DebugPriority, format, args...))
}

func (l *Logger) Infof(format string, args ...interface{}) {
	l.LogEvent(newEvent(logger.InfoPriority, format, args...))
}

func (l *Logger) Warnf(format string, args ...interface{}) {
	l.LogEvent(newEvent(logger.WarnPriority, format, args...))
}

func (l *Logger) Errorf(format string, args ...interface{}) {
	l.LogEvent(newEvent(logger.ErrorPriority, format, args...))
}

func (l *Logger) LogEvent(event logger.Event) {
	select {
	case l.queue <- event:
	default:
		l.dropped.Add(1)
	}
}

// SetOutput is a synchronous configuration operation. Logging calls remain
// asynchronous and non-blocking.
func (l *Logger) SetOutput(writer io.Writer) {
	l.inner.SetOutput(writer)
}

func (l *Logger) Dropped() uint64 {
	return l.dropped.Load()
}

// Shutdown stops accepting events and waits for the queue to drain. A context
// error stops waiting but does not cancel the worker or its downstream write.
func (l *Logger) Shutdown(ctx context.Context) error {
	l.stopOnce.Do(func() {
		close(l.queue)
	})
	select {
	case <-l.done:
		return l.shutdownErr
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (l *Logger) run() {
	defer func() {
		l.shutdownErr = l.inner.Shutdown(context.Background())
		close(l.done)
	}()
	reported := uint64(0)
	lastReport := time.Time{}
	for event := range l.queue {
		l.inner.LogEvent(event)
		reported, lastReport = l.deliverDropped(reported, lastReport)
	}
	l.deliverDropped(reported, lastReport)
}

func (l *Logger) deliverDropped(reported uint64, lastReport time.Time) (uint64, time.Time) {
	current := l.dropped.Load()
	if current == reported || (!lastReport.IsZero() && time.Since(lastReport) < l.dropReportInterval) {
		return reported, lastReport
	}
	l.inner.Warnf("async logger dropped %d messages because its queue was full", current-reported)
	return current, time.Now()
}

func newEvent(priority logger.Priority, format string, args ...interface{}) logger.Event {
	return logger.Event{
		Time:     time.Now(),
		Priority: priority,
		Message:  fmt.Sprintf(format, args...),
	}
}
