package level

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/ccontavalli/enkit/lib/logger"
)

var namedPriorities = []struct {
	name     string
	priority logger.Priority
}{
	{name: "debug", priority: logger.DebugPriority},
	{name: "info", priority: logger.InfoPriority},
	{name: "warning", priority: logger.WarnPriority},
	{name: "error", priority: logger.ErrorPriority},
}

// Parse converts a priority name, or an unambiguous prefix such as "warn",
// into a Priority.
func Parse(name string) (logger.Priority, error) {
	name = strings.TrimSpace(strings.ToLower(name))
	if name != "" {
		for _, candidate := range namedPriorities {
			if strings.HasPrefix(candidate.name, name) {
				return candidate.priority, nil
			}
		}
	}
	return 0, fmt.Errorf("%q is unknown, valid: %s", name, Names())
}

// IncreaseVerbosity lowers a minimum priority by the requested number of levels.
func IncreaseVerbosity(minimum logger.Priority, verbosity int) (logger.Priority, error) {
	if verbosity < 0 {
		return 0, fmt.Errorf("verbosity cannot be negative")
	}
	adjusted := int(minimum) - verbosity
	if adjusted < int(logger.DebugPriority) {
		adjusted = int(logger.DebugPriority)
	}
	return logger.Priority(adjusted), nil
}

func Names() string {
	names := make([]string, 0, len(namedPriorities))
	for _, candidate := range namedPriorities {
		names = append(names, candidate.name)
	}
	return "[" + strings.Join(names, ", ") + "]"
}

// Logger discards events below a minimum priority before they are formatted
// or forwarded to the downstream logger.
type Logger struct {
	inner   logger.Logger
	minimum logger.Priority
}

func New(inner logger.Logger, minimum logger.Priority) *Logger {
	return &Logger{inner: inner, minimum: minimum}
}

func (l *Logger) Debugf(format string, args ...interface{}) {
	if l.enabled(logger.DebugPriority) {
		l.inner.Debugf(format, args...)
	}
}

func (l *Logger) Infof(format string, args ...interface{}) {
	if l.enabled(logger.InfoPriority) {
		l.inner.Infof(format, args...)
	}
}

func (l *Logger) Warnf(format string, args ...interface{}) {
	if l.enabled(logger.WarnPriority) {
		l.inner.Warnf(format, args...)
	}
}

func (l *Logger) Errorf(format string, args ...interface{}) {
	if l.enabled(logger.ErrorPriority) {
		l.inner.Errorf(format, args...)
	}
}

func (l *Logger) LogEvent(event logger.Event) {
	if l.enabled(event.Priority) {
		l.inner.LogEvent(event)
	}
}

func (l *Logger) SetOutput(writer io.Writer) {
	l.inner.SetOutput(writer)
}

func (l *Logger) Shutdown(ctx context.Context) error {
	return l.inner.Shutdown(ctx)
}

func (l *Logger) enabled(priority logger.Priority) bool {
	return priority >= l.minimum
}
