package syslog

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"time"

	"github.com/ccontavalli/enkit/lib/logger"
	"go.uber.org/zap/zapcore"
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
	name        string
	core        zapcore.Core
	errorOutput zapcore.WriteSyncer
	closers     []io.Closer

	closeOnce sync.Once
	closeDone chan struct{}
	closeErr  error
}

func newLogger(name string, core zapcore.Core, closers []io.Closer) *Logger {
	return &Logger{
		name:        name,
		core:        core,
		errorOutput: zapcore.Lock(os.Stderr),
		closers:     closers,
		closeDone:   make(chan struct{}),
	}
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
	entry := zapcore.Entry{
		Level:      priorityLevel(event.Priority),
		Time:       event.Time,
		LoggerName: l.name,
		Message:    event.Message,
	}
	if checked := l.core.Check(entry, nil); checked != nil {
		checked.ErrorOutput = l.errorOutput
		checked.Write()
	}
}

func (l *Logger) SetOutput(io.Writer) {}

func (l *Logger) Shutdown(ctx context.Context) error {
	l.closeOnce.Do(func() {
		go func() {
			for _, closer := range l.closers {
				l.closeErr = errors.Join(l.closeErr, closer.Close())
			}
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

func priorityLevel(priority logger.Priority) zapcore.Level {
	switch priority {
	case logger.DebugPriority:
		return zapcore.DebugLevel
	case logger.WarnPriority:
		return zapcore.WarnLevel
	case logger.ErrorPriority:
		return zapcore.ErrorLevel
	default:
		return zapcore.InfoLevel
	}
}

func newEvent(priority logger.Priority, format string, args ...interface{}) logger.Event {
	return logger.Event{
		Time:     time.Now(),
		Priority: priority,
		Message:  fmt.Sprintf(format, args...),
	}
}
