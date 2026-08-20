package ptunnel

import (
	"encoding/binary"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/ccontavalli/enkit/proxy/nasshp"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAckOnlyMessageIsDelivered(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	serverConn := make(chan *websocket.Conn, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		require.NoError(t, err)
		serverConn <- conn
	}))
	defer server.Close()

	serverURL, _ := url.Parse(server.URL)
	serverURL.Scheme = "ws"
	client, _, err := websocket.DefaultDialer.Dial(serverURL.String(), nil)
	require.NoError(t, err)
	peer := <-serverConn
	defer peer.Close()

	timeouts := DefaultTimeouts()
	timeouts.BrowserAckInterval = 50 * time.Millisecond
	tunnel, err := NewTunnel(nasshp.NewBufferPool(8192), WithTimeouts(timeouts))
	require.NoError(t, err)
	defer tunnel.Close()
	tunnel.Attach(client, 0, 0)

	message := make([]byte, 5)
	message[4] = 'x'
	require.NoError(t, peer.WriteMessage(websocket.BinaryMessage, message))
	require.NoError(t, peer.SetReadDeadline(time.Now().Add(time.Second)))
	_, ack, err := peer.ReadMessage()
	require.NoError(t, err)
	require.Len(t, ack, 4)
	assert.Equal(t, uint32(1), binary.BigEndian.Uint32(ack))
}
