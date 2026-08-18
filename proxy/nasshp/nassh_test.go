package nasshp

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ccontavalli/enkit/lib/khttp"
	"github.com/ccontavalli/enkit/lib/khttp/ktest"
	"github.com/ccontavalli/enkit/lib/khttp/protocol"
	"github.com/ccontavalli/enkit/lib/logger"
	"github.com/ccontavalli/enkit/lib/oauth"
	"github.com/ccontavalli/enkit/lib/oauth/authorization"
	"github.com/ccontavalli/enkit/lib/srand"
	"github.com/ccontavalli/enkit/lib/token"
	"github.com/ccontavalli/enkit/proxy/utils"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type Acceptor struct {
	c chan net.Conn
}

func TestAllowLogIDIncludesContextCredentials(t *testing.T) {
	request := httptest.NewRequest(http.MethodGet, "/proxy", nil)
	request = request.WithContext(oauth.SetCredentials(
		request.Context(),
		&oauth.CredentialsCookie{Identity: oauth.Identity{
			Username:     "alice",
			Organization: "example.test",
		}},
	))
	proxy := &NasshProxy{}

	logID, _, allowed := proxy.allow(
		&AllowErrors{},
		request,
		httptest.NewRecorder(),
		"",
		"host.example.test:22",
	)

	assert.True(t, allowed)
	assert.Contains(t, logID, "[alice@example.test]")
}

func TestAllowProvidesResolvedDestinationToRouteAuthorizer(t *testing.T) {
	request := httptest.NewRequest(http.MethodGet, "/proxy", nil)
	creds := &oauth.CredentialsCookie{Identity: oauth.Identity{Username: "alice"}}
	var destination authorization.Destination
	routeAuthorizer := authorization.AuthorizerFunc(func(ctx context.Context, identity oauth.Identity) error {
		assert.Equal(t, creds.Identity, identity)
		var found bool
		destination, found = authorization.GetDestination(ctx)
		require.True(t, found)
		return nil
	})
	request = request.WithContext(SetAuthorizer(
		oauth.SetCredentials(request.Context(), creds),
		routeAuthorizer,
	))
	proxy := &NasshProxy{timeouts: DefaultTimeouts(), authorizer: authorization.AuthorizerFunc(
		func(context.Context, oauth.Identity) error {
			return authorization.ErrDenied
		},
	)}

	_, authorizedHostport, allowed := proxy.allow(
		&AllowErrors{},
		request,
		httptest.NewRecorder(),
		"",
		"127.0.0.1:22",
	)

	assert.True(t, allowed)
	assert.Equal(t, "127.0.0.1:22", authorizedHostport)
	assert.Equal(t, "tcp", destination.Protocol)
	assert.Equal(t, "127.0.0.1", destination.Hostname)
	assert.Equal(t, netip.MustParseAddr("127.0.0.1"), destination.IP)
	assert.Equal(t, uint16(22), destination.Port)
}

func TestAllowDistinguishesDenialFromAuthorizationFailure(t *testing.T) {
	tests := []struct {
		name        string
		err         error
		status      int
		denied      uint64
		unavailable uint64
	}{
		{
			name:   "denied",
			err:    authorization.ErrDenied,
			status: http.StatusUnauthorized,
			denied: 1,
		},
		{
			name:        "unavailable",
			err:         errors.New("policy database unavailable"),
			status:      http.StatusServiceUnavailable,
			unavailable: 1,
		},
	}
	for _, current := range tests {
		t.Run(current.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, "/proxy", nil)
			request = request.WithContext(oauth.SetCredentials(
				request.Context(),
				&oauth.CredentialsCookie{Identity: oauth.Identity{Username: "alice"}},
			))
			proxy := &NasshProxy{
				log:      &logger.DefaultLogger{Printer: t.Logf},
				timeouts: DefaultTimeouts(),
				authorizer: authorization.AuthorizerFunc(
					func(context.Context, oauth.Identity) error { return current.err },
				),
			}
			counters := &AllowErrors{}
			recorder := httptest.NewRecorder()

			_, _, allowed := proxy.allow(counters, request, recorder, "", "127.0.0.1:22")

			assert.False(t, allowed)
			assert.Equal(t, current.status, recorder.Code)
			assert.Equal(t, current.denied, counters.Unauthorized.Get())
			assert.Equal(t, current.unavailable, counters.AuthorizationUnavailable.Get())
		})
	}
}

func (mc *Acceptor) Get() net.Conn {
	return <-mc.c
}

func (mc *Acceptor) Accept(ln net.Listener) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			log.Printf("ACCEPT FAILED - %s", err)
			return
		}
		mc.c <- conn
	}

}

func Listener() (int, *Acceptor, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, nil, err
	}
	port := ln.Addr().(*net.TCPAddr).Port

	mc := &Acceptor{c: make(chan net.Conn, 16)}
	go mc.Accept(ln)

	return port, mc, err
}

type fakeSRVResolver struct {
	port string
}

func (r *fakeSRVResolver) Resolve(host, port string) (string, string, error) {
	return host, r.port, nil
}

var wisdom = "Nowadays, anyone who wishes to combat lies and ignorance and to write the truth must overcome at least five difficulties. He must have the courage to write the truth when truth is everywhere opposed; the keenness to recognize it, although it is everywhere concealed; the skill to manipulate it as a weapon; the judgment to select those in whose hands it will be effective; and the running to spread the truth among such persons."

func TestBasic(t *testing.T) {
	nassh, err := New(
		srand.Default,
		nil,
		WithLogging(&logger.DefaultLogger{Printer: t.Logf}),
		WithRelayHost("nassh.test"),
		WithSymmetricOptions(token.WithGeneratedSymmetricKey(0)),
		WithOriginChecker(func(r *http.Request) bool { return true }),
	)
	assert.Nil(t, err)

	mux := http.NewServeMux()
	nassh.Register(mux.Handle)

	tu, err := ktest.Start(&khttp.Dumper{Log: t.Logf, Real: mux})
	assert.Nil(t, err)
	u, err := url.Parse(tu)
	assert.Nil(t, err)

	// Get authenticated session id first.
	u.Path = "/proxy"

	// Try with invalid parameters first.
	sid := ""
	err = protocol.Get(u.String(), protocol.Read(protocol.String(&sid)))
	assert.NotNil(t, err, "%s", err)

	port, a, err := Listener()
	assert.Nil(t, err)

	// Try again with the correct parameters.
	u.RawQuery = url.Values{"host": {"127.0.0.1"}, "port": {fmt.Sprintf("%d", port)}}.Encode()
	err = protocol.Get(u.String(), protocol.Read(protocol.String(&sid)))
	require.Nil(t, err, "%s", err)
	require.NotEqual(t, "", sid)

	// Open the web socket.
	u.Scheme = "ws"
	u.Path = "/connect"
	u.RawQuery = url.Values{"sid": {strings.TrimSpace(sid)}}.Encode()

	c, r, err := websocket.DefaultDialer.Dial(u.String(), nil)
	assert.Nil(t, err)
	assert.NotNil(t, c)
	assert.NotNil(t, r)
	tcp := a.Get()

	err = c.WriteMessage(websocket.BinaryMessage, []byte("\x00\x00\x00\x00"+wisdom))
	assert.Nil(t, err)

	buffer := [8192]byte{}
	data := buffer[:]
	amount, err := tcp.Read(data)
	data = data[:amount]
	assert.Nil(t, err)
	assert.Equal(t, wisdom, string(data))
	amount, err = tcp.Write(data)
	assert.Nil(t, err)
	assert.Equal(t, len(wisdom), amount)

	_, m, err := c.ReadMessage()
	assert.Equal(t, uint32(len(wisdom)), binary.BigEndian.Uint32(m[:4]))
	assert.Equal(t, string(wisdom), string(m[4:]))

	// Acknowledge some bytes, but not all.
	err = c.WriteMessage(websocket.BinaryMessage, []byte("\x00\x00\x00\x07"+wisdom))
	assert.Nil(t, err)

	// The connection now won't write anything. But we should still get an ack back in a little time.
	_, m, err = c.ReadMessage()
	assert.Equal(t, 4, len(m))
	assert.Equal(t, uint32(len(wisdom)*2), binary.BigEndian.Uint32(m[:4]))

	// Close the connection now.
	c.Close()

	// Try to reconnect now, starting from ... somewhere in the past.
	u.RawQuery = url.Values{"sid": {strings.TrimSpace(sid)}, "pos": {fmt.Sprintf("%d", 63)}, "ack": {fmt.Sprintf("%d", 15)}}.Encode()

	c, r, err = websocket.DefaultDialer.Dial(u.String(), nil)
	assert.Nil(t, err)
	assert.NotNil(t, c)
	assert.NotNil(t, r)

	assert.Equal(t, uint64(864), nassh.counters.BrowserBytesRead.Get())
	assert.Equal(t, uint64(436), nassh.counters.BrowserBytesWrite.Get())
	assert.Equal(t, uint64(856), nassh.counters.BackendBytesWrite.Get())
	assert.Equal(t, uint64(428), nassh.counters.BackendBytesRead.Get())
}

func TestInjectResolver(t *testing.T) {
	srvResolver := &fakeSRVResolver{}
	nassh, err := New(
		srand.Default,
		nil,
		WithLogging(&logger.DefaultLogger{Printer: t.Logf}),
		WithRelayHost("nassh.test"),
		WithSymmetricOptions(token.WithGeneratedSymmetricKey(0)),
		WithOriginChecker(func(r *http.Request) bool { return true }),
		WithResolver(MultiResolver([]Resolver{
			&FailEmptyHost{},
			srvResolver, // Inject a fake resolver to translate the port
			&FailEmptyPort{},
		})),
	)
	assert.Nil(t, err)

	mux := http.NewServeMux()
	nassh.Register(mux.Handle)

	tu, err := ktest.Start(&khttp.Dumper{Log: t.Logf, Real: mux})
	assert.Nil(t, err)
	u, err := url.Parse(tu)
	assert.Nil(t, err)

	// Get authenticated session id first.
	u.Path = "/proxy"

	port, a, err := Listener()
	assert.Nil(t, err)
	srvResolver.port = strconv.Itoa(port)

	port = port

	// Omitting the port won't cause a failure since the port is overridden by the
	// injected resolver
	sid := ""
	u.RawQuery = url.Values{"host": {"127.0.0.1"}}.Encode()
	err = protocol.Get(u.String(), protocol.Read(protocol.String(&sid)))
	require.Nil(t, err, "%s", err)
	require.NotEqual(t, "", sid)

	// Open the web socket.
	u.Scheme = "ws"
	u.Path = "/connect"
	u.RawQuery = url.Values{"sid": {strings.TrimSpace(sid)}}.Encode()

	c, r, err := websocket.DefaultDialer.Dial(u.String(), nil)
	assert.Nil(t, err)
	assert.NotNil(t, c)
	assert.NotNil(t, r)
	tcp := a.Get()

	err = c.WriteMessage(websocket.BinaryMessage, []byte("\x00\x00\x00\x00"+wisdom))
	assert.Nil(t, err)

	buffer := [8192]byte{}
	data := buffer[:]
	amount, err := tcp.Read(data)
	data = data[:amount]
	assert.Nil(t, err)
	assert.Equal(t, wisdom, string(data))
	amount, err = tcp.Write(data)
	assert.Nil(t, err)
	assert.Equal(t, len(wisdom), amount)

	_, m, err := c.ReadMessage()
	assert.Equal(t, uint32(len(wisdom)), binary.BigEndian.Uint32(m[:4]))
	assert.Equal(t, string(wisdom), string(m[4:]))
}

func TestNewAllowsMissingRelayHost(t *testing.T) {
	nassh, err := New(
		srand.Default,
		nil,
		WithLogging(&logger.DefaultLogger{Printer: t.Logf}),
		WithSymmetricOptions(token.WithGeneratedSymmetricKey(0)),
	)
	require.NoError(t, err)
	require.NotNil(t, nassh)
}

func TestServeCookieRequiresRelayHost(t *testing.T) {
	nassh, err := New(
		srand.Default,
		nil,
		WithLogging(&logger.DefaultLogger{Printer: t.Logf}),
		WithSymmetricOptions(token.WithGeneratedSymmetricKey(0)),
	)
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodGet, "/cookie?ext=test-ext&path=html/nassh.html", nil)
	rec := httptest.NewRecorder()
	nassh.ServeCookie(rec, req)

	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.Contains(t, rec.Body.String(), "relay host is not configured")
}

type FakeTime struct {
	c     *sync.Cond
	mu    sync.Mutex
	now   time.Time
	chans []chan time.Time
}

func NewFakeTime() *FakeTime {
	// Just a fixed point in time.
	s, _ := time.Parse(time.RFC3339, "2006-01-02T15:04:05Z")
	ft := &FakeTime{now: s}
	ft.c = sync.NewCond(&ft.mu)
	return ft
}

func (ft *FakeTime) Now() time.Time {
	return ft.now
}

func (ft *FakeTime) After(time.Duration) <-chan time.Time {
	ch := make(chan time.Time, 1)

	ft.c.L.Lock()
	defer ft.c.L.Unlock()
	ft.chans = append(ft.chans, ch)
	ft.c.Broadcast()

	return ch
}

// Advance advances the time by the specified add amount.
//
// If count is != 0, Advance won't return until After() has
// been called at least 'count' times.
//
// When time.After() is used in a loop, this is useful to ensure
// that the loop has completed, and went back to sleep waiting
// for the next time to expire.
func (ft *FakeTime) Advance(count int, add time.Duration) {
	ft.now = ft.now.Add(add)

	ft.c.L.Lock()
	defer ft.c.L.Unlock()
	for len(ft.chans) < count {
		ft.c.Wait()
	}

	for _, ch := range ft.chans {
		// Don't block if channel is full.
		select {
		case ch <- ft.now:
		default:
		}
	}
}

// WaitCounter waits for up to 5 seconds for a counter to reach
// or exceed the specified value.
//
// Retruns false in case of timeout, true otherwise.
func WaitCounter(c *utils.Counter, expected uint64) bool {
	start := time.Now()
	for {
		value := c.Get()
		if value >= expected {
			return true
		}
		time.Sleep(100 * time.Millisecond)
		if time.Now().Sub(start) > time.Second*5 {
			return false
		}
	}

}

func TestExpire(t *testing.T) {
	ep := DefaultExpirationPolicy()
	ft := NewFakeTime()
	counters := &ExpireCounters{}
	sessions := &sessions{}
	wg := &sync.WaitGroup{}

	// A bit contrieved, but runs the Expire() function until
	// the returned cancel() function is invoked, while waiting
	// for the goroutine to complete.
	expire := func() func() {
		ctx, cancel := context.WithCancel(context.Background())
		go func() {
			wg.Add(1)
			ep.Expire(ctx, ft, sessions, counters)
			wg.Done()
		}()

		return func() {
			cancel()
			wg.Wait()
		}
	}

	// Just test that the test code is reasonable: nothing happened.
	cancel := expire()
	assert.True(t, WaitCounter(&counters.ExpireRuns, 1))
	cancel()
	assert.Equal(t, ExpireCounters{ExpireRuns: 1}, *counters)

	// Create a bunch of sessions.
	bc := &ReadWriterCounters{}
	nb := func() *readWriter { return newReadWriter(logger.Nil, nil, nil, bc) }
	s0, s1, s2, s3 := nb(), nb(), nb(), nb()
	sessions.Create("0", s0)
	sessions.Create("1", s1)
	sessions.Create("2", s2)
	sessions.Create("3", s3)
	assert.Equal(t, uint64(4), sessions.Created.Get()-sessions.Deleted.Get())

	// Run an expire loop with no orphaned sessions and see what happens.
	cancel = expire()
	ft.Advance(2, 15*time.Minute)
	assert.True(t, WaitCounter(&counters.ExpireRuns, 3))
	cancel()

	// This would kill some sessions, except all sessions are active.
	ep.OrphanThreshold = 1
	ep.RuthlessThreshold = 2

	cancel = expire()
	ft.Advance(4, 15*time.Minute)
	assert.True(t, WaitCounter(&counters.ExpireRuns, 5))
	cancel()
	// Yay! No sessions killed.
	assert.Equal(t, ExpireCounters{ExpireRuns: 5, ExpireAboveOrphanThresholdRuns: 1, ExpireAboveOrphanThresholdTotal: 4}, *counters)

	// See above: at most 1 orphan, if more than 2 we become ruthless.
	// We create 3 orphans.
	// - Oldest should be ruthlessly killed. Getting us to 2 orphans, and out of ruthless mode.
	// - Second oldest session is still killed, as it has been opened > OrphanLimit.
	// - Third oldest session is more recent than OrphanLimit, we are not in ruthless mode,
	//   so it should be preserved.
	pt1 := ft.Now().Add(-3 * ep.OrphanLimit)
	s2.browser.paused.Set(pt1)
	pt2 := ft.Now().Add(-2 * ep.OrphanLimit)
	s0.browser.paused.Set(pt2)
	s1.browser.paused.Set(ft.Now().Add(-60 * time.Minute))

	cancel = expire()
	ft.Advance(6, 15*time.Minute)
	assert.True(t, WaitCounter(&counters.ExpireRuns, 7))
	cancel()

	assert.Equal(t, ExpireCounters{ExpireRuns: 7, ExpireAboveOrphanThresholdRuns: 2, ExpireAboveOrphanThresholdTotal: 8, ExpireAboveOrphanThresholdFound: 3, ExpireOrphanClosed: 1, ExpireRuthlessClosed: 1, ExpireYoungest: utils.Counter(pt2.UnixNano()), ExpireLifetimeTotal: utils.Counter(ft.Now().Sub(pt1).Seconds() + ft.Now().Sub(pt2).Seconds())}, *counters)
}
