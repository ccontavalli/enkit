package enproxy

import (
	"context"
	cryptorand "crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"math/big"
	"math/rand"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ccontavalli/enkit/lib/khttp/ktest"
	"github.com/ccontavalli/enkit/lib/khttp/multiserver"
	"github.com/ccontavalli/enkit/lib/srand"
	controlpb "github.com/ccontavalli/enkit/proxy/enproxy/proto"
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
	assertActiveWarningContains(t, ep, "using autocert because --cert-cache is set")
	assertActiveWarningContains(t, ep, "set both --tls-cert-data and --tls-cert-key to use certificates from disk")
}

func TestFromFlagsStaticCertTakesPrecedenceOverDefaultAutocertCache(t *testing.T) {
	flags := DefaultFlags()
	setTestHTTPFlags(flags)
	flags.Http.HttpsAddress = "127.0.0.1:0"
	certPEM, keyPEM := selfSignedListenerCert(t)
	flags.Http.TLS.CertData = certPEM
	flags.Http.TLS.CertKey = keyPEM
	require.NotEmpty(t, flags.Http.Cache)

	mods, err := RuntimeModifiersFromFlags(flags)
	require.NoError(t, err)
	mods = append(mods, WithConfig(PublicConfig("frontend.test", "/", "http://backend")))
	ep, err := New(newTestRand(), mods...)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ep.Close() })

	listeners := ep.GetActiveConfig().Config.Listeners
	require.Len(t, listeners, 2)
	https := listeners[1]
	assert.Equal(t, legacyHTTPSListenerName, https.Name)
	assert.Equal(t, "cert", https.TLS.Mode)
	assert.NotEmpty(t, https.TLS.CertData)
	assert.NotEmpty(t, https.TLS.CertKey)
	assert.Empty(t, https.Autocert.Cache)
	assert.Empty(t, https.Autocert.Domains)
	assertActiveWarningContains(t, ep, "using certificates from disk loaded through --tls-cert-data/--tls-cert-key")
	assertActiveWarningContains(t, ep, "static certificates take precedence over --cert-cache")
	assertActiveWarningContains(t, ep, "omit both static certificate flags and set --cert-cache/--cert-domains")
}

func TestFromFlagsDisabledLegacyHTTPSExplainsCertificateFlags(t *testing.T) {
	flags := DefaultFlags()
	setTestHTTPFlags(flags)
	flags.Http.HttpsAddress = "127.0.0.1:0"
	flags.Http.Cache = ""

	mods, err := RuntimeModifiersFromFlags(flags)
	require.NoError(t, err)
	mods = append(mods, WithConfig(PublicConfig("frontend.test", "/", "http://backend")))
	ep, err := New(newTestRand(), mods...)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ep.Close() })

	listeners := ep.GetActiveConfig().Config.Listeners
	require.Len(t, listeners, 2)
	assert.Equal(t, legacyHTTPSListenerName, listeners[1].Name)
	assert.Equal(t, "disabled", listeners[1].TLS.Mode)
	assertActiveWarningContains(t, ep, "serving without TLS certificates because --cert-cache is empty")
	assertActiveWarningContains(t, ep, "set both --tls-cert-data and --tls-cert-key to use certificates from disk")
	assertActiveWarningContains(t, ep, "set --cert-cache and --cert-domains to use autocert")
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

func TestListenersServeConfiguredMuxes(t *testing.T) {
	publicBackend, err := ktest.Start(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("public"))
	}))
	require.NoError(t, err)
	adminBackend, err := ktest.Start(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("admin"))
	}))
	require.NoError(t, err)

	ep, err := New(newTestRand(), WithConfig(Config{
		Listeners: []Listener{
			{Name: "public", Bind: "127.0.0.1:0", Muxes: []string{"public"}},
			{Name: "admin", Bind: "127.0.0.1:0", Muxes: []string{"admin"}},
			{Name: "combined", Bind: "127.0.0.1:0", Muxes: []string{"admin", "public"}},
		},
		Muxes: map[string]Mux{
			"public": {
				Mapping: ProxyMappings(httpp.Mapping{
					From: httpp.HostPath{Host: "frontend.test", Path: "/public"},
					Auth: httpp.MappingPublic,
					To:   publicBackend,
				}),
			},
			"admin": {
				Mapping: ProxyMappings(httpp.Mapping{
					From: httpp.HostPath{Host: "frontend.test", Path: "/admin"},
					Auth: httpp.MappingPublic,
					To:   adminBackend,
				}),
			},
		},
	}))
	require.NoError(t, err)

	listeners := startEnproxyWithListeners(t, ep)
	_, body := GetWithHost(t, listeners["public"]+"public", "frontend.test")
	assert.Equal(t, "public", body)
	_, body = GetWithHost(t, listeners["admin"]+"admin", "frontend.test")
	assert.Equal(t, "admin", body)
	_, body = GetWithHost(t, listeners["combined"]+"admin", "frontend.test")
	assert.Equal(t, "admin", body)
	_, body = GetWithHost(t, listeners["combined"]+"public", "frontend.test")
	assert.Equal(t, "public", body)
}

func TestListenerMuxesAreCombinedIntoSingleRouteTable(t *testing.T) {
	firstBackend, err := ktest.Start(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("first"))
	}))
	require.NoError(t, err)
	secondBackend, err := ktest.Start(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("second"))
	}))
	require.NoError(t, err)

	ep, err := New(newTestRand(), WithConfig(Config{
		Listeners: []Listener{{Name: "ordered", Bind: "127.0.0.1:0", Muxes: []string{"first", "second"}}},
		Muxes: map[string]Mux{
			"first": {
				Mapping: ProxyMappings(httpp.Mapping{
					From: httpp.HostPath{Host: "frontend.test", Path: "/app/"},
					Auth: httpp.MappingPublic,
					To:   firstBackend,
				}),
			},
			"second": {
				Mapping: ProxyMappings(httpp.Mapping{
					From: httpp.HostPath{Host: "frontend.test", Path: "/app/exact"},
					Auth: httpp.MappingPublic,
					To:   secondBackend,
				}),
			},
		},
	}))
	require.NoError(t, err)

	listeners := startEnproxyWithListeners(t, ep)
	req, err := http.NewRequest(http.MethodGet, listeners["ordered"]+"app/exact", nil)
	require.NoError(t, err)
	req.Host = "frontend.test"
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	bodyBytes, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, "second", string(bodyBytes))
}

func TestListenerMuxesPreserveMuxiePathPatterns(t *testing.T) {
	for _, tc := range []struct {
		name        string
		routePath   string
		requestPath string
	}{
		{name: "param", routePath: "/users/:id", requestPath: "/users/123"},
		{name: "wildcard", routePath: "/files/*name", requestPath: "/files/a/b"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			nativeBackend, err := ktest.Start(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte("native"))
			}))
			require.NoError(t, err)
			fallbackBackend, err := ktest.Start(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte("fallback"))
			}))
			require.NoError(t, err)

			ep, err := New(newTestRand(), WithConfig(Config{
				Listeners: []Listener{{Name: "ordered", Bind: "127.0.0.1:0", Muxes: []string{"native", "fallback"}}},
				Muxes: map[string]Mux{
					"native": {
						Mapping: ProxyMappings(httpp.Mapping{
							From: httpp.HostPath{Host: "frontend.test", Path: tc.routePath},
							Auth: httpp.MappingPublic,
							To:   nativeBackend,
						}),
					},
					"fallback": {
						Mapping: ProxyMappings(httpp.Mapping{
							From: httpp.HostPath{Host: "frontend.test", Path: "/*"},
							Auth: httpp.MappingPublic,
							To:   fallbackBackend,
						}),
					},
				},
			}))
			require.NoError(t, err)

			listeners := startEnproxyWithListeners(t, ep)
			resp, body := GetWithHost(t, listeners["ordered"]+strings.TrimPrefix(tc.requestPath, "/"), "frontend.test")
			require.NotNil(t, resp)
			assert.Equal(t, http.StatusOK, resp.StatusCode)
			assert.Equal(t, "native", body)
		})
	}
}

func TestValidateConfigNormalizesImplicitDefaultMux(t *testing.T) {
	ep, err := New(newTestRand(), WithConfig(PublicConfig("frontend.test", "/", "http://backend")))
	require.NoError(t, err)
	t.Cleanup(func() { _ = ep.Close() })

	desired := PublicConfig("frontend.test", "/", "http://backend")
	desired.Listeners = []Listener{{Name: "http", Bind: "127.0.0.1:0"}}
	normalized, _, _, err := ep.ValidateConfigStruct(desired)
	require.NoError(t, err)
	require.Len(t, normalized.Listeners, 1)
	assert.Equal(t, []string{defaultMuxName}, normalized.Listeners[0].Muxes)
}

func TestValidateConfigRejectsUnknownListenerMux(t *testing.T) {
	ep, err := New(newTestRand(), WithConfig(PublicConfig("frontend.test", "/", "http://backend")))
	require.NoError(t, err)
	t.Cleanup(func() { _ = ep.Close() })

	_, _, _, err = ep.ValidateConfigStruct(Config{
		Listeners: []Listener{{Name: "http", Bind: "127.0.0.1:0", Muxes: []string{"missing"}}},
		Muxes: map[string]Mux{
			"public": {Mapping: PublicConfig("frontend.test", "/", "http://backend").Mapping},
		},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), `unknown mux "missing"`)
}

func TestValidateConfigRejectsInvalidListenerMuxList(t *testing.T) {
	ep, err := New(newTestRand(), WithConfig(PublicConfig("frontend.test", "/", "http://backend")))
	require.NoError(t, err)
	t.Cleanup(func() { _ = ep.Close() })

	for _, tc := range []struct {
		name  string
		muxes []string
		want  string
	}{
		{name: "empty", muxes: []string{"public", " "}, want: "listener mux entry 1 is empty"},
		{name: "duplicate", muxes: []string{"public", " public "}, want: `listener mux "public" is listed more than once`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, _, err = ep.ValidateConfigStruct(Config{
				Listeners: []Listener{{Name: "http", Bind: "127.0.0.1:0", Muxes: tc.muxes}},
				Muxes: map[string]Mux{
					"public": {Mapping: PublicConfig("frontend.test", "/", "http://backend").Mapping},
				},
			})
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
		})
	}
}

func TestValidateConfigRejectsDuplicateCombinedListenerMuxRoutes(t *testing.T) {
	ep, err := New(newTestRand(), WithConfig(PublicConfig("frontend.test", "/", "http://backend")))
	require.NoError(t, err)
	t.Cleanup(func() { _ = ep.Close() })

	_, _, _, err = ep.ValidateConfigStruct(Config{
		Listeners: []Listener{{Name: "http", Bind: "127.0.0.1:0", Muxes: []string{"first", "second"}}},
		Muxes: map[string]Mux{
			"first": {Mapping: ProxyMappings(httpp.Mapping{
				From: httpp.HostPath{Host: "frontend.test", Path: "/same"},
				Auth: httpp.MappingPublic,
				To:   "http://backend-one",
			})},
			"second": {Mapping: ProxyMappings(httpp.Mapping{
				From: httpp.HostPath{Host: "frontend.test", Path: "/same"},
				Auth: httpp.MappingPublic,
				To:   "http://backend-two",
			})},
		},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), `listener "http" combines duplicate route "/same"`)
}

func TestValidateConfigRejectsAmbiguousDefaultMux(t *testing.T) {
	ep, err := New(newTestRand(), WithConfig(PublicConfig("frontend.test", "/", "http://backend")))
	require.NoError(t, err)
	t.Cleanup(func() { _ = ep.Close() })

	desired := PublicConfig("frontend.test", "/", "http://backend")
	desired.Muxes = map[string]Mux{
		defaultMuxName: {Mapping: PublicConfig("frontend.test", "/other", "http://backend").Mapping},
	}
	_, _, _, err = ep.ValidateConfigStruct(desired)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "top-level mapping")
}

func TestRouteOnlyApplyReloadsListenerServerGeneration(t *testing.T) {
	firstBackend, err := ktest.Start(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("first"))
	}))
	require.NoError(t, err)
	secondBackend, err := ktest.Start(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("second"))
	}))
	require.NoError(t, err)

	initial := PublicConfig("frontend.test", "/", firstBackend)
	initial.Listeners = []Listener{{Name: "http", Bind: "127.0.0.1:0"}}
	ep, err := New(newTestRand(), WithConfig(initial))
	require.NoError(t, err)
	listeners := startEnproxyWithListeners(t, ep)

	ep.mu.Lock()
	before := ep.server.Generation()
	ep.mu.Unlock()

	updated := PublicConfig("frontend.test", "/", secondBackend)
	updated.Listeners = []Listener{{Name: "http", Bind: "127.0.0.1:0"}}
	require.NoError(t, ep.ApplyConfigStruct(updated))

	ep.mu.Lock()
	after := ep.server.Generation()
	ep.mu.Unlock()
	assert.Equal(t, before+1, after)

	_, body := GetWithHost(t, listeners["http"], "frontend.test")
	assert.Equal(t, "second", body)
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

	_, _, _, err = ep.ValidateConfigStruct(Config{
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

	_, _, _, err = ep.ValidateConfigStruct(Config{
		Listeners: []Listener{{Name: legacyHTTPListenerName, Bind: "127.0.0.1:9000"}},
		Mapping:   PublicConfig("frontend.test", "/", "http://backend").Mapping,
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "reserved for legacy flag synthesis")
}

func TestControlConfigFormatsOmitSynthesizedLegacyListeners(t *testing.T) {
	flags := DefaultFlags()
	setTestHTTPFlags(flags)

	mods, err := RuntimeModifiersFromFlags(flags)
	require.NoError(t, err)
	mods = append(mods, WithConfig(Config{
		Mapping: []Mapping{ControlMapping("", "/control")},
	}))
	ep, err := New(newTestRand(), mods...)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ep.Close() })

	require.Len(t, ep.GetActiveConfig().Config.Listeners, 1)
	assert.Equal(t, legacyHTTPListenerName, ep.GetActiveConfig().Config.Listeners[0].Name)

	service := newControlService(ep)
	active, err := service.GetActiveConfig(context.Background(), &controlpb.GetActiveConfigRequest{
		Format: "yaml",
	})
	require.NoError(t, err)
	assert.NotContains(t, active.GetConfigText(), legacyHTTPListenerName)
	assert.NotContains(t, active.GetJsonConfigText(), legacyHTTPListenerName)
	assert.Contains(t, active.GetEffectiveConfigText(), legacyHTTPListenerName)
	assert.Contains(t, active.GetEffectiveJsonConfigText(), legacyHTTPListenerName)

	jsonResponse, err := service.ValidateConfig(context.Background(), &controlpb.ValidateConfigRequest{
		Format:       "yaml",
		OutputFormat: "json",
		ConfigText:   active.GetConfigText(),
	})
	require.NoError(t, err)
	require.True(t, jsonResponse.GetValid(), jsonResponse.GetError())
	assert.NotContains(t, jsonResponse.GetNormalizedConfigText(), legacyHTTPListenerName)
	assert.NotContains(t, jsonResponse.GetNormalizedJsonConfigText(), legacyHTTPListenerName)
	assert.Contains(t, jsonResponse.GetEffectiveConfigText(), legacyHTTPListenerName)
	assert.Contains(t, jsonResponse.GetEffectiveJsonConfigText(), legacyHTTPListenerName)

	tomlResponse, err := service.ValidateConfig(context.Background(), &controlpb.ValidateConfigRequest{
		Format:       "json",
		OutputFormat: "toml",
		ConfigText:   jsonResponse.GetNormalizedConfigText(),
	})
	require.NoError(t, err)
	require.True(t, tomlResponse.GetValid(), tomlResponse.GetError())
	assert.NotContains(t, tomlResponse.GetNormalizedConfigText(), legacyHTTPListenerName)
	assert.Contains(t, tomlResponse.GetEffectiveConfigText(), legacyHTTPListenerName)
}

func TestValidateConfigRejectsDuplicateFixedListenerBind(t *testing.T) {
	ep, err := New(newTestRand(), WithConfig(PublicConfig("frontend.test", "/", "http://backend")))
	require.NoError(t, err)
	t.Cleanup(func() { _ = ep.Close() })

	_, _, _, err = ep.ValidateConfigStruct(Config{
		Listeners: []Listener{
			{Name: "one", Bind: "127.0.0.1:18080"},
			{Name: "two", Bind: "127.0.0.1:18080"},
		},
		Mapping: PublicConfig("frontend.test", "/", "http://backend").Mapping,
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "duplicate bind address")
}

func TestControlValidateConfigIncludesListenerPlan(t *testing.T) {
	initial := PublicConfig("frontend.test", "/", "http://backend")
	initial.Listeners = []Listener{
		{Name: "keep", Bind: "127.0.0.1:0"},
		{Name: "reload", Bind: "127.0.0.1:0"},
		{Name: "close", Bind: "127.0.0.1:0"},
	}
	ep, err := New(newTestRand(), WithConfig(initial))
	require.NoError(t, err)
	startEnproxyWithListeners(t, ep)

	desired := PublicConfig("frontend.test", "/", "http://backend")
	desired.Listeners = []Listener{
		{Name: "keep", Bind: "127.0.0.1:0"},
		{Name: "reload", Bind: "127.0.0.1:0", Redirect: ListenerRedirect{Mode: "url", URL: "https://elsewhere.test"}},
		{Name: "open", Bind: "127.0.0.1:0"},
	}
	_, configText, err := marshalConfig(desired, "json")
	require.NoError(t, err)

	resp, err := newControlService(ep).ValidateConfig(context.Background(), &controlpb.ValidateConfigRequest{
		Format:     "json",
		ConfigText: configText,
	})
	require.NoError(t, err)
	require.True(t, resp.GetValid(), resp.GetError())
	entries := resp.GetListenerPlan().GetEntries()
	require.Len(t, entries, 4)
	assert.Equal(t, "close", entries[0].GetChangeOperation())
	assert.Equal(t, "close", entries[0].GetCurrent().GetName())
	assert.Nil(t, entries[0].GetDesired())
	assert.Equal(t, "reload", entries[1].GetChangeOperation())
	assert.Equal(t, "keep", entries[1].GetCurrent().GetName())
	assert.Equal(t, "keep", entries[1].GetDesired().GetName())
	assert.True(t, entries[1].GetSocketReused())
	assert.Equal(t, "reload", entries[2].GetChangeOperation())
	assert.Equal(t, "reload", entries[2].GetCurrent().GetName())
	assert.Equal(t, "reload", entries[2].GetDesired().GetName())
	assert.True(t, entries[2].GetSocketReused())
	assert.Equal(t, "open", entries[3].GetChangeOperation())
	assert.Nil(t, entries[3].GetCurrent())
	assert.Equal(t, "open", entries[3].GetDesired().GetName())
}

func TestValidateConfigWithAutocertListenerDoesNotCreateCacheDir(t *testing.T) {
	cache := filepath.Join(t.TempDir(), "autocert-cache")
	initial := PublicConfig("frontend.test", "/", "http://backend")
	ep, err := New(newTestRand(), WithConfig(initial))
	require.NoError(t, err)
	t.Cleanup(func() { _ = ep.Close() })

	desired := PublicConfig("frontend.test", "/", "http://backend")
	desired.Listeners = []Listener{{
		Name:     "https",
		Bind:     "127.0.0.1:0",
		TLS:      ListenerTLS{Mode: "autocert"},
		Autocert: ListenerAutocert{Cache: cache},
	}}

	_, _, plan, err := ep.ValidateConfigStruct(desired)
	require.NoError(t, err)
	require.Len(t, plan.Entries, 1)
	assert.Equal(t, multiserver.ChangeOperationOpen, plan.Entries[0].ChangeOperation)
	_, err = os.Stat(cache)
	assert.True(t, os.IsNotExist(err), "validation preview created autocert cache dir %q", cache)
}

func TestListenerPlanFixedPortRenameIsReload(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := ln.Addr().String()
	require.NoError(t, ln.Close())

	initial := PublicConfig("frontend.test", "/", "http://backend")
	initial.Listeners = []Listener{{Name: "before", Bind: addr}}
	ep, err := New(newTestRand(), WithConfig(initial))
	require.NoError(t, err)
	startEnproxyWithListeners(t, ep)

	desired := PublicConfig("frontend.test", "/", "http://backend")
	desired.Listeners = []Listener{{Name: "after", Bind: addr}}
	_, _, plan, err := ep.ValidateConfigStruct(desired)
	require.NoError(t, err)
	require.Len(t, plan.Entries, 1)
	assert.Equal(t, multiserver.ChangeOperationReload, plan.Entries[0].ChangeOperation)
	assert.True(t, plan.Entries[0].SocketReused)
	assert.Equal(t, "after", plan.Entries[0].Desired.Name)
	assert.Equal(t, "before", plan.Entries[0].Current.Name)
}

func TestListenerPlanEphemeralRenameIsCloseAndOpen(t *testing.T) {
	initial := PublicConfig("frontend.test", "/", "http://backend")
	initial.Listeners = []Listener{{Name: "before", Bind: "127.0.0.1:0"}}
	ep, err := New(newTestRand(), WithConfig(initial))
	require.NoError(t, err)
	startEnproxyWithListeners(t, ep)

	desired := PublicConfig("frontend.test", "/", "http://backend")
	desired.Listeners = []Listener{{Name: "after", Bind: "127.0.0.1:0"}}
	_, _, plan, err := ep.ValidateConfigStruct(desired)
	require.NoError(t, err)
	require.Len(t, plan.Entries, 2)
	assert.Equal(t, multiserver.ChangeOperationClose, plan.Entries[0].ChangeOperation)
	assert.Equal(t, "before", plan.Entries[0].Current.Name)
	assert.Equal(t, ListenerRef{}, plan.Entries[0].Desired)
	assert.Equal(t, multiserver.ChangeOperationOpen, plan.Entries[1].ChangeOperation)
	assert.Equal(t, ListenerRef{}, plan.Entries[1].Current)
	assert.Equal(t, "after", plan.Entries[1].Desired.Name)
}

func TestApplyListenerBindFailureExposesListenerError(t *testing.T) {
	blocked, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer blocked.Close()
	blockedAddr := blocked.Addr().String()

	initial := PublicConfig("frontend.test", "/", "http://backend")
	initial.Listeners = []Listener{{Name: "initial", Bind: "127.0.0.1:0"}}
	ep, err := New(newTestRand(), WithConfig(initial))
	require.NoError(t, err)
	startEnproxyWithListeners(t, ep)

	desired := PublicConfig("frontend.test", "/", "http://backend")
	desired.Listeners = []Listener{{Name: "blocked", Bind: blockedAddr}}
	err = ep.ApplyConfigStruct(desired)
	require.Error(t, err)
	assert.Contains(t, err.Error(), blockedAddr)

	active := ep.GetActiveConfig()
	require.Len(t, active.ListenerErrors, 1)
	assert.Equal(t, "blocked", active.ListenerErrors[0].Listener.Name)
	assert.Equal(t, blockedAddr, active.ListenerErrors[0].Listener.BindConfig)
	assert.Equal(t, "start", active.ListenerErrors[0].Operation)
	assert.Contains(t, active.ListenerErrors[0].Message, "failed to start")
	assert.Contains(t, active.ListenerErrors[0].Message, blockedAddr)
}

func TestApplyListenerBindFailureCanRecoverWithSameConfig(t *testing.T) {
	backend, err := ktest.Start(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("recovered"))
	}))
	require.NoError(t, err)

	blocked, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = blocked.Close() })
	blockedAddr := blocked.Addr().String()

	initial := PublicConfig("frontend.test", "/", backend)
	initial.Listeners = []Listener{{Name: "initial", Bind: "127.0.0.1:0"}}
	ep, err := New(newTestRand(), WithConfig(initial))
	require.NoError(t, err)
	startEnproxyWithListeners(t, ep)

	desired := PublicConfig("frontend.test", "/", backend)
	desired.Listeners = []Listener{{Name: "blocked", Bind: blockedAddr}}
	err = ep.ApplyConfigStruct(desired)
	require.Error(t, err)
	_, ok := ep.ListenerAddr("blocked")
	require.False(t, ok)

	require.NoError(t, blocked.Close())
	require.NoError(t, ep.ApplyConfigStruct(desired))

	addr, ok := ep.ListenerAddr("blocked")
	require.True(t, ok)
	resp, body := GetWithHost(t, "http://"+addr+"/", "frontend.test")
	require.NotNil(t, resp)
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, "recovered", body)
	assert.Empty(t, ep.GetActiveConfig().ListenerErrors)
}

func newTestRand() *rand.Rand {
	return rand.New(rand.NewSource(1))
}

func assertActiveWarningContains(t *testing.T, ep *Enproxy, substring string) {
	t.Helper()
	for _, warning := range ep.GetActiveConfig().Warnings {
		if strings.Contains(warning, substring) {
			return
		}
	}
	require.Failf(t, "missing active warning", "substring %q not found in %q", substring, ep.GetActiveConfig().Warnings)
}

func selfSignedListenerCert(t *testing.T) ([]byte, []byte) {
	t.Helper()

	priv, err := rsa.GenerateKey(srand.Reader, 2048)
	require.NoError(t, err)

	serialNumber, err := cryptorand.Int(srand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	require.NoError(t, err)

	tmpl := &x509.Certificate{
		SerialNumber: serialNumber,
		Subject:      pkix.Name{CommonName: "localhost"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage: []x509.ExtKeyUsage{
			x509.ExtKeyUsageServerAuth,
		},
		DNSNames:    []string{"localhost"},
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1")},
	}

	derBytes, err := x509.CreateCertificate(srand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	require.NoError(t, err)

	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: derBytes})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(priv)})
	return certPEM, keyPEM
}
