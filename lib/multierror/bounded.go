package multierror

import (
	"errors"
	"fmt"
	"strings"
)

const defaultBound uint = 5

// Position identifies which end of the sequence retained an error.
type Position uint8

const (
	// FirstErrors identifies errors retained from the beginning.
	FirstErrors Position = iota
	// LastErrors identifies errors retained from the end.
	LastErrors
)

// Modifier configures a Bounded error collector.
type Modifier func(*Bounded)

type Modifiers []Modifier

func (mods Modifiers) Apply(bounded *Bounded) {
	for _, modifier := range mods {
		modifier(bounded)
	}
}

// WithBound sets both the first and last error retention bounds.
func WithBound(count uint) Modifier {
	return func(bounded *Bounded) {
		bounded.firstBound = count
		bounded.lastBound = count
	}
}

// WithFirstErrors sets how many errors to retain from the beginning.
func WithFirstErrors(count uint) Modifier {
	return func(bounded *Bounded) {
		bounded.firstBound = count
	}
}

// WithLastErrors sets how many errors to retain from the end.
func WithLastErrors(count uint) Modifier {
	return func(bounded *Bounded) {
		bounded.lastBound = count
	}
}

// Bounded collects a bounded number of errors from the beginning and end of
// an error sequence. It is not safe for concurrent use. Callers must stop
// adding errors before exposing the collector as an error.
type Bounded struct {
	firstBound uint
	lastBound  uint

	count    uint64
	first    []error
	last     []error
	lastNext uint
}

var _ error = (*Bounded)(nil)

// NewBounded creates a collector that retains the first and last five errors
// by default.
func NewBounded(mods ...Modifier) *Bounded {
	bounded := &Bounded{
		firstBound: defaultBound,
		lastBound:  defaultBound,
	}
	Modifiers(mods).Apply(bounded)
	return bounded
}

// Add records a non-nil error.
func (b *Bounded) Add(err error) {
	if err == nil {
		return
	}
	b.count++
	if uint(len(b.first)) < b.firstBound {
		b.first = append(b.first, err)
		return
	}
	if b.lastBound == 0 {
		return
	}
	if uint(len(b.last)) < b.lastBound {
		b.last = append(b.last, err)
		return
	}
	b.last[b.lastNext] = err
	b.lastNext = (b.lastNext + 1) % b.lastBound
}

// Count returns the total number of non-nil errors added, including omitted
// errors.
func (b *Bounded) Count() uint64 {
	if b == nil {
		return 0
	}
	return b.count
}

// ErrorOrNil returns nil when no errors were added and b otherwise.
func (b *Bounded) ErrorOrNil() error {
	if b.Count() == 0 {
		return nil
	}
	return b
}

// Visit calls visitor for each retained error in sequence order. Position is
// FirstErrors for errors retained from the beginning and LastErrors for errors
// retained from the end. It stops and returns true when visitor returns true.
func (b *Bounded) Visit(visitor func(error, Position) bool) bool {
	if b == nil {
		return false
	}
	for _, err := range b.first {
		if visitor(err, FirstErrors) {
			return true
		}
	}
	for index := range b.last {
		offset := (int(b.lastNext) + index) % len(b.last)
		if visitor(b.last[offset], LastErrors) {
			return true
		}
	}
	return false
}

func (b *Bounded) Error() string {
	if b.Count() == 0 {
		return "no errors"
	}
	retained := len(b.first) + len(b.last)
	omitted := b.count - uint64(retained)
	if omitted == 0 && retained == 1 {
		var message string
		b.Visit(func(err error, _ Position) bool {
			message = err.Error()
			return true
		})
		return message
	}

	var result strings.Builder
	if omitted == 0 {
		result.WriteString("Multiple errors:\n  ")
	} else {
		fmt.Fprintf(&result, "Multiple errors (%d total):\n  ", b.count)
	}
	separator := ""
	appendMessage := func(message string) {
		result.WriteString(separator)
		result.WriteString(message)
		separator = "\n  "
	}
	omissionWritten := false
	b.Visit(func(err error, position Position) bool {
		if omitted != 0 && position == LastErrors && !omissionWritten {
			appendMessage(fmt.Sprintf("... %d errors omitted ...", omitted))
			omissionWritten = true
		}
		appendMessage(err.Error())
		return false
	})
	if omitted != 0 && !omissionWritten {
		appendMessage(fmt.Sprintf("... %d errors omitted ...", omitted))
	}
	return result.String()
}

// Is returns true if any retained error matches target.
func (b *Bounded) Is(target error) bool {
	return b.Visit(func(err error, _ Position) bool {
		return errors.Is(err, target)
	})
}

// As assigns the first retained matching error to target.
func (b *Bounded) As(target interface{}) bool {
	return b.Visit(func(err error, _ Position) bool {
		return errors.As(err, target)
	})
}
