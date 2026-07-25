package console

import (
	"bytes"
	"context"
	"flag"
	"log/slog"
	"testing"
	"time"

	"github.com/ccontavalli/enkit/lib/kflags"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFlagsUseCallerNamespace(t *testing.T) {
	set := flag.NewFlagSet("test", flag.ContinueOnError)
	DefaultFlags().Register(&kflags.GoFlagSet{FlagSet: set}, "")
	assert.NotNil(t, set.Lookup("level"))
	assert.NotNil(t, set.Lookup("quiet"))
	assert.Nil(t, set.Lookup("console-level"))
}

func TestFromFlagsFiltersBeforeFormatting(t *testing.T) {
	var output bytes.Buffer
	flags := DefaultFlags()
	flags.Level = "error"
	log, err := New("test", WithOutput(&output), FromFlags(flags))
	require.NoError(t, err)

	log.Infof("hidden")
	log.Errorf("visible")
	require.NoError(t, log.Shutdown(context.Background()))
	assert.NotContains(t, output.String(), "hidden")
	assert.Contains(t, output.String(), "visible")
}

func TestLoggerWritesHumanReadableRecords(t *testing.T) {
	var output bytes.Buffer
	log, err := New("test-app", WithOutput(&output))
	require.NoError(t, err)

	record := slog.NewRecord(
		time.Date(2020, 2, 3, 4, 5, 6, 7_000_000, time.UTC),
		slog.LevelInfo,
		"request complete",
		0,
	)
	record.AddAttrs(
		slog.Attr{},
		slog.Int("request", 42),
		slog.Group("detail", slog.Attr{}, slog.Bool("cached", true)),
		slog.Group("empty", slog.Attr{}),
		slog.String("status", "all good"),
	)
	require.NoError(t, log.Handle(context.Background(), record))

	assert.Equal(
		t,
		"04:05:06.007 INFO  test-app: request complete "+
			"\"request\"=\"42\" \"detail.cached\"=\"true\" \"status\"=\"all good\"\n",
		output.String(),
	)
}

func TestLoggerQuotesAttributes(t *testing.T) {
	var output bytes.Buffer
	log, err := New("test-app", WithOutput(&output))
	require.NoError(t, err)

	record := slog.NewRecord(
		time.Date(2020, 2, 3, 4, 5, 6, 7_000_000, time.UTC),
		slog.LevelInfo,
		"keys",
		0,
	)
	record.AddAttrs(
		slog.String("bad key", "value"),
		slog.String("line\nbreak", "value"),
		slog.String(`quote"key`, "value"),
		slog.Group("group name", slog.String("child=key", "value")),
	)
	require.NoError(t, log.Handle(context.Background(), record))

	assert.Equal(
		t,
		"04:05:06.007 INFO  test-app: keys "+
			"\"bad key\"=\"value\" \"line\\nbreak\"=\"value\" "+
			"\"quote\\\"key\"=\"value\" \"group name.child=key\"=\"value\"\n",
		output.String(),
	)
}
