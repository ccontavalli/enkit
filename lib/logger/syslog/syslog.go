package syslog

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"

	"github.com/ccontavalli/enkit/lib/logger"
)

var ErrUnsupported = errors.New("syslog is not supported on this platform")

type options struct {
	minimum logger.Priority
}

type Modifier func(*options) error

type Modifiers []Modifier

func WithMinimum(priority logger.Priority) Modifier {
	return func(options *options) error {
		options.minimum = priority
		return nil
	}
}

func (mods Modifiers) Apply(options *options) error {
	for _, modifier := range mods {
		if err := modifier(options); err != nil {
			return err
		}
	}
	return nil
}

type Logger struct {
	minimum logger.Priority
	writer  priorityWriter

	closeOnce sync.Once
	closeDone chan struct{}
	closeErr  error
}

type priorityWriter interface {
	Debug(string) error
	Info(string) error
	Warning(string) error
	Err(string) error
	Close() error
}

func newLogger(minimum logger.Priority, writer priorityWriter) *Logger {
	return &Logger{
		minimum:   minimum,
		writer:    writer,
		closeDone: make(chan struct{}),
	}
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

func (l *Logger) Enabled(_ context.Context, level slog.Level) bool {
	return level >= l.minimum
}

func (l *Logger) Handle(_ context.Context, record slog.Record) error {
	if record.Level < l.minimum {
		return nil
	}
	message := logger.FormatTextRecord(record)
	switch {
	case record.Level <= logger.DebugPriority:
		return l.writer.Debug(message)
	case record.Level < logger.WarnPriority:
		return l.writer.Info(message)
	case record.Level < logger.ErrorPriority:
		return l.writer.Warning(message)
	default:
		return l.writer.Err(message)
	}
}

func (l *Logger) SetOutput(io.Writer) {}

func (l *Logger) Shutdown(ctx context.Context) error {
	l.closeOnce.Do(func() {
		go func() {
			l.closeErr = l.writer.Close()
			close(l.closeDone)
		}()
	})
	select {
	case <-l.closeDone:
		return l.closeErr
	case <-ctx.Done():
		return ctx.Err()
	}
}
