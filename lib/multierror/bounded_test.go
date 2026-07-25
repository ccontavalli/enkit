package multierror

import (
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type classifiedError struct {
	id int
}

func (e *classifiedError) Error() string {
	return fmt.Sprintf("classified-%02d", e.id)
}

func TestBoundedRetainsFirstAndLastErrors(t *testing.T) {
	collector := NewBounded(WithBound(2))
	errs := make([]error, 0, 7)
	for index := 1; index <= 7; index++ {
		err := fmt.Errorf("failure-%02d", index)
		errs = append(errs, err)
		collector.Add(err)
	}

	assert.Equal(t, uint64(7), collector.Count())
	assert.Equal(t,
		"Multiple errors (7 total):\n"+
			"  failure-01\n"+
			"  failure-02\n"+
			"  ... 3 errors omitted ...\n"+
			"  failure-06\n"+
			"  failure-07",
		collector.Error(),
	)
	assert.ErrorIs(t, collector, errs[0])
	assert.ErrorIs(t, collector, errs[6])
	assert.False(t, errors.Is(collector, errs[3]))
}

func TestBoundedFormatsErrorsWithoutOmissions(t *testing.T) {
	collector := NewBounded()
	collector.Add(errors.New("failure-01"))
	collector.Add(errors.New("failure-02"))

	assert.Equal(t,
		"Multiple errors:\n"+
			"  failure-01\n"+
			"  failure-02",
		collector.Error(),
	)
}

func TestBoundedVisit(t *testing.T) {
	collector := NewBounded(WithBound(2))
	for index := 1; index <= 7; index++ {
		collector.Add(fmt.Errorf("failure-%02d", index))
	}

	var messages []string
	var positions []Position
	stopped := collector.Visit(func(err error, position Position) bool {
		messages = append(messages, err.Error())
		positions = append(positions, position)
		return false
	})
	assert.False(t, stopped)
	assert.Equal(t,
		[]string{"failure-01", "failure-02", "failure-06", "failure-07"},
		messages,
	)
	assert.Equal(t,
		[]Position{FirstErrors, FirstErrors, LastErrors, LastErrors},
		positions,
	)

	visited := 0
	stopped = collector.Visit(func(error, Position) bool {
		visited++
		return visited == 2
	})
	assert.True(t, stopped)
	assert.Equal(t, 2, visited)
}

func TestBoundedModifierOrderAndZeroBounds(t *testing.T) {
	collector := NewBounded(
		WithBound(2),
		WithFirstErrors(1),
		WithLastErrors(0),
	)
	for index := 1; index <= 3; index++ {
		collector.Add(fmt.Errorf("failure-%02d", index))
	}

	assert.Equal(t,
		"Multiple errors (3 total):\n"+
			"  failure-01\n"+
			"  ... 2 errors omitted ...",
		collector.Error(),
	)

	countOnly := NewBounded(WithBound(0))
	countOnly.Add(errors.New("omitted"))
	assert.Equal(t, uint64(1), countOnly.Count())
	assert.Equal(t,
		"Multiple errors (1 total):\n"+
			"  ... 1 errors omitted ...",
		countOnly.Error(),
	)
}

func TestBoundedErrorOrNilAndNilErrors(t *testing.T) {
	collector := NewBounded()
	collector.Add(nil)
	assert.NoError(t, collector.ErrorOrNil())

	err := errors.New("failure")
	collector.Add(err)
	assert.Same(t, collector, collector.ErrorOrNil())
	assert.Equal(t, err.Error(), collector.Error())

	var nilCollector *Bounded
	assert.NoError(t, nilCollector.ErrorOrNil())
}

func TestBoundedAsSearchesRetainedErrors(t *testing.T) {
	collector := NewBounded(WithFirstErrors(0), WithLastErrors(1))
	collector.Add(errors.New("omitted"))
	expected := &classifiedError{id: 7}
	collector.Add(expected)

	var actual *classifiedError
	require.True(t, errors.As(collector, &actual))
	assert.Same(t, expected, actual)
}
