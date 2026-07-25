package tee

import (
	"context"
	"errors"
	"io"
	"log/slog"

	"github.com/ccontavalli/enkit/lib/logger"
)

// Logger forwards each operation to all of its downstream loggers.
type Logger struct {
	loggers []logger.Logger
}

func New(loggers ...logger.Logger) logger.Logger {
	filtered := make([]logger.Logger, 0, len(loggers))
	for _, log := range loggers {
		if log != nil {
			filtered = append(filtered, log)
		}
	}
	switch len(filtered) {
	case 0:
		return logger.Nil
	case 1:
		return filtered[0]
	default:
		return &Logger{loggers: filtered}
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

func (l *Logger) Enabled(ctx context.Context, level slog.Level) bool {
	for _, log := range l.loggers {
		if log.Enabled(ctx, level) {
			return true
		}
	}
	return false
}

func (l *Logger) Handle(ctx context.Context, record slog.Record) error {
	var err error
	for _, log := range l.loggers {
		if log.Enabled(ctx, record.Level) {
			err = errors.Join(err, log.Handle(ctx, record.Clone()))
		}
	}
	return err
}

func (l *Logger) SetOutput(writer io.Writer) {
	l.forward(func(log logger.Logger) { log.SetOutput(writer) })
}

func (l *Logger) Shutdown(ctx context.Context) error {
	// Start every child before waiting so a blocked sink cannot prevent its
	// peers from beginning their own drain.
	results := make(chan error, len(l.loggers))
	for _, log := range l.loggers {
		go func() {
			results <- log.Shutdown(ctx)
		}()
	}

	var err error
	for range l.loggers {
		select {
		case shutdownErr := <-results:
			err = errors.Join(err, shutdownErr)
		case <-ctx.Done():
			return errors.Join(err, ctx.Err())
		}
	}
	return err
}

func (l *Logger) forward(fn func(logger.Logger)) {
	for _, log := range l.loggers {
		fn(log)
	}
}
