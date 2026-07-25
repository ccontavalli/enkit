package logger

import (
	"context"
	"io"
	"log/slog"
	"sync"
)

// Proxy is a simple logger that as long as it is passed by pointer, allows to change
// the underlying logger implementation.
//
// This allows to initialize some code to use a logging object, to then replace it later
// after the initialization stage.
type Proxy struct {
	Logger
}

func (p *Proxy) Replace(newl Logger) {
	f, ok := p.Logger.(Forwardable)
	if ok {
		f.Forward(newl)
	}
	p.Logger = newl
}

func (p *Proxy) Shutdown(ctx context.Context) error {
	return p.Logger.Shutdown(ctx)
}

// Accumulator is a thread safe object implementing the Logger interface that
// accumulates all messages being logged.
//
// You can then use the Retrieve() or Forward() methods to access or print the
// accumulated messages.
type Accumulator struct {
	lock  sync.Mutex
	event []ContextRecord
}

func (dl *Accumulator) Forward(log Logger) {
	dl.ForwardWithPrinter(log, func(record *ContextRecord, destination Logger) {
		if destination.Enabled(record.Context, record.Level) {
			reportError(destination.Handle(record.Context, record.Record))
		}
	})
}

func (dl *Accumulator) ForwardWithPrinter(log Logger, printer func(*ContextRecord, Logger)) {
	events := dl.Retrieve()
	for index := range events {
		printer(&events[index], log)
	}
}

// Retrieve atomically drains and returns the accumulated records.
func (dl *Accumulator) Retrieve() []ContextRecord {
	dl.lock.Lock()
	defer dl.lock.Unlock()
	events := dl.event
	dl.event = nil
	return events
}

func (dl *Accumulator) Add(prio Priority, format string, args ...interface{}) {
	Logf(dl, prio, format, args...)
}

func (dl *Accumulator) Enabled(context.Context, slog.Level) bool { return true }

func (dl *Accumulator) Handle(ctx context.Context, record slog.Record) error {
	if ctx == nil {
		ctx = context.Background()
	}
	dl.lock.Lock()
	defer dl.lock.Unlock()
	dl.event = append(dl.event, ContextRecord{
		Context: ctx,
		Record:  record.Clone(),
	})
	return nil
}
func (dl *Accumulator) Debugf(format string, args ...interface{}) {
	dl.Add(DebugPriority, format, args...)
}
func (dl *Accumulator) Infof(format string, args ...interface{}) {
	dl.Add(InfoPriority, format, args...)
}
func (dl *Accumulator) Errorf(format string, args ...interface{}) {
	dl.Add(ErrorPriority, format, args...)
}
func (dl *Accumulator) Warnf(format string, args ...interface{}) {
	dl.Add(WarnPriority, format, args...)
}
func (dl *Accumulator) SetOutput(writer io.Writer) {
}
func (dl *Accumulator) Shutdown(context.Context) error {
	return nil
}

func NewAccumulator() *Accumulator {
	return &Accumulator{}
}
