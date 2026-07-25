package logger

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type contextKey struct{}

type countingLogValuer struct {
	calls int
}

type redactedValue struct {
	secret string
}

func (v redactedValue) String() string {
	return v.secret
}

func (redactedValue) LogValue() slog.Value {
	return slog.StringValue("[redacted]")
}

func (v *countingLogValuer) LogValue() slog.Value {
	v.calls++
	return slog.StringValue("resolved")
}

type disabledLogger struct {
	NilLogger
	handled bool
}

type failingLogger struct {
	NilLogger
	err error
}

func (*failingLogger) Enabled(context.Context, slog.Level) bool { return true }

func (l *failingLogger) Handle(context.Context, slog.Record) error {
	return l.err
}

type filteringContextLogger struct {
	NilLogger
	minimum  slog.Level
	contexts []context.Context
	records  []slog.Record
}

func (l *filteringContextLogger) Enabled(ctx context.Context, level slog.Level) bool {
	return ctx.Value(contextKey{}) == "value" && level >= l.minimum
}

func (l *filteringContextLogger) Handle(ctx context.Context, record slog.Record) error {
	l.contexts = append(l.contexts, ctx)
	l.records = append(l.records, record.Clone())
	return nil
}

func (*disabledLogger) Enabled(context.Context, slog.Level) bool { return false }

func (l *disabledLogger) Handle(_ context.Context, record slog.Record) error {
	l.handled = true
	record.Attrs(func(attr slog.Attr) bool {
		attr.Value.Resolve()
		return true
	})
	return nil
}

func TestStructuredLevelsAttributesAndContext(t *testing.T) {
	accumulator := NewAccumulator()
	log := ToStructured(accumulator)
	ctx := context.WithValue(context.Background(), contextKey{}, "value")

	log.Debug(nil, "debug")
	log.Info(ctx, "message",
		"request", 42,
		slog.String("status", "ok"),
		slog.Group("detail", slog.Bool("cached", true)),
	)
	log.Warn(nil, "warning")
	log.Error(nil, "error")

	records := accumulator.Retrieve()
	require.Len(t, records, 4)
	assert.Equal(t, DebugPriority, records[0].Level)
	assert.Equal(t, InfoPriority, records[1].Level)
	assert.Equal(t, WarnPriority, records[2].Level)
	assert.Equal(t, ErrorPriority, records[3].Level)
	for _, record := range records {
		assert.NotNil(t, record.Context)
	}
	assert.Equal(t, "value", records[1].Context.Value(contextKey{}))

	attrs := map[string]slog.Value{}
	records[1].Attrs(func(attr slog.Attr) bool {
		attrs[attr.Key] = attr.Value
		return true
	})
	assert.Equal(t, int64(42), attrs["request"].Int64())
	assert.Equal(t, "ok", attrs["status"].String())
	require.Equal(t, slog.KindGroup, attrs["detail"].Kind())
	require.Len(t, attrs["detail"].Group(), 1)
	assert.True(t, attrs["detail"].Group()[0].Value.Bool())
}

func TestStructuredUsesStandardBadKeyHandling(t *testing.T) {
	accumulator := NewAccumulator()
	ToStructured(accumulator).Info(nil, "message", "missing-value")

	records := accumulator.Retrieve()
	require.Len(t, records, 1)
	attrs := []slog.Attr{}
	records[0].Attrs(func(attr slog.Attr) bool {
		attrs = append(attrs, attr)
		return true
	})
	require.Len(t, attrs, 1)
	assert.Equal(t, "!BADKEY", attrs[0].Key)
	assert.Equal(t, "missing-value", attrs[0].Value.String())
}

func TestStructuredNilLoggerDiscards(t *testing.T) {
	assert.NotPanics(t, func() {
		ToStructured(nil).Info(nil, "discarded", "request", 42)
	})
}

func TestStructuredFiltersBeforeResolvingValues(t *testing.T) {
	destination := &disabledLogger{}
	value := &countingLogValuer{}

	ToStructured(destination).Debug(nil, "hidden", "value", value)

	assert.False(t, destination.handled)
	assert.Zero(t, value.calls)
}

func TestDefaultLoggerResolvesNestedLogValuers(t *testing.T) {
	var output string
	log := DefaultLogger{Printer: func(format string, args ...interface{}) {
		output = fmt.Sprintf(format, args...)
	}}
	value := redactedValue{secret: "raw-secret"}
	record := slog.NewRecord(time.Now(), InfoPriority, "message", 0)
	record.AddAttrs(
		slog.Any("credential", value),
		slog.Group("nested", slog.Any("credential", value)),
	)

	require.NoError(t, log.Handle(context.Background(), record))

	assert.NotContains(t, output, value.secret)
	assert.Contains(t, output, "[redacted]")
}

func TestVoidLoggingAPIsReportSinkFailures(t *testing.T) {
	read, write, err := os.Pipe()
	require.NoError(t, err)
	original := os.Stderr
	os.Stderr = write
	t.Cleanup(func() {
		os.Stderr = original
		_ = read.Close()
		_ = write.Close()
	})

	sinkErr := errors.New("sink failed")
	destination := &failingLogger{err: sinkErr}
	Logf(destination, InfoPriority, "printf message")
	ToStructured(destination).Info(nil, "structured message")

	os.Stderr = original
	require.NoError(t, write.Close())
	output, err := io.ReadAll(read)
	require.NoError(t, err)
	assert.Equal(t, 2, strings.Count(string(output), sinkErr.Error()))
}

func TestAccumulatorPreservesContextAndDestinationFiltering(t *testing.T) {
	accumulator := NewAccumulator()
	ctx := context.WithValue(context.Background(), contextKey{}, "value")
	log := ToStructured(accumulator)
	log.Debug(ctx, "filtered")
	log.Info(ctx, "forwarded")

	destination := &filteringContextLogger{minimum: InfoPriority}
	accumulator.Forward(destination)

	require.Len(t, destination.records, 1)
	assert.Equal(t, "forwarded", destination.records[0].Message)
	require.Len(t, destination.contexts, 1)
	assert.Equal(t, "value", destination.contexts[0].Value(contextKey{}))
}
