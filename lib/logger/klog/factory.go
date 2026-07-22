package klog

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/ccontavalli/enkit/lib/kflags"
	"github.com/ccontavalli/enkit/lib/logger"
	logasync "github.com/ccontavalli/enkit/lib/logger/async"
	logconsole "github.com/ccontavalli/enkit/lib/logger/console"
	logfile "github.com/ccontavalli/enkit/lib/logger/file"
	loglevel "github.com/ccontavalli/enkit/lib/logger/level"
	logsyslog "github.com/ccontavalli/enkit/lib/logger/syslog"
	logtee "github.com/ccontavalli/enkit/lib/logger/tee"
)

const (
	asyncSinkConsole = "console"
	asyncSinkFile    = "file"
	asyncSinkSyslog  = "syslog"
	asyncSinkAll     = "all"
	asyncSinkNone    = "none"
)

type Logger struct {
	target  logger.Logger
	minimum logger.Priority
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
	if !l.enabled(priority) {
		return
	}
	l.LogEvent(newEvent(priority, format, args...))
}

func (l *Logger) LogEvent(event logger.Event) {
	if l.enabled(event.Priority) {
		l.target.LogEvent(event)
	}
}

func (l *Logger) enabled(priority logger.Priority) bool {
	return priority >= l.minimum
}

func (l *Logger) SetOutput(writer io.Writer) {
	l.target.SetOutput(writer)
}

func (l *Logger) Shutdown(ctx context.Context) error {
	return l.target.Shutdown(ctx)
}

type Flags struct {
	Console *logconsole.Flags
	Syslog  *logsyslog.Flags
	File    *logfile.Flags

	AsyncSinks []string
	Async      *logasync.Flags

	Verbosity int
}

func DefaultFlags() *Flags {
	return &Flags{
		Console:    logconsole.DefaultFlags(),
		Syslog:     logsyslog.DefaultFlags(),
		File:       logfile.DefaultFlags(),
		AsyncSinks: []string{asyncSinkFile},
		Async:      logasync.DefaultFlags(),
	}
}

func (f *Flags) Register(flags kflags.FlagSet, prefix string) *Flags {
	if f.Console == nil {
		f.Console = logconsole.DefaultFlags()
	}
	f.Console.Register(flags, prefix+"log-console-")
	if f.Syslog == nil {
		f.Syslog = logsyslog.DefaultFlags()
	}
	f.Syslog.Register(flags, prefix+"log-syslog-")
	if f.File == nil {
		f.File = logfile.DefaultFlags()
	}
	f.File.Register(flags, prefix+"log-file-")
	flags.StringArrayVar(&f.AsyncSinks, prefix+"log-async", f.AsyncSinks, "Log sink to make asynchronous; repeat for console, file, or syslog; use none to disable")
	if f.Async == nil {
		f.Async = logasync.DefaultFlags()
	}
	f.Async.Register(flags, prefix+"log-async-")
	flags.IntVar(&f.Verbosity, prefix+"verbosity", f.Verbosity, "Increases the verbosity level of logs by the specified amount")
	return f
}

type options struct {
	minConsole logger.Priority
	minSyslog  logger.Priority
	minFile    logger.Priority

	fileEnabled bool
	fileMods    logfile.Modifiers

	async     map[string]bool
	asyncMods logasync.Modifiers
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

func WithFileOptions(mods ...logfile.Modifier) Modifier {
	return func(options *options) error {
		options.fileEnabled = true
		options.fileMods = append(options.fileMods, mods...)
		return nil
	}
}

func WithAsyncOptions(mods ...logasync.Modifier) Modifier {
	return func(options *options) error {
		options.asyncMods = append(options.asyncMods, mods...)
		return nil
	}
}

func FromFlags(flags *Flags) Modifier {
	return func(options *options) error {
		if flags == nil {
			return nil
		}
		if flags.Verbosity < 0 {
			return kflags.NewUsageErrorf("--verbosity cannot be negative")
		}
		consoleFlags := flags.Console
		if consoleFlags == nil {
			consoleFlags = logconsole.DefaultFlags()
		}
		syslogFlags := flags.Syslog
		if syslogFlags == nil {
			syslogFlags = logsyslog.DefaultFlags()
		}
		fileFlags := flags.File
		if fileFlags == nil {
			fileFlags = logfile.DefaultFlags()
		}

		minimum, err := consoleFlags.Minimum()
		if err != nil {
			return kflags.NewUsageErrorf("invalid --log-console-level: %w", err)
		}
		if !consoleFlags.Quiet {
			minimum, err = loglevel.IncreaseVerbosity(minimum, flags.Verbosity)
			if err != nil {
				return kflags.NewUsageErrorf("invalid --verbosity: %w", err)
			}
		}
		options.minConsole = minimum
		minimum, err = syslogFlags.Minimum()
		if err != nil {
			return kflags.NewUsageErrorf("invalid --log-syslog-level: %w", err)
		}
		minimum, err = loglevel.IncreaseVerbosity(minimum, flags.Verbosity)
		if err != nil {
			return kflags.NewUsageErrorf("invalid --verbosity: %w", err)
		}
		options.minSyslog = minimum
		minimum, err = fileFlags.Minimum()
		if err != nil {
			return kflags.NewUsageErrorf("invalid --log-file-level: %w", err)
		}
		minimum, err = loglevel.IncreaseVerbosity(minimum, flags.Verbosity)
		if err != nil {
			return kflags.NewUsageErrorf("invalid --verbosity: %w", err)
		}
		options.minFile = minimum

		async, err := parseAsyncSinks(flags.AsyncSinks)
		if err != nil {
			return err
		}
		if async[asyncSinkSyslog] && !logsyslog.Supported {
			return kflags.NewUsageErrorf("--log-async=syslog is not supported on this platform")
		}

		options.fileEnabled = fileFlags.Path != ""
		options.fileMods = append(options.fileMods, logfile.FromFlags(fileFlags), logfile.WithMinimum(options.minFile))
		options.async = async
		options.asyncMods = append(options.asyncMods, logasync.FromFlags(flags.Async))
		return nil
	}
}

func parseAsyncSinks(values []string) (map[string]bool, error) {
	result := make(map[string]bool)
	for _, value := range values {
		for _, name := range strings.Split(value, ",") {
			name = strings.TrimSpace(strings.ToLower(name))
			switch name {
			case "", asyncSinkNone:
				clear(result)
			case asyncSinkAll:
				result[asyncSinkConsole] = true
				result[asyncSinkFile] = true
				if logsyslog.Supported {
					result[asyncSinkSyslog] = true
				}
			case asyncSinkConsole, asyncSinkFile, asyncSinkSyslog:
				result[name] = true
			default:
				return nil, kflags.NewUsageErrorf("invalid --log-async sink %q; valid: [console, file, syslog, all, none]", name)
			}
		}
	}
	return result, nil
}

type configuredSink struct {
	name  string
	log   logger.Logger
	level logger.Priority
}

func New(name string, mods ...Modifier) (*Logger, error) {
	options := &options{
		minConsole: logger.WarnPriority,
		minSyslog:  logger.InfoPriority,
		minFile:    logger.InfoPriority,
		async:      map[string]bool{asyncSinkFile: true},
	}
	if err := Modifiers(mods).Apply(options); err != nil {
		return nil, err
	}

	console, err := logconsole.New(name, logconsole.WithMinimum(options.minConsole))
	if err != nil {
		return nil, err
	}
	sinks := []configuredSink{{
		name:  asyncSinkConsole,
		log:   console,
		level: options.minConsole,
	}}

	var fileSink *configuredSink
	if options.fileEnabled {
		log, err := logfile.New(name, options.fileMods...)
		if err != nil {
			return nil, err
		}
		fileSink = &configuredSink{name: asyncSinkFile, log: log, level: options.minFile}
	}
	if logsyslog.Supported {
		if log, err := logsyslog.New(name, logsyslog.WithMinimum(options.minSyslog)); err == nil {
			sinks = append(sinks, configuredSink{name: asyncSinkSyslog, log: log, level: options.minSyslog})
		}
	}
	if fileSink != nil {
		sinks = append(sinks, *fileSink)
	}

	minimum := logger.ErrorPriority
	destinations := make([]logger.Logger, 0, len(sinks))
	for _, sink := range sinks {
		if sink.level < minimum {
			minimum = sink.level
		}
		destination := sink.log
		if options.async[sink.name] {
			asynchronous, err := logasync.New(destination, options.asyncMods...)
			if err != nil {
				logs := make([]logger.Logger, 0, len(sinks))
				for _, configured := range sinks {
					logs = append(logs, configured.log)
				}
				_ = logtee.New(logs...).Shutdown(context.Background())
				return nil, err
			}
			destination = asynchronous
		}
		destinations = append(destinations, loglevel.New(destination, sink.level))
	}
	return &Logger{
		target:  logtee.New(destinations...),
		minimum: minimum,
	}, nil
}

func newEvent(priority logger.Priority, format string, args ...interface{}) logger.Event {
	return logger.Event{
		Time:     time.Now(),
		Priority: priority,
		Message:  fmt.Sprintf(format, args...),
	}
}
