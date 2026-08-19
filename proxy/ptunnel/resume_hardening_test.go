package ptunnel

import (
	"testing"

	"github.com/ccontavalli/enkit/proxy/nasshp"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAttachAppliesResumeCounters(t *testing.T) {
	pool := nasshp.NewBufferPool(64)
	browser := nasshp.NewReplaceableBrowser(nil, nil)
	tunnel := &Tunnel{
		browser: browser,
		SendWin: nasshp.NewBlockingSendWindow(pool, 64),
	}

	tunnel.Attach(&websocket.Conn{}, 29, 17)
	writtenUntil, readUntil := tunnel.browser.GetWriteReadUntil()
	assert.Equal(t, uint32(29), writtenUntil)
	assert.Equal(t, uint32(17), readUntil)

	zeroBrowser := nasshp.NewReplaceableBrowser(nil, nil)
	require.True(t, zeroBrowser.PushWrittenUntil(0, 29))
	require.True(t, zeroBrowser.PushReadUntil(0, 17))
	zeroTunnel := &Tunnel{
		browser: zeroBrowser,
		SendWin: nasshp.NewBlockingSendWindow(pool, 64),
	}

	zeroTunnel.Attach(&websocket.Conn{}, 0, 0)
	writtenUntil, readUntil = zeroTunnel.browser.GetWriteReadUntil()
	assert.Zero(t, writtenUntil)
	assert.Zero(t, readUntil)
}
