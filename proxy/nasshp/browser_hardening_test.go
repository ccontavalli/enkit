package nasshp

import (
	"errors"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseWireCounter(t *testing.T) {
	tests := []struct {
		query   string
		value   uint32
		wantErr bool
	}{
		{query: "", value: pendingCounterUnset},
		{query: "ack=0", value: 0},
		{query: "ack=16777215", value: WireCounterMask},
		{query: "ack=16777216", wantErr: true},
		{query: "ack=", wantErr: true},
		{query: "ack=-1", wantErr: true},
	}
	for _, current := range tests {
		t.Run(current.query, func(t *testing.T) {
			values, err := url.ParseQuery(current.query)
			require.NoError(t, err)
			value, err := parseWireCounter(values, "ack")
			assert.Equal(t, current.wantErr, err != nil)
			assert.Equal(t, current.value, value)
		})
	}
}

func TestResumePreservesExplicitWrappedZero(t *testing.T) {
	browser := NewReplaceableBrowser(nil, nil)
	browser.Set(&websocket.Conn{}, 0, 0)
	_, rack, wack, err := browser.GetRack()
	require.NoError(t, err)
	assert.Zero(t, rack)
	assert.Zero(t, wack)

	_, writerRack, wack, err := browser.GetWack()
	require.NoError(t, err)
	assert.Zero(t, writerRack)
	assert.Zero(t, wack)

	_, rack, wack, err = browser.GetRack()
	require.NoError(t, err)
	assert.Equal(t, pendingCounterUnset, rack)
	assert.Equal(t, pendingCounterUnset, wack)
}

func TestAttachRoutesAndPreservesBothResumeCounters(t *testing.T) {
	rw := &readWriter{browser: NewReplaceableBrowser(nil, nil)}
	atomic.StoreUint32(&rw.browserReadAck, 99)
	rw.Attach(&websocket.Conn{}, 11, 22)
	assert.Equal(t, uint32(22), atomic.LoadUint32(&rw.browserReadAck))

	_, rack, _, err := rw.browser.GetRack()
	require.NoError(t, err)
	assert.Equal(t, uint32(22), rack)

	_, writerRack, wack, err := rw.browser.GetWack()
	require.NoError(t, err)
	assert.Equal(t, uint32(22), writerRack)
	assert.Equal(t, uint32(11), wack)
}

func TestProgressGenerationRejectsStaleUpdates(t *testing.T) {
	browser := NewReplaceableBrowser(nil, nil)
	oldGeneration := browser.readUntil.Generation()
	require.True(t, browser.PushReadUntil(oldGeneration, 17))
	require.True(t, browser.PushWrittenUntil(oldGeneration, 29))

	browser.lock.Lock()
	browser.advanceGeneration()
	browser.lock.Unlock()
	newGeneration := browser.readUntil.Generation()

	written, read := browser.GetWriteReadUntil()
	assert.Equal(t, uint32(29), written)
	assert.Equal(t, uint32(17), read)
	assert.False(t, browser.PushReadUntil(oldGeneration, 31))
	assert.False(t, browser.PushWrittenUntil(oldGeneration, 37))
	assert.True(t, browser.PushReadUntil(newGeneration, 0))
	assert.True(t, browser.PushWrittenUntil(newGeneration, WireCounterMask))

	written, read = browser.GetWriteReadUntil()
	assert.Equal(t, WireCounterMask, written)
	assert.Zero(t, read)
}

func TestProgressGenerationConcurrentInvalidation(t *testing.T) {
	browser := NewReplaceableBrowser(nil, nil)
	oldGeneration := browser.readUntil.Generation()
	start := make(chan struct{})
	var workers sync.WaitGroup
	for worker := 0; worker < 8; worker++ {
		workers.Add(1)
		go func(counter uint32) {
			defer workers.Done()
			<-start
			for attempt := 0; attempt < 1000; attempt++ {
				browser.PushReadUntil(oldGeneration, counter)
				browser.PushWrittenUntil(oldGeneration, counter)
			}
		}(uint32(worker + 1))
	}

	close(start)
	browser.lock.Lock()
	browser.advanceGeneration()
	browser.lock.Unlock()
	newGeneration := browser.readUntil.Generation()
	workers.Wait()

	assert.False(t, browser.PushReadUntil(oldGeneration, 1))
	assert.False(t, browser.PushWrittenUntil(oldGeneration, 1))
	assert.True(t, browser.PushReadUntil(newGeneration, 2))
	assert.True(t, browser.PushWrittenUntil(newGeneration, 2))
}

func TestGetForSendReturnsCountersForItsConnection(t *testing.T) {
	browser := NewReplaceableBrowser(nil, nil)
	first := &websocket.Conn{}
	second := &websocket.Conn{}

	browser.lock.Lock()
	browser.wc = first
	browser.writtenUntil.SetCounter(1)
	browser.readUntil.SetCounter(1)
	browser.lock.Unlock()

	done := make(chan struct{})
	mismatch := make(chan struct{}, 1)
	var readers sync.WaitGroup
	for reader := 0; reader < 8; reader++ {
		readers.Add(1)
		go func() {
			defer readers.Done()
			for {
				select {
				case <-done:
					return
				default:
				}

				conn, written, read, err := browser.GetForSend()
				if err != nil {
					return
				}
				expected := uint32(1)
				if conn == second {
					expected = 2
				}
				if written != expected || read != expected {
					select {
					case mismatch <- struct{}{}:
					default:
					}
					return
				}
			}
		}()
	}

	for iteration := 0; iteration < 100000; iteration++ {
		conn, counter := first, uint32(1)
		if iteration&1 != 0 {
			conn, counter = second, 2
		}
		browser.lock.Lock()
		browser.wc = conn
		browser.writtenUntil.SetCounter(counter)
		browser.readUntil.SetCounter(counter)
		browser.lock.Unlock()
	}
	close(done)
	readers.Wait()

	select {
	case <-mismatch:
		t.Fatal("GetForSend returned counters from a different connection generation")
	default:
	}
}

func TestTerminalBrowserRejectsAnotherAttachment(t *testing.T) {
	browser := NewReplaceableBrowser(nil, nil)
	terminal := errors.New("terminal")
	browser.Close(terminal)

	err := (<-browser.Set(nil, 0, 0))
	assert.ErrorIs(t, err, terminal)
	var terminating *TerminatingError
	assert.ErrorAs(t, err, &terminating)
	assert.Nil(t, browser.wc)
}
