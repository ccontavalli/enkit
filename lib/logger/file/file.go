package file

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/ccontavalli/enkit/lib/logger"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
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
	name        string
	minimum     logger.Priority
	core        zapcore.Core
	errorOutput zapcore.WriteSyncer
	writer      io.Closer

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
	encoderConfig := zap.NewDevelopmentEncoderConfig()
	encoderConfig.EncodeTime = zapcore.ISO8601TimeEncoder
	encoder := zapcore.NewConsoleEncoder(encoderConfig)
	return &Logger{
		name:        name,
		minimum:     options.minimum,
		core:        zapcore.NewCore(encoder, zapcore.AddSync(writer), zapcore.DebugLevel),
		errorOutput: zapcore.Lock(os.Stderr),
		writer:      writer,
		closeDone:   make(chan struct{}),
	}, nil
}

func (l *Logger) Debugf(format string, args ...interface{}) {
	l.log(logger.DebugPriority, format, args...)
}

func (l *Logger) Infof(format string, args ...interface{}) {
	l.log(logger.InfoPriority, format, args...)
}

func (l *Logger) Warnf(format string, args ...interface{}) {
	l.log(logger.WarnPriority, format, args...)
}

func (l *Logger) Errorf(format string, args ...interface{}) {
	l.log(logger.ErrorPriority, format, args...)
}

func (l *Logger) log(priority logger.Priority, format string, args ...interface{}) {
	if priority >= l.minimum {
		l.LogEvent(newEvent(priority, format, args...))
	}
}

func (l *Logger) LogEvent(event logger.Event) {
	if event.Priority < l.minimum {
		return
	}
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
