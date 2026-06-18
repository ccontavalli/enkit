package enproxy

import (
	"math/rand"
	"net/http"
	"testing"
	"time"

	"github.com/ccontavalli/enkit/lib/khttp/ktest"
	"github.com/ccontavalli/enkit/proxy/httpp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func startEnproxyWithListeners(t *testing.T, ep *Enproxy) map[string]string {
	t.Helper()

	errch := make(chan error, 1)
	go func() {
		errch <- ep.RunProxy()
	}()

	require.Eventually(t, func() bool {
		ep.mu.Lock()
		listeners := append([]normalizedListenerSpec(nil), ep.listeners...)
		ep.mu.Unlock()
		for _, spec := range listeners {
			if _, ok := ep.ListenerAddr(spec.Name); !ok {
				return false
			}
		}
		return true
	}, 5*time.Second, 20*time.Millisecond)

	eps := map[string]string{}
	ep.mu.Lock()
	listeners := append([]normalizedListenerSpec(nil), ep.listeners...)
	ep.mu.Unlock()
	for _, spec := range listeners {
		addr, ok := ep.ListenerAddr(spec.Name)
		require.True(t, ok)
		eps[spec.Name] = "http://" + addr + "/"
	}

	t.Cleanup(func() {
		require.NoError(t, ep.Close())
		select {
		case err := <-errch:
			assert.NoError(t, err)
		case <-time.After(5 * time.Second):
			require.Fail(t, "timed out waiting for enproxy shutdown")
		}
	})
	return eps
}

func TestFromFlagsSynthesizesLegacyListenersIntoActiveConfig(t *testing.T) {
	flags := DefaultFlags()
	setTestHTTPFlags(flags)
	flags.Http.HttpPort = 0
	flags.Http.HttpAddress = "127.0.0.1:8080"
	flags.Http.HttpsPort = 8443
	flags.Http.HttpsAddress = "127.0.0.1"

	mods, err := RuntimeModifiersFromFlags(flags)
	require.NoError(t, err)
	mods = append(mods, WithConfig(PublicConfig("frontend.test", "/", "http://backend")))
	ep, err := New(newTestRand(), mods...)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ep.Close() })

	listeners := ep.GetActiveConfig().Config.Listeners
	require.Len(t, listeners, 2)
	assert.Equal(t, legacyHTTPListenerName, listeners[0].Name)
	assert.Equal(t, "127.0.0.1:8080", listeners[0].Bind)
	assert.Equal(t, "https", listeners[0].Redirect.Mode)
	assert.Equal(t, legacyHTTPSListenerName, listeners[1].Name)
	assert.Equal(t, "127.0.0.1:8443", listeners[1].Bind)
	assert.Equal(t, "autocert", listeners[1].TLS.Mode)
}

func TestMultipleListenersServeSameGlobalRoutes(t *testing.T) {
	backend, err := ktest.Start(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ok-listeners"))
	}))
	require.NoError(t, err)

	ep, err := New(newTestRand(), WithConfig(Config{
		Listeners: []Listener{
			{Name: "one", Bind: "127.0.0.1:0"},
			{Name: "two", Bind: "127.0.0.1:0"},
		},
		Mapping: ProxyMappings(httpp.Mapping{
			From: httpp.HostPath{Host: "frontend.test", Path: "/"},
			Auth: httpp.MappingPublic,
			To:   backend,
		}),
	}))
	require.NoError(t, err)

	listeners := startEnproxyWithListeners(t, ep)
	for _, base := range listeners {
		resp, body := GetWithHost(t, base, "frontend.test")
		require.NotNil(t, resp)
		assert.Equal(t, http.StatusOK, resp.StatusCode)
		assert.Equal(t, "ok-listeners", body)
	}
}

func TestHTTPListenerRedirectsToHTTPS(t *testing.T) {
	cache := t.TempDir()
	backend, err := ktest.Start(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ok-redirect"))
	}))
	require.NoError(t, err)

	ep, err := New(newTestRand(), WithConfig(Config{
		Listeners: []Listener{
			{Name: "http", Bind: "127.0.0.1:0", Redirect: ListenerRedirect{Mode: "https"}},
			{Name: "https", Bind: "127.0.0.1:0", TLS: ListenerTLS{Mode: "autocert"}, Autocert: ListenerAutocert{Cache: cache}},
		},
		Mapping: ProxyMappings(httpp.Mapping{
			From: httpp.HostPath{Host: "frontend.test", Path: "/"},
			Auth: httpp.MappingPublic,
			To:   backend,
		}),
	}))
	require.NoError(t, err)

	listeners := startEnproxyWithListeners(t, ep)
	req, err := http.NewRequest(http.MethodGet, listeners["http"]+"hello?x=1", nil)
	require.NoError(t, err)
	req.Host = "frontend.test"
	client := &http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()

	assert.Equal(t, http.StatusPermanentRedirect, resp.StatusCode)
	assert.Equal(t, "https://frontend.test/hello?x=1", resp.Header.Get("Location"))
}

func TestHTTPListenerRedirectsToURL(t *testing.T) {
	backend, err := ktest.Start(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ok-redirect-url"))
	}))
	require.NoError(t, err)

	ep, err := New(newTestRand(), WithConfig(Config{
		Listeners: []Listener{
			{Name: "http", Bind: "127.0.0.1:0", Redirect: ListenerRedirect{Mode: "url", URL: "https://elsewhere.test"}},
		},
		Mapping: ProxyMappings(httpp.Mapping{
			From: httpp.HostPath{Host: "frontend.test", Path: "/"},
			Auth: httpp.MappingPublic,
			To:   backend,
		}),
	}))
	require.NoError(t, err)

	listeners := startEnproxyWithListeners(t, ep)
	req, err := http.NewRequest(http.MethodGet, listeners["http"]+"hello?x=1", nil)
	require.NoError(t, err)
	req.Host = "frontend.test"
	client := &http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()

	assert.Equal(t, http.StatusPermanentRedirect, resp.StatusCode)
	assert.Equal(t, "https://elsewhere.test/hello?x=1", resp.Header.Get("Location"))
}

func TestValidateConfigRejectsInvalidRedirectURL(t *testing.T) {
	ep, err := New(newTestRand(), WithConfig(PublicConfig("frontend.test", "/", "http://backend")))
	require.NoError(t, err)
	t.Cleanup(func() { _ = ep.Close() })

	_, _, err = ep.ValidateConfigStruct(Config{
		Listeners: []Listener{{Name: "http", Bind: "127.0.0.1:0", Redirect: ListenerRedirect{Mode: "url", URL: "https://elsewhere.test/base"}}},
		Mapping:   PublicConfig("frontend.test", "/", "http://backend").Mapping,
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "must not include a path")
}

func TestValidateConfigRejectsReservedLegacyListenerName(t *testing.T) {
	flags := DefaultFlags()
	setTestHTTPFlags(flags)
	flags.Http.HttpAddress = "127.0.0.1:0"
	flags.Http.HttpPort = 0
	flags.Http.HttpsPort = 0

	mods, err := RuntimeModifiersFromFlags(flags)
	require.NoError(t, err)
	mods = append(mods, WithConfig(PublicConfig("frontend.test", "/", "http://backend")))
	ep, err := New(newTestRand(), mods...)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ep.Close() })

	_, _, err = ep.ValidateConfigStruct(Config{
		Listeners: []Listener{{Name: legacyHTTPListenerName, Bind: "127.0.0.1:9000"}},
		Mapping:   PublicConfig("frontend.test", "/", "http://backend").Mapping,
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "reserved for legacy flag synthesis")
}

func TestValidateConfigRejectsDuplicateFixedListenerBind(t *testing.T) {
	ep, err := New(newTestRand(), WithConfig(PublicConfig("frontend.test", "/", "http://backend")))
	require.NoError(t, err)
	t.Cleanup(func() { _ = ep.Close() })

	_, _, err = ep.ValidateConfigStruct(Config{
		Listeners: []Listener{
			{Name: "one", Bind: "127.0.0.1:18080"},
			{Name: "two", Bind: "127.0.0.1:18080"},
		},
		Mapping: PublicConfig("frontend.test", "/", "http://backend").Mapping,
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "duplicate bind address")
}

func newTestRand() *rand.Rand {
	return rand.New(rand.NewSource(1))
}
