package knetwork

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestListenerBindIsEphemeral(t *testing.T) {
	tests := []struct {
		name string
		bind string
		want bool
	}{
		{name: "empty listen address", bind: "", want: true},
		{name: "wildcard ephemeral", bind: ":0", want: true},
		{name: "wildcard empty port", bind: ":", want: true},
		{name: "ipv4 ephemeral", bind: "127.0.0.1:0", want: true},
		{name: "ipv4 empty port", bind: "127.0.0.1:", want: true},
		{name: "ipv6 ephemeral", bind: "[::1]:0", want: true},
		{name: "fixed port", bind: "127.0.0.1:443", want: false},
		{name: "missing port", bind: "127.0.0.1", want: false},
		{name: "invalid", bind: "not a bind address", want: false},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			assert.Equal(t, test.want, ListenerBindIsEphemeral(test.bind))
		})
	}
}

func TestListenerKey(t *testing.T) {
	assert.Equal(t, "bind:127.0.0.1:1313", ListenerKey("one", "127.0.0.1:1313"))
	assert.Equal(t, ListenerKey("one", "127.0.0.1:1313"), ListenerKey("two", "127.0.0.1:1313"))

	assert.Equal(t, "ephemeral:one 127.0.0.1:0", ListenerKey("one", "127.0.0.1:0"))
	assert.NotEqual(t, ListenerKey("one", "127.0.0.1:0"), ListenerKey("two", "127.0.0.1:0"))
	assert.Equal(t, ListenerKey("one", "127.0.0.1:0"), ListenerKey("one", "127.0.0.1:0"))
}
