package level

import (
	"testing"

	"github.com/ccontavalli/enkit/lib/logger"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type countingStringer struct {
	calls int
}

func TestParseAndVerbosity(t *testing.T) {
	priority, err := Parse("warn")
	require.NoError(t, err)
	assert.Equal(t, logger.WarnPriority, priority)

	priority, err = IncreaseVerbosity(priority, 1)
	require.NoError(t, err)
	assert.Equal(t, logger.InfoPriority, priority)

	_, err = Parse("")
	assert.Error(t, err)
	_, err = IncreaseVerbosity(priority, -1)
	assert.Error(t, err)
}

func (s *countingStringer) String() string {
	s.calls++
	return "formatted"
}

func TestLoggerFiltersBeforeFormatting(t *testing.T) {
	value := &countingStringer{}
	log := New(logger.Nil, logger.ErrorPriority)
	log.Debugf("%s", value)
	assert.Zero(t, value.calls)
}
