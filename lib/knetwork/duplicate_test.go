package knetwork

import (
	"io"
	"net"
	"testing"
	"time"

	"github.com/ccontavalli/enkit/lib/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDuplicateListener(t *testing.T) {
	original, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer original.Close()

	duplicate, err := DuplicateListener(original)
	require.NoError(t, err)

	assert.Equal(t, original.Addr().String(), duplicate.Addr().String())
	assert.NoError(t, duplicate.Close())
	conn, err := net.Dial("tcp", original.Addr().String())
	require.NoError(t, err)
	assert.NoError(t, conn.Close())
}

func TestDuplicateListenerAcceptsConnectionsAndDoesNotLeakFDs(t *testing.T) {
	testutil.CheckNoFDLeaks(t)

	original, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer original.Close()

	duplicate, err := DuplicateListener(original)
	require.NoError(t, err)
	defer duplicate.Close()

	accepted := make(chan net.Conn, 1)
	acceptErr := make(chan error, 1)
	go func() {
		conn, err := duplicate.Accept()
		if err != nil {
			acceptErr <- err
			return
		}
		accepted <- conn
	}()

	client, err := net.Dial("tcp", duplicate.Addr().String())
	require.NoError(t, err)
	defer client.Close()

	var server net.Conn
	select {
	case server = <-accepted:
	case err := <-acceptErr:
		t.Fatalf("Accept() failed: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for duplicate listener to accept")
	}
	defer server.Close()

	require.NoError(t, client.SetDeadline(time.Now().Add(2*time.Second)))
	require.NoError(t, server.SetDeadline(time.Now().Add(2*time.Second)))

	_, err = client.Write([]byte("ping"))
	require.NoError(t, err)
	serverBuf := make([]byte, 4)
	_, err = io.ReadFull(server, serverBuf)
	require.NoError(t, err)
	assert.Equal(t, []byte("ping"), serverBuf)

	_, err = server.Write([]byte("pong"))
	require.NoError(t, err)
	clientBuf := make([]byte, 4)
	_, err = io.ReadFull(client, clientBuf)
	require.NoError(t, err)
	assert.Equal(t, []byte("pong"), clientBuf)
}
