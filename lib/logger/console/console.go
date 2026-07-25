package console

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"

	"github.com/ccontavalli/enkit/lib/logger"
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
	name    string
	minimum logger.Priority
	output  io.Writer
	lock    sync.Mutex
}

func New(name string, mods ...Modifier) (*Logger, error) {
	options := &options{
		minimum: logger.DebugPriority,
		output:  os.Stderr,
	}
	if err := Modifiers(mods).Apply(options); err != nil {
		return nil, err
	}
	return &Logger{
		name:    name,
		minimum: options.minimum,
		output:  options.output,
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

func (l *Logger) Enabled(_ context.Context, level slog.Level) bool {
	return level >= l.minimum
}

func (l *Logger) Handle(ctx context.Context, record slog.Record) error {
	if !l.Enabled(ctx, record.Level) {
		return nil
	}
	var output strings.Builder
	fmt.Fprintf(&output, "%s %-5s ", record.Time.Format("15:04:05.000"), record.Level)
	if l.name != "" {
		output.WriteString(l.name)
		output.WriteString(": ")
	}
	output.WriteString(logger.FormatTextRecord(record))
	output.WriteByte('\n')

	l.lock.Lock()
	defer l.lock.Unlock()
	_, err := io.WriteString(l.output, output.String())
	return err
}

func (l *Logger) SetOutput(io.Writer) {}

func (l *Logger) Shutdown(context.Context) error { return nil }
