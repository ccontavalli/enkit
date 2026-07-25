package file

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync"

	"github.com/ccontavalli/enkit/lib/logger"
	"gopkg.in/natefinch/lumberjack.v2"
)

const directoryMode = 0o755

type options struct {
	minimum    logger.Priority
	path       string
	maxSize    int
	maxBackups int
	maxAge     int
	compress   bool
}

func WithMinimum(priority logger.Priority) Modifier {
	return func(options *options) error {
		options.minimum = priority
		return nil
	}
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

func WithPath(path string) Modifier {
	return func(options *options) error {
		options.path = path
		return nil
	}
}

func WithMaxSize(size int) Modifier {
	return func(options *options) error {
		options.maxSize = size
		return nil
	}
}

func WithMaxBackups(backups int) Modifier {
	return func(options *options) error {
		options.maxBackups = backups
		return nil
	}
}

func WithMaxAge(age int) Modifier {
	return func(options *options) error {
		options.maxAge = age
		return nil
	}
}

func WithCompression(enabled bool) Modifier {
	return func(options *options) error {
		options.compress = enabled
		return nil
	}
}

type Logger struct {
	minimum logger.Priority
	handler slog.Handler
	writer  io.Closer

	closeOnce sync.Once
	closeDone chan struct{}
	closeErr  error
}

func New(name string, mods ...Modifier) (*Logger, error) {
	options := &options{
		minimum:    logger.DebugPriority,
		maxSize:    defaultMaxSize,
		maxBackups: defaultMaxBackups,
		compress:   true,
	}
	if err := Modifiers(mods).Apply(options); err != nil {
		return nil, err
	}
	if options.path == "" {
		return nil, fmt.Errorf("file logger path cannot be empty")
	}
	if options.maxSize <= 0 {
		return nil, fmt.Errorf("file logger maximum size must be positive")
	}
	if options.maxBackups < 0 {
		return nil, fmt.Errorf("file logger maximum backups cannot be negative")
	}
	if options.maxAge < 0 {
		return nil, fmt.Errorf("file logger maximum age cannot be negative")
	}
	if err := os.MkdirAll(filepath.Dir(options.path), directoryMode); err != nil {
		return nil, fmt.Errorf("could not create log directory: %w", err)
	}

	writer := &lumberjack.Logger{
		Filename:   options.path,
		MaxSize:    options.maxSize,
		MaxBackups: options.maxBackups,
		MaxAge:     options.maxAge,
		Compress:   options.compress,
	}
	var handler slog.Handler = slog.NewTextHandler(writer, &slog.HandlerOptions{Level: options.minimum})
	if name != "" {
		handler = handler.WithAttrs([]slog.Attr{slog.String("logger", name)})
	}
	return &Logger{
		minimum:   options.minimum,
		handler:   handler,
		writer:    writer,
		closeDone: make(chan struct{}),
	}, nil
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
	return level >= l.minimum && l.handler.Enabled(ctx, level)
}

func (l *Logger) Handle(ctx context.Context, record slog.Record) error {
	if !l.Enabled(ctx, record.Level) {
		return nil
	}
	return l.handler.Handle(ctx, record)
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
