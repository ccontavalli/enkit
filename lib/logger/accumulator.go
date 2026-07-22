package logger

import (
	"context"
	"fmt"
	"io"
	"sync"
	"time"
)

// Represents a logging priority.
// Logging priorities map to the Debugf, Infof, Warnf, and Errorf printers.
type Priority int

const (
	DebugPriority Priority = iota
	InfoPriority
	WarnPriority
	ErrorPriority
)

// Event represents something that was logged.
type Event struct {
	Time     time.Time
	Priority Priority
	Message  string
}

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
	event []Event
}

func (dl *Accumulator) Forward(log Logger) {
	dl.ForwardWithPrinter(log, func(event *Event, destination Logger) {
		destination.LogEvent(*event)
	})
}

func (dl *Accumulator) ForwardWithPrinter(log Logger, printer func(*Event, Logger)) {
	events := dl.Retrieve()
	for _, ev := range events {
		printer(&ev, log)
	}
}

func (dl *Accumulator) Retrieve() []Event {
	dl.lock.Lock()
	defer dl.lock.Unlock()
	events := dl.event
	dl.event = nil
	return events
}

func (dl *Accumulator) Add(prio Priority, format string, args ...interface{}) {
	dl.LogEvent(Event{
		Priority: prio,
		Message:  fmt.Sprintf(format, args...),
		Time:     time.Now(),
	})
}

func (dl *Accumulator) LogEvent(event Event) {
	dl.lock.Lock()
	defer dl.lock.Unlock()
	dl.event = append(dl.event, event)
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
