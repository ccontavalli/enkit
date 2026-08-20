package ptunnel

import (
	"bytes"
	"encoding/binary"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/ccontavalli/enkit/proxy/nasshp"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWindowDefaultsAndLimits(t *testing.T) {
	flags := DefaultFlags()
	assert.Equal(t, 1<<20, flags.MaxSendWindow)
	assert.Equal(t, 1<<20, flags.MaxReceiveWindow)

	pool := nasshp.NewBufferPool(64)
	_, err := NewTunnel(pool, WithWindowSize(1<<24, 1024))
	assert.Error(t, err)
	_, err = NewTunnel(pool, WithWindowSize(1024, 1<<24))
	assert.Error(t, err)
	tunnel, err := NewTunnel(pool, WithWindowSize((1<<24)-1, (1<<24)-1))
	require.NoError(t, err)
	tunnel.Close()
}

func TestLatencyReports(t *testing.T) {
	for _, report := range []string{"A:0", "A:123", "R:999\n"} {
		assert.NoError(t, consumeLatencyReport(strings.NewReader(report)), report)
	}
	for _, report := range []string{"", "X:1", "A:", "A:-1", "A:not-a-number"} {
		assert.Error(t, consumeLatencyReport(strings.NewReader(report)), report)
	}
}

func TestBrowserSendUsesUpstreamMessageLimit(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	serverConn := make(chan *websocket.Conn, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		require.NoError(t, err)
		serverConn <- conn
	}))
	defer server.Close()

	serverURL, err := url.Parse(server.URL)
	require.NoError(t, err)
	serverURL.Scheme = "ws"
	client, _, err := websocket.DefaultDialer.Dial(serverURL.String(), nil)
	require.NoError(t, err)
	peer := <-serverConn
	defer peer.Close()

	pool := nasshp.NewBufferPool(8192)
	tunnel, err := NewTunnel(pool)
	require.NoError(t, err)
	defer tunnel.Close()
	tunnel.Attach(client, 0, 0)

	payload := bytes.Repeat([]byte("nassh"), 20000)
	sendDone := make(chan error, 1)
	go func() { sendDone <- tunnel.Send(bytes.NewReader(payload)) }()

	var received []byte
	for len(received) < len(payload) {
		messageType, message, err := peer.ReadMessage()
		require.NoError(t, err)
		if messageType != websocket.BinaryMessage {
			continue
		}
		require.GreaterOrEqual(t, len(message), 4)
		assert.LessOrEqual(t, len(message), maxMessageSize)
		assert.Zero(t, binary.BigEndian.Uint32(message[:4]))
		received = append(received, message[4:]...)
	}
	assert.Equal(t, payload, received)
	assert.ErrorIs(t, <-sendDone, io.EOF)
}
