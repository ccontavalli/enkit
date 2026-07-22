package console

import (
	"context"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/ccontavalli/enkit/lib/logger"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

type options struct {
	minimum logger.Priority
	output  io.Writer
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

func WithMinimum(priority logger.Priority) Modifier {
	return func(options *options) error {
		options.minimum = priority
		return nil
	}
}

func WithOutput(output io.Writer) Modifier {
	return func(options *options) error {
		if output == nil {
			return fmt.Errorf("console logger output is required")
		}
		options.output = output
		return nil
	}
}

type Logger struct {
	name        string
	minimum     logger.Priority
	core        zapcore.Core
	errorOutput zapcore.WriteSyncer
}

func New(name string, mods ...Modifier) (*Logger, error) {
	options := &options{
		minimum: logger.DebugPriority,
		output:  os.Stderr,
	}
	if err := Modifiers(mods).Apply(options); err != nil {
		return nil, err
	}
	encoder := zapcore.NewConsoleEncoder(zap.NewDevelopmentEncoderConfig())
	return &Logger{
		name:        name,
		minimum:     options.minimum,
		core:        zapcore.NewCore(encoder, zapcore.Lock(zapcore.AddSync(options.output)), zapcore.DebugLevel),
		errorOutput: zapcore.Lock(os.Stderr),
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

func (l *Logger) Shutdown(context.Context) error { return nil }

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
