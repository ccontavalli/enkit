package async

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ccontavalli/enkit/lib/logger"
	"github.com/ccontavalli/enkit/lib/multierror"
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
	queue              chan logger.ContextRecord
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
		queue:              make(chan logger.ContextRecord, options.queueSize),
		done:               make(chan struct{}),
		dropReportInterval: options.dropReportInterval,
	}
	go log.run()
	return log, nil
}

func (l *Logger) Debugf(format string, args ...interface{}) {
	logger.Logf(l, logger.DebugPriority, format, args...)
}

func (l *Logger) Infof(format string, args ...interface{}) {
	logger.Logf(l, logger.InfoPriority, format, args...)
}

func (l *Logger) Warnf(format string, args ...interface{}) {
	logger.Logf(l, logger.WarnPriority, format, args...)
}

func (l *Logger) Errorf(format string, args ...interface{}) {
	logger.Logf(l, logger.ErrorPriority, format, args...)
}

func (l *Logger) Enabled(ctx context.Context, level slog.Level) bool {
	return l.inner.Enabled(ctx, level)
}

func (l *Logger) Handle(ctx context.Context, record slog.Record) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if !l.Enabled(ctx, record.Level) {
		return nil
	}
	select {
	case l.queue <- logger.ContextRecord{Context: ctx, Record: record.Clone()}:
	default:
		l.dropped.Add(1)
	}
	return nil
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
	failures := multierror.NewBounded()
	defer func() {
		failures.Add(l.inner.Shutdown(context.Background()))
		l.shutdownErr = failures.ErrorOrNil()
		close(l.done)
	}()
	reported := uint64(0)
	lastReport := time.Time{}
	for queued := range l.queue {
		failures.Add(l.inner.Handle(queued.Context, queued.Record))
		reported, lastReport = l.deliverDropped(reported, lastReport)
	}
	l.deliverDropped(reported, lastReport)
}

func (l *Logger) deliverDropped(reported uint64, lastReport time.Time) (uint64, time.Time) {
	current := l.dropped.Load()
	if current == reported || (!lastReport.IsZero() && time.Since(lastReport) < l.dropReportInterval) {
		return reported, lastReport
	}
	logger.Logf(l.inner, logger.WarnPriority, "async logger dropped %d messages because its queue was full", current-reported)
	return current, time.Now()
}
