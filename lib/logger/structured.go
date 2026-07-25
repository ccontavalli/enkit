package logger

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Priority is the severity used by the printf-compatible logging methods.
type Priority = slog.Level

const (
	DebugPriority Priority = slog.LevelDebug
	InfoPriority  Priority = slog.LevelInfo
	WarnPriority  Priority = slog.LevelWarn
	ErrorPriority Priority = slog.LevelError
)

// ContextRecord pairs a log record with the context used to create it.
type ContextRecord struct {
	Context context.Context
	slog.Record
}

// FormatTextRecord renders a record as a plain message followed by quoted
// key/value attributes. It omits metadata supplied by transports such as
// timestamps, levels, and logger names.
func FormatTextRecord(record slog.Record) string {
	var output strings.Builder
	if strings.ContainsAny(record.Message, "\r\n") {
		output.WriteString(strconv.Quote(record.Message))
	} else {
		output.WriteString(record.Message)
	}
	record.Attrs(func(attr slog.Attr) bool {
		appendTextAttr(&output, "", ResolveAttr(attr))
		return true
	})
	return output.String()
}

func appendTextAttr(output *strings.Builder, prefix string, attr slog.Attr) {
	if attr.Equal(slog.Attr{}) {
		return
	}
	if attr.Value.Kind() == slog.KindGroup {
		if attr.Key != "" {
			prefix += attr.Key + "."
		}
		for _, child := range attr.Value.Group() {
			appendTextAttr(output, prefix, child)
		}
		return
	}
	output.WriteByte(' ')
	output.WriteString(strconv.Quote(prefix + attr.Key))
	output.WriteByte('=')
	output.WriteString(strconv.Quote(attr.Value.String()))
}

var errorOutputLock sync.Mutex

// NewRecordf creates a formatted record at the call time.
func NewRecordf(priority Priority, format string, args ...interface{}) slog.Record {
	return slog.NewRecord(time.Now(), priority, fmt.Sprintf(format, args...), 0)
}

// Logf applies the early enabled check shared by printf-compatible loggers.
func Logf(log Logger, priority Priority, format string, args ...interface{}) {
	ctx := context.Background()
	if log.Enabled(ctx, priority) {
		reportError(log.Handle(ctx, NewRecordf(priority, format, args...)))
	}
}

func reportError(err error) {
	if err == nil {
		return
	}
	errorOutputLock.Lock()
	defer errorOutputLock.Unlock()
	fmt.Fprintf(os.Stderr, "logger: could not write log entry: %v\n", err)
}

// Structured is the context-aware structured logging API. Arguments after
// message follow slog key/value conventions; message is not a format string.
type Structured interface {
	Debug(context.Context, string, ...any)
	Info(context.Context, string, ...any)
	Warn(context.Context, string, ...any)
	Error(context.Context, string, ...any)
}

type structuredLogger struct {
	log Logger
}

// ToStructured exposes log through the structured logging API. The original
// Logger retains ownership and must be shut down by its caller.
func ToStructured(log Logger) Structured {
	if log == nil {
		log = NilLogger{}
	}
	return &structuredLogger{log: log}
}

func (l *structuredLogger) Debug(ctx context.Context, message string, attrs ...any) {
	l.logRecord(ctx, DebugPriority, message, attrs...)
}

func (l *structuredLogger) Info(ctx context.Context, message string, attrs ...any) {
	l.logRecord(ctx, InfoPriority, message, attrs...)
}

func (l *structuredLogger) Warn(ctx context.Context, message string, attrs ...any) {
	l.logRecord(ctx, WarnPriority, message, attrs...)
}

func (l *structuredLogger) Error(ctx context.Context, message string, attrs ...any) {
	l.logRecord(ctx, ErrorPriority, message, attrs...)
}

func (l *structuredLogger) logRecord(ctx context.Context, priority Priority, message string, attrs ...any) {
	if ctx == nil {
		ctx = context.Background()
	}
	if !l.log.Enabled(ctx, priority) {
		return
	}
	record := slog.NewRecord(time.Now(), priority, message, 0)
	record.Add(attrs...)
	reportError(l.log.Handle(ctx, record))
}
