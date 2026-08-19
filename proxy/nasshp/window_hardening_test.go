package nasshp

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBlockingWindowsDoNotOvershootCapacity(t *testing.T) {
	pool := NewBufferPool(64)
	send := NewBlockingSendWindow(pool, 100)
	receive := NewBlockingReceiveWindow(pool, 100)

	assert.Len(t, send.ToFill(), 64)
	send.Fill(64)
	assert.Len(t, send.ToFill(), 36)

	assert.Len(t, receive.ToFill(), 64)
	receive.Fill(64)
	assert.Len(t, receive.ToFill(), 36)
}

func TestLegacyCounterExpansionWithinWindow(t *testing.T) {
	value, err := ToAbsoluteWithin(WireCounterSpace-10, WireCounterSpace+10, 5)
	require.NoError(t, err)
	assert.Equal(t, WireCounterSpace+5, value)

	_, err = ToAbsoluteWithin(WireCounterSpace-10, WireCounterSpace+10, 100)
	assert.Error(t, err)
	_, err = ToAbsoluteWithin(0, WireCounterSpace, 0)
	assert.Error(t, err)
	_, err = ToAbsoluteWithin(0, 10, 0x1000000)
	assert.Error(t, err)
}
