package enproxy

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	eclient "github.com/ccontavalli/enkit/lib/client"
	"github.com/ccontavalli/enkit/lib/config"
	"github.com/ccontavalli/enkit/lib/config/factory"
	"github.com/ccontavalli/enkit/lib/kflags"
	"github.com/ccontavalli/enkit/lib/khttp/kclient"
	"github.com/ccontavalli/enkit/lib/khttp/krequest"
	"github.com/ccontavalli/enkit/lib/khttp/ktest"
	"github.com/ccontavalli/enkit/lib/khttp/protocol"
	"github.com/ccontavalli/enkit/lib/knetwork/echo"
	"github.com/ccontavalli/enkit/lib/logger"
	"github.com/ccontavalli/enkit/lib/oauth"
	"github.com/ccontavalli/enkit/lib/oauth/authorization"
	"github.com/ccontavalli/enkit/lib/token"
	runtimepb "github.com/ccontavalli/enkit/lib/uiblocks/runtime/proto"
	controlpb "github.com/ccontavalli/enkit/proxy/enproxy/proto"
	"github.com/ccontavalli/enkit/proxy/httpp"
	"github.com/ccontavalli/enkit/proxy/nasshp"
	"github.com/ccontavalli/enkit/proxy/ptunnel"
	"github.com/ccontavalli/enkit/proxy/utils"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"io"
	"log"
	"math/rand"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Deny returns an authenticator that either denies a request, or returns a constant cookie.
// Every request received is logged in log.
func Deny(cookie *oauth.CredentialsCookie, urls []string, log *[]string) oauth.Authenticate {
	return func(w http.ResponseWriter, r *http.Request, rurl *url.URL) (*oauth.CredentialsCookie, error) {
		uri := *r.URL
		if uri.Host == "" {
			uri.Host = r.Host
		}
		suri := uri.String()

		if log != nil {
			(*log) = append(*log, suri)
		}

		for _, block := range urls {
			if strings.HasPrefix(suri, block) {
				http.Error(w, "Not authorized", http.StatusUnauthorized)
				return nil, nil
			}
		}

		return cookie, nil
	}
}

func Allow(cookie *oauth.CredentialsCookie) oauth.Authenticate {
	return func(w http.ResponseWriter, r *http.Request, rurl *url.URL) (*oauth.CredentialsCookie, error) {
		return cookie, nil
	}
}

func setTestHTTPFlags(flags *Flags) {
	flags.Http.HttpAddress = "127.0.0.1:0"
	flags.Http.HttpPort = 0
	flags.Http.HttpsAddress = ""
	flags.Http.HttpsPort = 0
}

type frontendCapture struct {
	wg  *sync.WaitGroup
	url *string
}

var frontendCaptureRegistry struct {
	mu       sync.Mutex
	captures []*frontendCapture
}

func Server(wg *sync.WaitGroup, url *string) *frontendCapture {
	if wg != nil {
		wg.Add(1)
	}
	return &frontendCapture{wg: wg, url: url}
}

func WithTestFrontend(capture *frontendCapture) Modifier {
	return func(op *Options) error {
		frontendCaptureRegistry.mu.Lock()
		frontendCaptureRegistry.captures = append(frontendCaptureRegistry.captures, capture)
		frontendCaptureRegistry.mu.Unlock()
		op.flagListeners = []Listener{{Name: legacyHTTPListenerName, Bind: "127.0.0.1:0"}}
		return nil
	}
}

func consumeFrontendCapture() *frontendCapture {
	frontendCaptureRegistry.mu.Lock()
	defer frontendCaptureRegistry.mu.Unlock()
	if len(frontendCaptureRegistry.captures) == 0 {
		return nil
	}
	capture := frontendCaptureRegistry.captures[0]
	frontendCaptureRegistry.captures = frontendCaptureRegistry.captures[1:]
	return capture
}

func RunWithFrontend(t *testing.T, ep *Enproxy) {
	t.Helper()

	capture := consumeFrontendCapture()
	require.NotNil(t, capture)

	errch := make(chan error, 1)
	go func() {
		errch <- ep.Run()
	}()

	var base string
	require.Eventually(t, func() bool {
		addr, ok := ep.ListenerAddr(legacyHTTPListenerName)
		if !ok {
			return false
		}
		base = "http://" + addr + "/"
		return true
	}, 5*time.Second, 10*time.Millisecond)

	if capture.url != nil {
		*capture.url = base
	}
	if capture.wg != nil {
		capture.wg.Done()
		capture.wg.Wait()
	}

	t.Cleanup(func() {
		require.NoError(t, ep.Close())
		require.NoError(t, <-errch)
	})
}

// MetricsServer starts a real HTTP server for legacy metrics-starter based tests.
func MetricsServer(wg *sync.WaitGroup, url *string) Starter {
	if wg != nil {
		wg.Add(1)
	}
	return func(log logger.Printer, handler http.Handler, domains ...string) error {
		base, err := ktest.Start(handler)
		if err != nil {
			return err
		}
		if url != nil {
			*url = base
		}
		if wg != nil {
			wg.Done()
		}
		return nil
	}
}

func GetWithHost(t *testing.T, target, host string) (*http.Response, string) {
	t.Helper()

	req, err := http.NewRequest(http.MethodGet, target, nil)
	if !assert.NoError(t, err) {
		return nil, ""
	}
	req.Host = host

	client := &http.Client{
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	resp, err := client.Do(req)
	if !assert.NoError(t, err) {
		return nil, ""
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if !assert.NoError(t, err) {
		return resp, ""
	}
	return resp, string(body)
}

func PublicConfig(host, path, to string, _ ...string) Config {
	return Config{
		Mapping: ProxyMappings(
			httpp.Mapping{
				From: httpp.HostPath{
					Host: host,
					Path: path,
				},
				Auth: httpp.MappingPublic,
				To:   to,
			},
		),
	}
}

func ProxyMapping(mapping httpp.Mapping) Mapping {
	return Mapping{
		Name:   mapping.Name,
		From:   mapping.From,
		Auth:   mapping.Auth,
		Target: Target{Proxy: &ProxyTarget{To: mapping.To, Transform: mapping.Transform}},
	}
}

func NamedProxyMapping(module string, mapping httpp.Mapping) Mapping {
	result := ProxyMapping(mapping)
	result.Module = module
	return result
}

func ProxyMappings(mappings ...httpp.Mapping) []Mapping {
	converted := make([]Mapping, 0, len(mappings))
	for _, mapping := range mappings {
		converted = append(converted, ProxyMapping(mapping))
	}
	return converted
}

func NasshMapping(host string) Mapping {
	relayHost := host
	if relayHost == "" {
		relayHost = "nassh.test"
	}
	return Mapping{
		From: httpp.HostPath{
			Host: host,
			Path: "/",
		},
		Target: Target{
			Nassh: &NasshTarget{RelayHost: relayHost},
		},
	}
}

func MetricsMapping(host, path string) Mapping {
	return Mapping{
		From: httpp.HostPath{
			Host: host,
			Path: path,
		},
		Auth:   httpp.MappingPublic,
		Target: Target{Metrics: &MetricsTarget{}},
	}
}

func ControlMapping(host, path string) Mapping {
	return Mapping{
		From: httpp.HostPath{
			Host: host,
			Path: path,
		},
		Auth:   httpp.MappingPublic,
		Target: Target{Control: &ControlTarget{}},
	}
}

type startedControlEndpoint struct {
	ep       *Enproxy
	frontend string
	control  controlpb.EnproxyControlClient
	runtime  runtimepb.RuntimeDiagnosticsClient
}

func startControlEndpoint(t *testing.T, mods ...Modifier) startedControlEndpoint {
	t.Helper()

	rng := rand.New(rand.NewSource(1))
	var frontend string
	var wg sync.WaitGroup
	mods = append(mods, WithTestFrontend(Server(&wg, &frontend)))
	ep, err := New(rng, mods...)
	require.NoError(t, err)
	require.NotNil(t, ep)

	RunWithFrontend(t, ep)

	conn, err := eclient.Connect(frontend+"control/grpc/", eclient.WithInsecure())
	require.NoError(t, err)
	return startedControlEndpoint{
		ep:       ep,
		frontend: frontend,
		control:  controlpb.NewEnproxyControlClient(conn),
		runtime:  runtimepb.NewRuntimeDiagnosticsClient(conn),
	}
}

func singleProxyModule(t *testing.T, modules map[string]runtimeModule) *proxyRuntimeModule {
	proxies := []*proxyRuntimeModule{}
	for _, module := range modules {
		proxy, ok := module.(*proxyRuntimeModule)
		if ok {
			proxies = append(proxies, proxy)
		}
	}
	assert.Len(t, proxies, 1)
	for _, proxy := range proxies {
		return proxy
	}
	return nil
}

func proxyModuleForMapping(t *testing.T, modules map[string]runtimeModule, mapping Mapping) *proxyRuntimeModule {
	module, ok := modules["proxy:"+canonicalModuleName(mapping.Module)]
	assert.True(t, ok)

	proxy, ok := module.(*proxyRuntimeModule)
	assert.True(t, ok)
	return proxy
}

func sameProxyHandlerCache(one, two *proxyRuntimeModule) bool {
	return reflect.ValueOf(one.handlers).Pointer() == reflect.ValueOf(two.handlers).Pointer()
}

func proxyHandlerForMapping(t *testing.T, module *proxyRuntimeModule, mapping httpp.Mapping) *proxyHandler {
	effectiveKey, err := httpp.ModuleKey(mapping)
	require.NoError(t, err)
	handler := module.handlers[proxyHandlerCacheKey(mapping, effectiveKey)]
	require.NotNil(t, handler)
	return handler
}

func samePrometheusValue(one, two interface{}) bool {
	if one == nil || two == nil {
		return one == two
	}
	return reflect.ValueOf(one).Pointer() == reflect.ValueOf(two).Pointer()
}

type failingConfigBinding struct {
	err error
}

func (binding failingConfigBinding) Marshal(value interface{}) error {
	_ = value
	return binding.err
}

func (binding failingConfigBinding) Unmarshal(value interface{}) error {
	_ = value
	return nil
}

func TestNormalizeConfigMaterializesRepresentableDefaults(t *testing.T) {
	normalized, err := NormalizeConfig(Config{
		Domains: []string{" Example.COM:443 ", "example.com"},
		Mapping: []Mapping{
			{
				From:   httpp.HostPath{Host: " FRONTEND.TEST ", Path: ""},
				Target: Target{Nassh: &NasshTarget{}},
			},
			{
				From:   httpp.HostPath{Path: ""},
				Target: Target{Nassh: &NasshTarget{}},
			},
		},
	}, "relay.example.com:443")
	require.NoError(t, err)
	require.Len(t, normalized.Mapping, 2)
	require.NotNil(t, normalized.Mapping[0].Target.Nassh)
	require.NotNil(t, normalized.Mapping[1].Target.Nassh)
	assert.Equal(t, []string{"example.com"}, normalized.Domains)
	assert.Equal(t, "frontend.test", normalized.Mapping[0].From.Host)
	assert.Equal(t, "/", normalized.Mapping[0].From.Path)
	assert.Equal(t, "frontend.test", normalized.Mapping[0].Target.Nassh.RelayHost)
	assert.Equal(t, "/", normalized.Mapping[1].From.Path)
	assert.Equal(t, "relay.example.com:443", normalized.Mapping[1].Target.Nassh.RelayHost)
}

func countProxyModules(modules map[string]runtimeModule) int {
	total := 0
	for _, module := range modules {
		_, ok := module.(*proxyRuntimeModule)
		if ok {
			total++
		}
	}
	return total
}

type closeObserverModule struct {
	id     string
	closed chan struct{}
	once   sync.Once
}

func newCloseObserverModule(id string) *closeObserverModule {
	return &closeObserverModule{
		id:     id,
		closed: make(chan struct{}),
	}
}

func (module *closeObserverModule) ID() string {
	return module.id
}

func (module *closeObserverModule) Plan() (modulePlan, error) {
	return noopModulePlan{}, nil
}

func (module *closeObserverModule) RegisterMetrics(metrics utils.MetricRegistry) {
	_ = metrics
}

func (module *closeObserverModule) Close() error {
	module.once.Do(func() {
		close(module.closed)
	})
	return nil
}

type noopModulePlan struct{}

func (noopModulePlan) Map(target moduleTarget, register RouteRegistrar) error {
	_ = target
	_ = register
	return nil
}

func (noopModulePlan) Domains() []string {
	return nil
}

func (noopModulePlan) Commit() {
}

func writeDefaultConfigForFlags(t *testing.T, flags *factory.Flags, cfg Config) {
	t.Helper()

	ws, err := factory.NewStore(rand.New(rand.NewSource(1)), factory.FromFlags(flags))
	if !assert.NoError(t, err) {
		return
	}
	defer ws.Close()

	parsed, err := config.ResolvePathWithinStore(config.StoreRoot{AppName: "enproxy"}, "enproxy")
	if !assert.NoError(t, err) {
		return
	}

	store, err := parsed.OpenStore(ws)
	if !assert.NoError(t, err) {
		return
	}
	defer store.Close()

	assert.NoError(t, parsed.Bind(store).Marshal(cfg))
}

func deleteDefaultConfigForFlags(t *testing.T, flags *factory.Flags) {
	t.Helper()

	ws, err := factory.NewStore(rand.New(rand.NewSource(1)), factory.FromFlags(flags))
	if !assert.NoError(t, err) {
		return
	}
	defer ws.Close()

	parsed, err := config.ResolvePathWithinStore(config.StoreRoot{AppName: "enproxy"}, "enproxy")
	if !assert.NoError(t, err) {
		return
	}

	store, err := parsed.OpenStore(ws)
	if !assert.NoError(t, err) {
		return
	}
	defer store.Close()

	assert.NoError(t, store.Delete(parsed.Descriptor))
}

func TestInvalidConfig(t *testing.T) {
	rng := rand.New(rand.NewSource(1))

	// Config file without any mappings.
	ep, err := New(rng)
	assert.Regexp(t, "config file.*has no Mapping.*defined", err)
	assert.Nil(t, ep)

	config := Config{
		Mapping: ProxyMappings(
			httpp.Mapping{
				From: httpp.HostPath{
					Host: "test.lan",
					Path: "/",
				},
				To: "toast.lan",
			},
		),
	}

	// One mapping is provided, now authentication is required.
	ep, err = New(rng, WithConfig(config))
	assert.Regexp(t, "error in mapping entry 0", err)
	assert.Nil(t, ep)

	// Valid, but there is no tunnel configuration nor authentication, it should warn.
	accumulator := logger.NewAccumulator()
	config.Mapping[0].Auth = httpp.MappingPublic
	ep, err = New(rng, WithConfig(config), WithLogging(accumulator))
	assert.NoError(t, err)
	assert.NotNil(t, ep)

	events := accumulator.Retrieve()
	require.NotEmpty(t, events)
	assert.Contains(t, events[0].Message, "ssh gateway disabled")
}

func TestConfigRejectsEmptyModuleMapKeys(t *testing.T) {
	proxyConfig := Config{
		ProxyModules: map[string]ProxyModule{
			"": {To: "https://backend.example.com"},
		},
		Mapping: []Mapping{
			{
				From: httpp.HostPath{Host: "test.lan", Path: "/"},
				Target: Target{
					Proxy: &ProxyTarget{},
				},
			},
		},
	}
	_, err := (&proxyConfig).Parse()
	assert.Regexp(t, `proxy module map cannot use an empty name.*default`, err)

	nasshConfig := Config{
		NasshModules: map[string]NasshModule{
			"": {RelayHost: "nassh.test"},
		},
		Mapping: []Mapping{
			NasshMapping("nassh.test"),
		},
	}
	_, err = (&nasshConfig).Parse()
	assert.Regexp(t, `nassh module map cannot use an empty name.*default`, err)

	metricsConfig := Config{
		MetricsModules: map[string]MetricsModule{
			"": {},
		},
		Mapping: []Mapping{
			MetricsMapping("metrics.test", "/metrics"),
		},
	}
	_, err = (&metricsConfig).Parse()
	assert.Regexp(t, `metrics module map cannot use an empty name.*default`, err)
}

func TestConfigRejectsDuplicateRouteNames(t *testing.T) {
	config := Config{
		Mapping: ProxyMappings(
			httpp.Mapping{
				Name: "api",
				From: httpp.HostPath{Host: "one.lan", Path: "/"},
				Auth: httpp.MappingPublic,
				To:   "https://backend-one.example.com",
			},
			httpp.Mapping{
				Name: " api ",
				From: httpp.HostPath{Host: "two.lan", Path: "/"},
				Auth: httpp.MappingPublic,
				To:   "https://backend-two.example.com",
			},
		),
	}
	_, err := (&config).Parse()
	assert.ErrorContains(t, err, `duplicate route name "api"`)
}

func TestConfigAllowsDuplicateEmptyRouteNames(t *testing.T) {
	config := Config{
		Mapping: ProxyMappings(
			httpp.Mapping{
				From: httpp.HostPath{Host: "one.lan", Path: "/"},
				Auth: httpp.MappingPublic,
				To:   "https://backend-one.example.com",
			},
			httpp.Mapping{
				Name: "   ",
				From: httpp.HostPath{Host: "two.lan", Path: "/"},
				Auth: httpp.MappingPublic,
				To:   "https://backend-two.example.com",
			},
		),
	}
	_, err := (&config).Parse()
	assert.NoError(t, err)
}

func TestInvalidConfigFileFailsStartup(t *testing.T) {
	rng := rand.New(rand.NewSource(1))

	ep, err := New(rng,
		WithConfigFile("config.json", []byte("{")),
	)
	assert.Regexp(t, "Invalid configuration file 'config.json'", err)
	assert.Nil(t, ep)
}

func TestSemanticallyInvalidConfigFileFailsStartup(t *testing.T) {
	rng := rand.New(rand.NewSource(1))

	ep, err := New(rng,
		WithConfigFile("config.json", []byte("{}")),
	)
	assert.Regexp(t, "config file.*has no Mapping.*defined", err)
	assert.Nil(t, ep)
}

func TestFromFlagsLoadsConfigFromStoreBinding(t *testing.T) {
	s1, err := ktest.Start(http.HandlerFunc(ktest.StringHandler("s1")))
	assert.NoError(t, err)

	data, err := json.Marshal(PublicConfig("test.lan", "/", s1, "*"))
	assert.NoError(t, err)

	configPath := filepath.Join(t.TempDir(), "enproxy.json")
	err = os.WriteFile(configPath, data, 0600)
	assert.NoError(t, err)

	flags := DefaultFlags()
	setTestHTTPFlags(flags)
	flags.ConfigPath = configPath

	rng := rand.New(rand.NewSource(1))
	var fe string
	var wg sync.WaitGroup
	ep, err := New(rng, FromFlags(flags), WithTestFrontend(Server(&wg, &fe)))
	assert.NoError(t, err)

	RunWithFrontend(t, ep)

	body := ""
	err = protocol.Get(fe, protocol.Read(protocol.String(&body)), protocol.WithRequestOptions(krequest.SetHost("test.lan")), protocol.WithClientOptions(kclient.WithTransport(&http.Transport{DisableKeepAlives: true})), protocol.WithClientOptions(kclient.WithTransport(&http.Transport{DisableKeepAlives: true})))
	assert.NoError(t, err)
	assert.Equal(t, "s1", body)
}

func TestFromFlagsLoadsDefaultConfigBindingWhenConfigOmitted(t *testing.T) {
	s1, err := ktest.Start(http.HandlerFunc(ktest.StringHandler("s1")))
	assert.NoError(t, err)

	flags := DefaultFlags()
	setTestHTTPFlags(flags)
	flags.ConfigStore = factory.DefaultAppConfigFlags()
	flags.ConfigStore.Directory.Path = t.TempDir()
	writeDefaultConfigForFlags(t, flags.ConfigStore, PublicConfig("test.lan", "/", s1, "*"))

	rng := rand.New(rand.NewSource(1))
	var fe string
	var wg sync.WaitGroup
	ep, err := New(rng, FromFlags(flags), WithTestFrontend(Server(&wg, &fe)))
	assert.NoError(t, err)

	RunWithFrontend(t, ep)

	body := ""
	err = protocol.Get(fe, protocol.Read(protocol.String(&body)), protocol.WithRequestOptions(krequest.SetHost("test.lan")), protocol.WithClientOptions(kclient.WithTransport(&http.Transport{DisableKeepAlives: true})), protocol.WithClientOptions(kclient.WithTransport(&http.Transport{DisableKeepAlives: true})))
	assert.NoError(t, err)
	assert.Equal(t, "s1", body)
}

func TestFromFlagsAllowsPublicOnlyConfigWhenAuthenticationDisabled(t *testing.T) {
	flags := DefaultFlags()
	setTestHTTPFlags(flags)
	flags.ConfigStore = factory.DefaultAppConfigFlags()
	flags.ConfigStore.Directory.Path = t.TempDir()
	flags.DisabledAuthentication = true
	flags.Oauth.AuthURL = "https://auth.example.test/login"

	writeDefaultConfigForFlags(t, flags.ConfigStore, PublicConfig("test.lan", "/", "https://backend.example.com", "*"))

	rng := rand.New(rand.NewSource(1))
	ep, err := New(rng, FromFlags(flags))
	if assert.NoError(t, err) {
		assert.NoError(t, ep.Close())
	}
}

func TestFromFlagsRejectsProtectedMetricsWhenAuthenticationDisabled(t *testing.T) {
	flags := DefaultFlags()
	setTestHTTPFlags(flags)
	flags.ConfigStore = factory.DefaultAppConfigFlags()
	flags.ConfigStore.Directory.Path = t.TempDir()
	flags.DisabledAuthentication = true

	writeDefaultConfigForFlags(t, flags.ConfigStore, Config{
		Policies: map[string]authorization.PolicyConfig{
			"staff": {Rules: []string{"group:staff"}},
		},
		Mapping: []Mapping{
			{
				From: httpp.HostPath{
					Host: "metrics.test",
					Path: "/metrics",
				},
				Policy: "staff",
				Target: Target{Metrics: &MetricsTarget{}},
			},
		},
	})

	reg := prometheus.NewPedanticRegistry()
	_, err := New(rand.New(rand.NewSource(1)), FromFlags(flags), WithPrometheus(reg, reg))
	assert.ErrorContains(t, err, "--unsafe-ignore-authentication")
}

func TestFromFlagsAllowsProtectedMetricsWhenUnsafeAuthenticationIgnored(t *testing.T) {
	flags := DefaultFlags()
	setTestHTTPFlags(flags)
	flags.ConfigStore = factory.DefaultAppConfigFlags()
	flags.ConfigStore.Directory.Path = t.TempDir()
	flags.DisabledAuthentication = true
	flags.UnsafeIgnoreAuthentication = true

	writeDefaultConfigForFlags(t, flags.ConfigStore, Config{
		Mapping: []Mapping{
			{
				From: httpp.HostPath{
					Host: "metrics.test",
					Path: "/metrics",
				},
				Target: Target{Metrics: &MetricsTarget{}},
			},
		},
	})

	reg := prometheus.NewPedanticRegistry()
	ep, err := New(rand.New(rand.NewSource(1)), FromFlags(flags), WithPrometheus(reg, reg))
	if assert.NoError(t, err) {
		require.Len(t, ep.activeConfig.Mapping, 1)
		assert.Equal(t, httpp.MappingPublic, ep.activeConfig.Mapping[0].Auth)
		assert.Empty(t, ep.activeConfig.Mapping[0].Policy)
		assert.NoError(t, ep.Close())
	}
}

func TestFromFlagsRejectsUnsafeIgnoreAuthenticationWithoutGlobalDisable(t *testing.T) {
	flags := DefaultFlags()
	setTestHTTPFlags(flags)
	flags.ConfigStore = factory.DefaultAppConfigFlags()
	flags.ConfigStore.Directory.Path = t.TempDir()
	flags.UnsafeIgnoreAuthentication = true

	writeDefaultConfigForFlags(t, flags.ConfigStore, PublicConfig("test.lan", "/", "https://backend.example.com", "*"))

	_, err := New(rand.New(rand.NewSource(1)), FromFlags(flags))
	assert.ErrorContains(t, err, "--unsafe-ignore-authentication requires --without-authentication")
}

func TestWithPrometheusRejectsPartialConfiguration(t *testing.T) {
	config := PublicConfig("test.lan", "/", "https://backend.example.com", "*")

	for _, tc := range []struct {
		name string
		mods []Modifier
	}{
		{
			name: "gatherer only",
			mods: []Modifier{WithConfig(config), WithPrometheus(prometheus.NewPedanticRegistry(), nil)},
		},
		{
			name: "registerer only",
			mods: []Modifier{WithConfig(config), WithPrometheus(nil, prometheus.NewPedanticRegistry())},
		},
		{
			name: "wrapped registerer only",
			mods: []Modifier{WithConfig(config), WithPrometheus(nil, prometheus.WrapRegistererWith(prometheus.Labels{"scope": "test"}, prometheus.NewPedanticRegistry()))},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := New(rand.New(rand.NewSource(1)), tc.mods...)
			require.Error(t, err)
			assert.ErrorContains(t, err, "prometheus gatherer and registerer must both be set or both be nil")
		})
	}
}

func TestFromFlagsAllowsLaterProtectedMetricsReloadWhenOAuthConfigured(t *testing.T) {
	flags := DefaultFlags()
	setTestHTTPFlags(flags)
	flags.ConfigStore = factory.DefaultAppConfigFlags()
	flags.ConfigStore.Directory.Path = t.TempDir()
	flags.Oauth.AuthURL = "https://auth.example.test/login"

	symmetricKey, err := token.GenerateSymmetricKey(rand.New(rand.NewSource(2)), 128)
	assert.NoError(t, err)
	flags.Oauth.SymmetricKey = symmetricKey
	verifyingKey, _, err := token.GenerateSigningKey(rand.New(rand.NewSource(3)))
	assert.NoError(t, err)
	flags.Oauth.TokenVerifyingKey = verifyingKey[:]

	writeDefaultConfigForFlags(t, flags.ConfigStore, PublicConfig("test.lan", "/", "https://backend.example.com", "*"))

	reg := prometheus.NewPedanticRegistry()
	ep, err := New(rand.New(rand.NewSource(1)), FromFlags(flags), WithPrometheus(reg, reg))
	if !assert.NoError(t, err) {
		return
	}
	defer ep.Close()

	err = ep.ApplyConfigStruct(Config{
		Mapping: []Mapping{
			{
				From: httpp.HostPath{
					Host: "metrics.test",
					Path: "/metrics",
				},
				Target: Target{Metrics: &MetricsTarget{}},
			},
		},
	})
	assert.NoError(t, err)
}

func TestFromFlagsStripsOAuthCookieWhenAuthenticationDisabled(t *testing.T) {
	var gotCookie string
	backend, err := ktest.Start(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotCookie = r.Header.Get("Cookie")
		_, _ = w.Write([]byte("ok"))
	}))
	assert.NoError(t, err)

	flags := DefaultFlags()
	setTestHTTPFlags(flags)
	flags.ConfigStore = factory.DefaultAppConfigFlags()
	flags.ConfigStore.Directory.Path = t.TempDir()
	flags.DisabledAuthentication = true
	flags.Oauth.AuthURL = "https://auth.example.test/login"

	writeDefaultConfigForFlags(t, flags.ConfigStore, PublicConfig("test.lan", "/", backend, "*"))

	var fe string
	var wg sync.WaitGroup
	ep, err := New(rand.New(rand.NewSource(1)), FromFlags(flags), WithTestFrontend(Server(&wg, &fe)))
	if !assert.NoError(t, err) {
		return
	}

	RunWithFrontend(t, ep)

	body := ""
	err = protocol.Get(
		fe,
		protocol.Read(protocol.String(&body)),
		protocol.WithRequestOptions(
			krequest.SetHost("test.lan"),
			krequest.WithCookie(&http.Cookie{Name: "Creds", Value: "secret"}),
			krequest.WithCookie(&http.Cookie{Name: "Other", Value: "keep"}),
		),
	)
	assert.NoError(t, err)
	assert.Equal(t, "ok", body)
	assert.NotContains(t, gotCookie, "Creds=secret")
	assert.Contains(t, gotCookie, "Other=keep")
}

func TestWithOauthRedirectorStripsOAuthCookie(t *testing.T) {
	var gotCookie string
	backend, err := ktest.Start(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotCookie = r.Header.Get("Cookie")
		_, _ = w.Write([]byte("ok"))
	}))
	assert.NoError(t, err)

	flags := DefaultFlags()
	setTestHTTPFlags(flags)
	flags.Oauth.AuthURL = "https://auth.example.test/login"
	symmetricKey, err := token.GenerateSymmetricKey(rand.New(rand.NewSource(2)), 128)
	assert.NoError(t, err)
	flags.Oauth.SymmetricKey = symmetricKey
	verifyingKey, _, err := token.GenerateSigningKey(rand.New(rand.NewSource(3)))
	assert.NoError(t, err)
	flags.Oauth.TokenVerifyingKey = verifyingKey[:]

	var fe string
	var wg sync.WaitGroup
	ep, err := New(
		rand.New(rand.NewSource(1)),
		WithConfig(PublicConfig("test.lan", "/", backend, "*")),
		WithTestFrontend(Server(&wg, &fe)),
		WithOauthRedirector(flags.Oauth),
	)
	if !assert.NoError(t, err) {
		return
	}
	defer ep.Close()

	RunWithFrontend(t, ep)

	body := ""
	err = protocol.Get(
		fe,
		protocol.Read(protocol.String(&body)),
		protocol.WithRequestOptions(
			krequest.SetHost("test.lan"),
			krequest.WithCookie(&http.Cookie{Name: "Creds", Value: "secret"}),
			krequest.WithCookie(&http.Cookie{Name: "Other", Value: "keep"}),
		),
	)
	assert.NoError(t, err)
	assert.Equal(t, "ok", body)
	assert.NotContains(t, gotCookie, "Creds=secret")
	assert.Contains(t, gotCookie, "Other=keep")
}

func TestFromFlagsUsesEmbeddedDefaultWhenDefaultConfigMissing(t *testing.T) {
	s1, err := ktest.Start(http.HandlerFunc(ktest.StringHandler("s1")))
	assert.NoError(t, err)

	data, err := json.Marshal(PublicConfig("test.lan", "/", s1, "*"))
	assert.NoError(t, err)

	flags := DefaultFlags()
	setTestHTTPFlags(flags)
	flags.ConfigPath = ""
	flags.ConfigStore = factory.DefaultAppConfigFlags()
	flags.ConfigStore.Directory.Path = t.TempDir()

	rng := rand.New(rand.NewSource(1))
	var fe string
	var wg sync.WaitGroup
	ep, err := New(
		rng,
		WithDefaultConfigFile("embedded-default.json", data),
		FromFlags(flags),
		WithTestFrontend(Server(&wg, &fe)),
	)
	assert.NoError(t, err)

	RunWithFrontend(t, ep)

	body := ""
	err = protocol.Get(fe, protocol.Read(protocol.String(&body)), protocol.WithRequestOptions(krequest.SetHost("test.lan")), protocol.WithClientOptions(kclient.WithTransport(&http.Transport{DisableKeepAlives: true})), protocol.WithClientOptions(kclient.WithTransport(&http.Transport{DisableKeepAlives: true})))
	assert.NoError(t, err)
	assert.Equal(t, "s1", body)
}

func TestFromFlagsRejectsMissingDefaultConfigWithoutEmbeddedFallback(t *testing.T) {
	flags := DefaultFlags()
	setTestHTTPFlags(flags)
	flags.ConfigPath = ""
	flags.ConfigStore = factory.DefaultAppConfigFlags()
	flags.ConfigStore.Directory.Path = t.TempDir()

	rng := rand.New(rand.NewSource(1))
	ep, err := New(rng, FromFlags(flags))
	assert.Regexp(t, "Default configuration \"enproxy/enproxy\" does not exist", err)
	assert.Nil(t, ep)
}

func TestFromFlagsRejectsMissingConfigBinding(t *testing.T) {
	flags := DefaultFlags()
	setTestHTTPFlags(flags)
	flags.ConfigPath = filepath.Join(t.TempDir(), "missing.json")

	rng := rand.New(rand.NewSource(1))
	ep, err := New(rng, FromFlags(flags))
	assert.Regexp(t, "does not exist in the configured store", err)
	assert.Nil(t, ep)
}

func TestFromFlagsUsesEmbeddedDefaultWhenExplicitConfigMissingAndPolicyIsEmbedded(t *testing.T) {
	s1, err := ktest.Start(http.HandlerFunc(ktest.StringHandler("s1")))
	assert.NoError(t, err)

	data, err := json.Marshal(PublicConfig("test.lan", "/", s1, "*"))
	assert.NoError(t, err)

	flags := DefaultFlags()
	setTestHTTPFlags(flags)
	flags.ConfigPath = filepath.Join(t.TempDir(), "missing.json")
	flags.ConfigMissing = MissingConfigEmbedded

	rng := rand.New(rand.NewSource(1))
	var fe string
	var wg sync.WaitGroup
	ep, err := New(
		rng,
		WithDefaultConfigFile("embedded-default.json", data),
		FromFlags(flags),
		WithTestFrontend(Server(&wg, &fe)),
	)
	assert.NoError(t, err)

	RunWithFrontend(t, ep)

	body := ""
	err = protocol.Get(fe, protocol.Read(protocol.String(&body)), protocol.WithRequestOptions(krequest.SetHost("test.lan")), protocol.WithClientOptions(kclient.WithTransport(&http.Transport{DisableKeepAlives: true})), protocol.WithClientOptions(kclient.WithTransport(&http.Transport{DisableKeepAlives: true})))
	assert.NoError(t, err)
	assert.Equal(t, "s1", body)
}

func TestFromFlagsRejectsMissingDefaultConfigWhenPolicyIsError(t *testing.T) {
	s1, err := ktest.Start(http.HandlerFunc(ktest.StringHandler("s1")))
	assert.NoError(t, err)

	data, err := json.Marshal(PublicConfig("test.lan", "/", s1, "*"))
	assert.NoError(t, err)

	flags := DefaultFlags()
	setTestHTTPFlags(flags)
	flags.ConfigPath = ""
	flags.ConfigStore = factory.DefaultAppConfigFlags()
	flags.ConfigStore.Directory.Path = t.TempDir()
	flags.ConfigMissing = MissingConfigError

	rng := rand.New(rand.NewSource(1))
	ep, err := New(rng, WithDefaultConfigFile("embedded-default.json", data), FromFlags(flags))
	assert.Regexp(t, "Default configuration \"enproxy/enproxy\" does not exist", err)
	assert.Nil(t, ep)
}

func TestReadAndApplyConfigReloadsFromBoundStore(t *testing.T) {
	s1, err := ktest.Start(http.HandlerFunc(ktest.StringHandler("s1")))
	assert.NoError(t, err)
	s2, err := ktest.Start(http.HandlerFunc(ktest.StringHandler("s2")))
	assert.NoError(t, err)

	flags := DefaultFlags()
	setTestHTTPFlags(flags)
	flags.ConfigStore = factory.DefaultAppConfigFlags()
	flags.ConfigStore.Directory.Path = t.TempDir()
	writeDefaultConfigForFlags(t, flags.ConfigStore, PublicConfig("test.lan", "/", s1, "*"))

	rng := rand.New(rand.NewSource(1))
	var fe string
	var wg sync.WaitGroup
	ep, err := New(rng, FromFlags(flags), WithTestFrontend(Server(&wg, &fe)))
	assert.NoError(t, err)
	defer ep.Close()

	RunWithFrontend(t, ep)

	body := ""
	err = protocol.Get(fe, protocol.Read(protocol.String(&body)), protocol.WithRequestOptions(krequest.SetHost("test.lan")))
	assert.NoError(t, err)
	assert.Equal(t, "s1", body)

	writeDefaultConfigForFlags(t, flags.ConfigStore, PublicConfig("test.lan", "/", s2, "*"))

	err = ep.ReadAndApplyConfig()
	assert.NoError(t, err)

	err = protocol.Get(
		fe,
		protocol.Read(protocol.String(&body)),
		protocol.WithClientOptions(kclient.WithTransport(&http.Transport{DisableKeepAlives: true})),
		protocol.WithRequestOptions(krequest.SetHost("test.lan")),
	)
	assert.NoError(t, err)
	assert.Equal(t, "s2", body)
}

func TestReadAndApplyConfigMissingStoreEntryIsRuntimeError(t *testing.T) {
	s1, err := ktest.Start(http.HandlerFunc(ktest.StringHandler("s1")))
	assert.NoError(t, err)

	flags := DefaultFlags()
	setTestHTTPFlags(flags)
	flags.ConfigStore = factory.DefaultAppConfigFlags()
	flags.ConfigStore.Directory.Path = t.TempDir()
	writeDefaultConfigForFlags(t, flags.ConfigStore, PublicConfig("test.lan", "/", s1, "*"))

	rng := rand.New(rand.NewSource(1))
	ep, err := New(rng, FromFlags(flags))
	assert.NoError(t, err)
	defer ep.Close()

	deleteDefaultConfigForFlags(t, flags.ConfigStore)

	err = ep.ReadAndApplyConfig()
	assert.Error(t, err)
	var usageErr *kflags.UsageError
	assert.False(t, errors.As(err, &usageErr))
	assert.Regexp(t, `configuration does not exist in the configured store`, err.Error())
}

func TestValidateAndWriteConfigStructWritesStoreWithoutApplyingRuntime(t *testing.T) {
	s1, err := ktest.Start(http.HandlerFunc(ktest.StringHandler("s1")))
	assert.NoError(t, err)
	s2, err := ktest.Start(http.HandlerFunc(ktest.StringHandler("s2")))
	assert.NoError(t, err)

	flags := DefaultFlags()
	setTestHTTPFlags(flags)
	flags.ConfigStore = factory.DefaultAppConfigFlags()
	flags.ConfigStore.Directory.Path = t.TempDir()
	writeDefaultConfigForFlags(t, flags.ConfigStore, PublicConfig("test.lan", "/", s1, "*"))

	ep, err := New(rand.New(rand.NewSource(1)), FromFlags(flags))
	require.NoError(t, err)
	defer ep.Close()

	before := ep.GetActiveConfig()
	require.Equal(t, uint64(1), before.AppliedGeneration)
	require.Equal(t, defaultConfigTargetLabel, before.ConfigStore)
	require.Equal(t, s1, before.Config.Mapping[0].Target.Proxy.To)

	normalized, warnings, err := ep.ValidateAndWriteConfigStruct(PublicConfig("test.lan", "/", s2, "*"))
	require.NoError(t, err)
	assert.Empty(t, warnings)
	require.Equal(t, s2, normalized.Mapping[0].Target.Proxy.To)

	after := ep.GetActiveConfig()
	assert.Equal(t, before.AppliedGeneration, after.AppliedGeneration)
	assert.Equal(t, s1, after.Config.Mapping[0].Target.Proxy.To)

	workspace, store, binding, _, err := OpenConfigBinding(rand.New(rand.NewSource(2)), flags)
	require.NoError(t, err)
	defer workspace.Close()
	defer store.Close()
	stored, _, err := ParseConfigBinding(binding, "")
	require.NoError(t, err)
	require.Len(t, stored.Mapping, 1)
	assert.Equal(t, s2, stored.Mapping[0].Target.Proxy.To)
}

func TestReadAndApplyConfigWithoutStoreIsRuntimeError(t *testing.T) {
	ep, err := New(rand.New(rand.NewSource(1)), WithConfig(PublicConfig("test.lan", "/", "http://backend.test", "*")))
	require.NoError(t, err)
	defer ep.Close()

	err = ep.ReadAndApplyConfig()
	assert.Error(t, err)
	var usageErr *kflags.UsageError
	assert.False(t, errors.As(err, &usageErr))
	assert.Regexp(t, `configuration store is not available`, err.Error())
}

func TestInvalidConfigDoesNotPollutePrometheusRegistry(t *testing.T) {
	s1, err := ktest.Start(http.HandlerFunc(ktest.StringHandler("s1")))
	assert.NoError(t, err)

	reg := prometheus.NewRegistry()
	rng := rand.New(rand.NewSource(1))

	ep, err := New(rng,
		WithConfigFile("config.json", []byte("{}")),
		WithMetricsStarter(MetricsServer(&sync.WaitGroup{}, new(string))),
		WithDisabledNasshAuthentication(true),
		WithNasshpMods(nasshp.WithSymmetricOptions(token.WithGeneratedSymmetricKey(0))),
		WithPrometheus(reg, reg),
	)
	assert.Regexp(t, "config file.*has no Mapping.*defined", err)
	assert.Nil(t, ep)

	ep, err = New(rand.New(rand.NewSource(2)),
		WithConfig(PublicConfig("test.lan", "/", s1, "*")),
		WithMetricsStarter(MetricsServer(&sync.WaitGroup{}, new(string))),
		WithDisabledNasshAuthentication(true),
		WithNasshpMods(nasshp.WithSymmetricOptions(token.WithGeneratedSymmetricKey(0))),
		WithPrometheus(reg, reg),
	)
	assert.NoError(t, err)
	assert.NotNil(t, ep)
}

func TestApplyConfigStructSwapsActiveRoutes(t *testing.T) {
	s1, err := ktest.Start(http.HandlerFunc(ktest.StringHandler("s1")))
	assert.NoError(t, err)
	s2, err := ktest.Start(http.HandlerFunc(ktest.StringHandler("s2")))
	assert.NoError(t, err)

	initial := PublicConfig("test.lan", "/", s1, "*")
	updated := PublicConfig("test.lan", "/", s2, "*")

	rng := rand.New(rand.NewSource(1))
	var fe string
	var wg sync.WaitGroup
	ep, err := New(rng, WithTestFrontend(Server(&wg, &fe)), WithConfig(initial))
	assert.NoError(t, err)

	RunWithFrontend(t, ep)

	body := ""
	err = protocol.Get(fe, protocol.Read(protocol.String(&body)), protocol.WithRequestOptions(krequest.SetHost("test.lan")), protocol.WithClientOptions(kclient.WithTransport(&http.Transport{DisableKeepAlives: true})))
	assert.NoError(t, err)
	assert.Equal(t, "s1", body)

	err = ep.ApplyConfigStruct(updated)
	assert.NoError(t, err)

	err = protocol.Get(fe, protocol.Read(protocol.String(&body)), protocol.WithRequestOptions(krequest.SetHost("test.lan")), protocol.WithClientOptions(kclient.WithTransport(&http.Transport{DisableKeepAlives: true})))
	assert.NoError(t, err)
	assert.Equal(t, "s2", body)
}

func TestApplyConfigStructConcurrentReloadsPublishConsistentState(t *testing.T) {
	s1, err := ktest.Start(http.HandlerFunc(ktest.StringHandler("s1")))
	require.NoError(t, err)
	s2, err := ktest.Start(http.HandlerFunc(ktest.StringHandler("s2")))
	require.NoError(t, err)

	configFor := func(to string) Config {
		return Config{
			ProxyModules: map[string]ProxyModule{
				"default": {To: to},
			},
			Mapping: []Mapping{
				{
					From:   httpp.HostPath{Host: "test.lan", Path: "/"},
					Auth:   httpp.MappingPublic,
					Module: "default",
					Target: Target{Proxy: &ProxyTarget{}},
				},
			},
		}
	}

	initial := configFor(s1)
	updates := []Config{configFor(s1), configFor(s2)}
	ep, err := New(rand.New(rand.NewSource(1)), WithConfig(initial))
	require.NoError(t, err)
	defer ep.Close()

	start := make(chan struct{})
	errs := make(chan error, 20)
	for ix := 0; ix < cap(errs); ix++ {
		ix := ix
		go func() {
			<-start
			errs <- ep.ApplyConfigStruct(updates[ix%len(updates)])
		}()
	}
	close(start)
	for ix := 0; ix < cap(errs); ix++ {
		require.NoError(t, <-errs)
	}

	active := ep.GetActiveConfig()
	require.Contains(t, active.Config.ProxyModules, "default")
	finalTo := active.Config.ProxyModules["default"].To
	require.Contains(t, []string{s1, s2}, finalTo)

	ep.mu.Lock()
	module, ok := ep.modules["proxy:default"].(*proxyRuntimeModule)
	moduleCount := countProxyModules(ep.modules)
	ep.mu.Unlock()
	require.True(t, ok)
	assert.Equal(t, 1, moduleCount)
	assert.Equal(t, finalTo, module.module.To)
}

func TestCloseWaitsForRunProxyBeforeClosingModules(t *testing.T) {
	requestStarted := make(chan struct{})
	releaseRequest := make(chan struct{})
	var startedOnce sync.Once
	backend, err := ktest.Start(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		startedOnce.Do(func() {
			close(requestStarted)
		})
		<-releaseRequest
		_, _ = w.Write([]byte("done"))
	}))
	require.NoError(t, err)

	config := PublicConfig("frontend.test", "/", backend, "*")
	config.Listeners = []Listener{{Name: "http", Bind: "127.0.0.1:0"}}
	ep, err := New(rand.New(rand.NewSource(1)), WithConfig(config))
	require.NoError(t, err)

	observer := newCloseObserverModule("observer:test")
	ep.mu.Lock()
	ep.modules[observer.ID()] = observer
	ep.mu.Unlock()

	runDone := make(chan error, 1)
	go func() {
		runDone <- ep.RunProxy()
	}()
	require.Eventually(t, func() bool {
		_, ok := ep.ListenerAddr("http")
		return ok
	}, 5*time.Second, 20*time.Millisecond)
	addr, ok := ep.ListenerAddr("http")
	require.True(t, ok)

	req, err := http.NewRequest(http.MethodGet, "http://"+addr+"/", nil)
	require.NoError(t, err)
	req.Host = "frontend.test"
	responseDone := make(chan error, 1)
	go func() {
		resp, err := http.DefaultClient.Do(req)
		if resp != nil {
			_, copyErr := io.Copy(io.Discard, resp.Body)
			closeErr := resp.Body.Close()
			err = errors.Join(err, copyErr, closeErr)
		}
		responseDone <- err
	}()

	select {
	case <-requestStarted:
	case <-time.After(5 * time.Second):
		require.Fail(t, "timed out waiting for blocked request")
	}

	closeDone := make(chan error, 1)
	go func() {
		closeDone <- ep.Close()
	}()

	select {
	case <-observer.closed:
		require.Fail(t, "module closed before RunProxy drained")
	case <-time.After(100 * time.Millisecond):
	}
	select {
	case err := <-closeDone:
		require.Failf(t, "Close returned before blocked request drained", "%v", err)
	case <-time.After(100 * time.Millisecond):
	}

	close(releaseRequest)
	select {
	case err := <-responseDone:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		require.Fail(t, "timed out waiting for response")
	}
	select {
	case err := <-closeDone:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		require.Fail(t, "timed out waiting for Close")
	}
	select {
	case err := <-runDone:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		require.Fail(t, "timed out waiting for RunProxy")
	}
	select {
	case <-observer.closed:
	default:
		require.Fail(t, "module was not closed after RunProxy drained")
	}
}

func TestApplyConfigStructClosesStaleModulesAfterListenerDrain(t *testing.T) {
	requestStarted := make(chan struct{})
	releaseRequest := make(chan struct{})
	var startedOnce sync.Once
	firstBackend, err := ktest.Start(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		startedOnce.Do(func() {
			close(requestStarted)
		})
		<-releaseRequest
		_, _ = w.Write([]byte("first"))
	}))
	require.NoError(t, err)
	secondBackend, err := ktest.Start(http.HandlerFunc(ktest.StringHandler("second")))
	require.NoError(t, err)

	initial := PublicConfig("frontend.test", "/", firstBackend, "*")
	initial.Listeners = []Listener{{Name: "http", Bind: "127.0.0.1:0"}}
	updated := PublicConfig("frontend.test", "/", secondBackend, "*")
	updated.Listeners = []Listener{{Name: "http", Bind: "127.0.0.1:0"}}
	ep, err := New(rand.New(rand.NewSource(1)), WithConfig(initial))
	require.NoError(t, err)
	listeners := startEnproxyWithListeners(t, ep)

	observer := newCloseObserverModule("observer:test")
	ep.mu.Lock()
	ep.modules[observer.ID()] = observer
	ep.mu.Unlock()

	req, err := http.NewRequest(http.MethodGet, listeners["http"], nil)
	require.NoError(t, err)
	req.Host = "frontend.test"
	responseDone := make(chan error, 1)
	go func() {
		resp, err := http.DefaultClient.Do(req)
		if resp != nil {
			_, copyErr := io.Copy(io.Discard, resp.Body)
			closeErr := resp.Body.Close()
			err = errors.Join(err, copyErr, closeErr)
		}
		responseDone <- err
	}()

	select {
	case <-requestStarted:
	case <-time.After(5 * time.Second):
		require.Fail(t, "timed out waiting for blocked request")
	}

	require.NoError(t, ep.ApplyConfigStruct(updated))
	select {
	case <-observer.closed:
		require.Fail(t, "module closed before old listener generation drained")
	case <-time.After(100 * time.Millisecond):
	}

	resp, body := GetWithHost(t, listeners["http"], "frontend.test")
	require.NotNil(t, resp)
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, "second", body)

	close(releaseRequest)
	select {
	case err := <-responseDone:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		require.Fail(t, "timed out waiting for old response")
	}
	select {
	case <-observer.closed:
	case <-time.After(5 * time.Second):
		require.Fail(t, "stale module was not closed after listener drain")
	}
}

func TestApplyConfigStructReconcilesMixedRouteChanges(t *testing.T) {
	s1, err := ktest.Start(http.HandlerFunc(ktest.StringHandler("s1")))
	assert.NoError(t, err)
	s2, err := ktest.Start(http.HandlerFunc(ktest.StringHandler("s2")))
	assert.NoError(t, err)
	s3, err := ktest.Start(http.HandlerFunc(ktest.StringHandler("s3")))
	assert.NoError(t, err)
	s4, err := ktest.Start(http.HandlerFunc(ktest.StringHandler("s4")))
	assert.NoError(t, err)

	unchangedInitial := httpp.Mapping{
		From: httpp.HostPath{
			Host: "test.lan",
			Path: "/unchanged",
		},
		Auth: httpp.MappingPublic,
		To:   s1,
	}
	changedInitial := httpp.Mapping{
		From: httpp.HostPath{
			Host: "test.lan",
			Path: "/changed",
		},
		Auth: httpp.MappingPublic,
		To:   s2,
	}
	removedInitial := httpp.Mapping{
		From: httpp.HostPath{
			Host: "test.lan",
			Path: "/removed",
		},
		Auth: httpp.MappingPublic,
		To:   s3,
	}
	changedUpdated := changedInitial
	changedUpdated.To = s3
	addedUpdated := httpp.Mapping{
		From: httpp.HostPath{
			Host: "test.lan",
			Path: "/added",
		},
		Auth: httpp.MappingPublic,
		To:   s4,
	}

	initial := Config{
		ProxyModules: map[string]ProxyModule{
			"unchanged": {},
			"changed":   {},
			"removed":   {},
		},
		Mapping: []Mapping{
			NamedProxyMapping("unchanged", unchangedInitial),
			NamedProxyMapping("changed", changedInitial),
			NamedProxyMapping("removed", removedInitial),
		},
	}
	updated := Config{
		ProxyModules: map[string]ProxyModule{
			"unchanged": {},
			"changed":   {},
			"added":     {},
		},
		Mapping: []Mapping{
			NamedProxyMapping("unchanged", unchangedInitial),
			NamedProxyMapping("changed", changedUpdated),
			NamedProxyMapping("added", addedUpdated),
		},
	}

	rng := rand.New(rand.NewSource(1))
	var fe string
	var wg sync.WaitGroup
	ep, err := New(rng, WithTestFrontend(Server(&wg, &fe)), WithConfig(initial))
	assert.NoError(t, err)

	unchangedBefore := proxyModuleForMapping(t, ep.modules, NamedProxyMapping("unchanged", unchangedInitial))
	changedBefore := proxyModuleForMapping(t, ep.modules, NamedProxyMapping("changed", changedInitial))
	removedBefore := proxyModuleForMapping(t, ep.modules, NamedProxyMapping("removed", removedInitial))

	RunWithFrontend(t, ep)

	body := ""
	err = protocol.Get(fe+"unchanged", protocol.Read(protocol.String(&body)), protocol.WithRequestOptions(krequest.SetHost("test.lan")))
	assert.NoError(t, err)
	assert.Equal(t, "s1", body)
	err = protocol.Get(fe+"changed", protocol.Read(protocol.String(&body)), protocol.WithRequestOptions(krequest.SetHost("test.lan")))
	assert.NoError(t, err)
	assert.Equal(t, "s2", body)
	err = protocol.Get(fe+"removed", protocol.Read(protocol.String(&body)), protocol.WithRequestOptions(krequest.SetHost("test.lan")))
	assert.NoError(t, err)
	assert.Equal(t, "s3", body)

	err = ep.ApplyConfigStruct(updated)
	assert.NoError(t, err)

	unchangedAfter := proxyModuleForMapping(t, ep.modules, NamedProxyMapping("unchanged", unchangedInitial))
	changedAfter := proxyModuleForMapping(t, ep.modules, NamedProxyMapping("changed", changedUpdated))
	addedAfter := proxyModuleForMapping(t, ep.modules, NamedProxyMapping("added", addedUpdated))
	assert.True(t, sameProxyHandlerCache(unchangedBefore, unchangedAfter))
	assert.True(t, sameProxyHandlerCache(changedBefore, changedAfter))
	assert.NotNil(t, addedAfter)

	_, found := ep.modules["proxy:removed"]
	assert.False(t, found)
	assert.NotNil(t, removedBefore)

	err = protocol.Get(fe+"unchanged", protocol.Read(protocol.String(&body)), protocol.WithRequestOptions(krequest.SetHost("test.lan")))
	assert.NoError(t, err)
	assert.Equal(t, "s1", body)

	err = protocol.Get(fe+"changed", protocol.Read(protocol.String(&body)), protocol.WithRequestOptions(krequest.SetHost("test.lan")))
	assert.NoError(t, err)
	assert.Equal(t, "s3", body)

	var herr *protocol.HTTPError
	err = protocol.Get(fe+"removed", protocol.Read(protocol.String(&body)), protocol.WithRequestOptions(krequest.SetHost("test.lan")))
	assert.ErrorAs(t, err, &herr)
	assert.Equal(t, http.StatusNotFound, herr.Resp.StatusCode)

	err = protocol.Get(fe+"added", protocol.Read(protocol.String(&body)), protocol.WithRequestOptions(krequest.SetHost("test.lan")))
	assert.NoError(t, err)
	assert.Equal(t, "s4", body)
}

func TestApplyConfigStructAppliesDomainChangesAfterStart(t *testing.T) {
	s1, err := ktest.Start(http.HandlerFunc(ktest.StringHandler("s1")))
	assert.NoError(t, err)

	initial := PublicConfig("test1.lan", "/", s1, "*")
	updated := PublicConfig("test2.lan", "/", s1, "*")

	rng := rand.New(rand.NewSource(1))
	var fe string
	var wg sync.WaitGroup
	ep, err := New(rng, WithTestFrontend(Server(&wg, &fe)), WithConfig(initial))
	assert.NoError(t, err)

	RunWithFrontend(t, ep)

	err = ep.ApplyConfigStruct(updated)
	assert.NoError(t, err)

	body := ""
	var herr *protocol.HTTPError
	err = protocol.Get(fe, protocol.Read(protocol.String(&body)), protocol.WithRequestOptions(krequest.SetHost("test1.lan")))
	assert.ErrorAs(t, err, &herr)
	assert.Equal(t, http.StatusNotFound, herr.Resp.StatusCode)

	body = ""
	err = protocol.Get(fe, protocol.Read(protocol.String(&body)), protocol.WithRequestOptions(krequest.SetHost("test2.lan")))
	assert.NoError(t, err)
	assert.Equal(t, "s1", body)
}

func TestApplyConfigStructRejectsInvalidUpdates(t *testing.T) {
	s1, err := ktest.Start(http.HandlerFunc(ktest.StringHandler("s1")))
	assert.NoError(t, err)

	initial := PublicConfig("test.lan", "/", s1, "*")

	rng := rand.New(rand.NewSource(1))
	var fe string
	var wg sync.WaitGroup
	ep, err := New(rng, WithTestFrontend(Server(&wg, &fe)), WithConfig(initial))
	assert.NoError(t, err)

	RunWithFrontend(t, ep)

	body := ""
	err = protocol.Get(fe, protocol.Read(protocol.String(&body)), protocol.WithRequestOptions(krequest.SetHost("test.lan")))
	assert.NoError(t, err)
	assert.Equal(t, "s1", body)

	err = ep.ApplyConfigStruct(Config{})
	assert.Regexp(t, "config file.*has no Mapping.*defined", err)

	err = protocol.Get(fe, protocol.Read(protocol.String(&body)), protocol.WithRequestOptions(krequest.SetHost("test.lan")))
	assert.NoError(t, err)
	assert.Equal(t, "s1", body)
}

func TestApplyConfigStructNormalizesHostNames(t *testing.T) {
	s1, err := ktest.Start(http.HandlerFunc(ktest.StringHandler("s1")))
	assert.NoError(t, err)

	config := PublicConfig(" TeSt.Lan. ", "/", s1, "*")

	rng := rand.New(rand.NewSource(1))
	var fe string
	var wg sync.WaitGroup
	ep, err := New(rng, WithTestFrontend(Server(&wg, &fe)), WithConfig(config))
	assert.NoError(t, err)

	RunWithFrontend(t, ep)

	body := ""
	err = protocol.Get(fe, protocol.Read(protocol.String(&body)), protocol.WithRequestOptions(krequest.SetHost("test.lan")))
	assert.NoError(t, err)
	assert.Equal(t, "s1", body)

	err = protocol.Get(fe, protocol.Read(protocol.String(&body)), protocol.WithRequestOptions(krequest.SetHost("TEST.LAN")))
	assert.NoError(t, err)
	assert.Equal(t, "s1", body)

	err = protocol.Get(fe, protocol.Read(protocol.String(&body)), protocol.WithRequestOptions(krequest.SetHost("test.lan.")))
	assert.NoError(t, err)
	assert.Equal(t, "s1", body)

	assert.Equal(t, []string{"test.lan"}, ep.domains)
}

func TestApplyConfigStructRejectsNormalizedHostCollisions(t *testing.T) {
	s1, err := ktest.Start(http.HandlerFunc(ktest.StringHandler("s1")))
	assert.NoError(t, err)
	s2, err := ktest.Start(http.HandlerFunc(ktest.StringHandler("s2")))
	assert.NoError(t, err)

	config := Config{
		Mapping: ProxyMappings(
			httpp.Mapping{
				From: httpp.HostPath{
					Host: "TEST.LAN",
					Path: "/",
				},
				Auth: httpp.MappingPublic,
				To:   s1,
			},
			httpp.Mapping{
				From: httpp.HostPath{
					Host: "test.lan.",
					Path: "/",
				},
				Auth: httpp.MappingPublic,
				To:   s2,
			},
		),
	}

	rng := rand.New(rand.NewSource(1))
	ep, err := New(rng, WithConfig(config))
	assert.Nil(t, ep)
	assert.Regexp(t, "duplicate route", err)
}

func TestApplyConfigFileSwapsActiveRoutes(t *testing.T) {
	s1, err := ktest.Start(http.HandlerFunc(ktest.StringHandler("s1")))
	assert.NoError(t, err)
	s2, err := ktest.Start(http.HandlerFunc(ktest.StringHandler("s2")))
	assert.NoError(t, err)

	initial := PublicConfig("test.lan", "/", s1, "*")
	updated := PublicConfig("test.lan", "/", s2, "*")
	updatedJSON, err := json.Marshal(updated)
	assert.NoError(t, err)

	rng := rand.New(rand.NewSource(1))
	var fe string
	var wg sync.WaitGroup
	ep, err := New(rng, WithTestFrontend(Server(&wg, &fe)), WithConfig(initial))
	assert.NoError(t, err)

	RunWithFrontend(t, ep)

	body := ""
	err = protocol.Get(fe, protocol.Read(protocol.String(&body)), protocol.WithRequestOptions(krequest.SetHost("test.lan")), protocol.WithClientOptions(kclient.WithTransport(&http.Transport{DisableKeepAlives: true})))
	assert.NoError(t, err)
	assert.Equal(t, "s1", body)

	err = ep.ApplyConfigFile("config.json", updatedJSON)
	assert.NoError(t, err)

	err = protocol.Get(fe, protocol.Read(protocol.String(&body)), protocol.WithRequestOptions(krequest.SetHost("test.lan")), protocol.WithClientOptions(kclient.WithTransport(&http.Transport{DisableKeepAlives: true})))
	assert.NoError(t, err)
	assert.Equal(t, "s2", body)
}

func TestApplyConfigStructReusesNasshProxyWhenRoutePolicyChanges(t *testing.T) {
	cookie := &oauth.CredentialsCookie{
		Identity: oauth.Identity{
			Id:           "id",
			Username:     "username",
			Organization: "organization",
		},
	}

	initial := Config{
		Mapping: []Mapping{
			NasshMapping(""),
		},
		Policies: map[string]authorization.PolicyConfig{
			"default": {Rules: []string{"&dest-ip:10.0.0.1", "+user:username"}},
		},
	}
	updated := Config{
		Mapping: []Mapping{
			NasshMapping(""),
		},
		Policies: map[string]authorization.PolicyConfig{
			"default": {Rules: []string{"&dest-ip:10.0.0.2", "+user:username"}},
		},
	}

	rng := rand.New(rand.NewSource(1))
	ep, err := New(rng,
		WithConfig(initial),
		WithAuthenticator(Allow(cookie)),
		WithNasshpMods(nasshp.WithSymmetricOptions(token.WithGeneratedSymmetricKey(0))),
	)
	assert.NoError(t, err)
	nasshModule, ok := ep.modules["nassh:default"]
	assert.True(t, ok)
	nproxy, ok := nasshModule.(*nasshRuntimeModule)
	assert.True(t, ok)
	registered := ep.moduleMetrics.active["nassh:default"]
	require.NotNil(t, registered)

	err = ep.ApplyConfigStruct(updated)
	assert.NoError(t, err)
	nasshUpdated, ok := ep.modules["nassh:default"]
	assert.True(t, ok)
	nproxyUpdated, ok := nasshUpdated.(*nasshRuntimeModule)
	assert.True(t, ok)
	assert.Same(t, nproxy, nproxyUpdated)
	assert.Same(t, nproxy.proxy, nproxyUpdated.proxy)
	assert.Same(t, registered, ep.moduleMetrics.active["nassh:default"])
	assert.Same(t, nproxyUpdated, ep.moduleMetrics.active["nassh:default"].module)
}

func TestOmittedNasshModuleUsesDefaultIdentity(t *testing.T) {
	config := Config{
		NasshModules: map[string]NasshModule{
			"default": {},
		},
		Mapping: []Mapping{
			NasshMapping("nassh.test"),
		},
	}

	rng := rand.New(rand.NewSource(1))
	ep, err := New(
		rng,
		WithConfig(config),
		WithDisabledNasshAuthentication(true),
		WithNasshpMods(nasshp.WithSymmetricOptions(token.WithGeneratedSymmetricKey(0))),
	)
	assert.NoError(t, err)
	assert.Contains(t, ep.modules, "nassh:default")
	assert.NotContains(t, ep.modules, "nassh:")
}

func TestNasshMappingHostBindsAndDefinesRelayHost(t *testing.T) {
	flags := DefaultFlags()
	setTestHTTPFlags(flags)
	flags.Nassh.RelayHost = "relay.test:8443"

	config := Config{
		Mapping: []Mapping{
			{
				From: httpp.HostPath{
					Host: "frontend.test",
					Path: "/",
				},
				Target: Target{Nassh: &NasshTarget{}},
			},
		},
	}

	rng := rand.New(rand.NewSource(1))
	var fe string
	var wg sync.WaitGroup
	ep, err := New(
		rng,
		WithTestFrontend(Server(&wg, &fe)),
		WithConfig(config),
		WithDisabledNasshAuthentication(true),
		WithNasshpMods(nasshp.FromFlags(flags.Nassh)),
	)
	assert.NoError(t, err)

	RunWithFrontend(t, ep)

	resp, _ := GetWithHost(t, fe+"cookie?ext=test-ext&path=html/nassh.html", "frontend.test")
	assert.Equal(t, http.StatusTemporaryRedirect, resp.StatusCode)
	assert.Contains(t, resp.Header.Get("Location"), "#nasshp-enkit@frontend.test")

	resp, _ = GetWithHost(t, fe+"cookie?ext=test-ext&path=html/nassh.html", "relay.test:8443")
	assert.Equal(t, http.StatusNotFound, resp.StatusCode)
}

func TestNasshRelayHostFromConfigOverridesGlobalDefault(t *testing.T) {
	config := Config{
		NasshModules: map[string]NasshModule{
			"module": {RelayHost: "module.test:8443"},
		},
		Mapping: []Mapping{
			{
				Module: "module",
				From: httpp.HostPath{
					Host: "frontend.test",
					Path: "/",
				},
				Target: Target{Nassh: &NasshTarget{}},
			},
		},
	}

	rng := rand.New(rand.NewSource(1))
	var fe string
	var wg sync.WaitGroup
	ep, err := New(
		rng,
		WithTestFrontend(Server(&wg, &fe)),
		WithConfig(config),
		WithDisabledNasshAuthentication(true),
		WithNasshpMods(
			nasshp.WithRelayHost("global.test:443"),
			nasshp.WithSymmetricOptions(token.WithGeneratedSymmetricKey(0)),
		),
	)
	assert.NoError(t, err)

	RunWithFrontend(t, ep)

	resp, _ := GetWithHost(t, fe+"cookie?ext=test-ext&path=html/nassh.html", "frontend.test")
	assert.Equal(t, http.StatusTemporaryRedirect, resp.StatusCode)
	assert.Contains(t, resp.Header.Get("Location"), "#nasshp-enkit@module.test:8443")

	resp, _ = GetWithHost(t, fe+"cookie?ext=test-ext&path=html/nassh.html", "module.test:8443")
	assert.Equal(t, http.StatusNotFound, resp.StatusCode)

	resp, _ = GetWithHost(t, fe+"cookie?ext=test-ext&path=html/nassh.html", "global.test:443")
	assert.Equal(t, http.StatusNotFound, resp.StatusCode)
}

func TestApplyConfigStructAllowsSharedNasshRelayHostAcrossFrontendHosts(t *testing.T) {
	config := Config{
		Mapping: []Mapping{
			{
				From:   httpp.HostPath{Host: "front-a.test", Path: "/"},
				Target: Target{Nassh: &NasshTarget{RelayHost: "relay.test:8443"}},
			},
			{
				From:   httpp.HostPath{Host: "front-b.test", Path: "/"},
				Target: Target{Nassh: &NasshTarget{RelayHost: "relay.test:8443"}},
			},
		},
	}

	ep, err := New(
		rand.New(rand.NewSource(1)),
		WithConfig(config),
		WithDisabledNasshAuthentication(true),
		WithNasshpMods(nasshp.WithSymmetricOptions(token.WithGeneratedSymmetricKey(0))),
	)
	require.NoError(t, err)
	require.NoError(t, ep.Close())
}

func TestApplyConfigStructAllowsSharedNasshRelayHostAcrossFrontendAndRelayHosts(t *testing.T) {
	for _, config := range []Config{
		{
			Mapping: []Mapping{
				{
					From:   httpp.HostPath{Host: "front-a.test", Path: "/"},
					Target: Target{Nassh: &NasshTarget{RelayHost: "relay.test:8443"}},
				},
				{
					From:   httpp.HostPath{Host: "relay.test:8443", Path: "/"},
					Target: Target{Nassh: &NasshTarget{RelayHost: "relay.test:8443"}},
				},
			},
		},
		{
			Mapping: []Mapping{
				{
					From:   httpp.HostPath{Host: "relay.test:8443", Path: "/"},
					Target: Target{Nassh: &NasshTarget{RelayHost: "relay.test:8443"}},
				},
				{
					From:   httpp.HostPath{Host: "front-a.test", Path: "/"},
					Target: Target{Nassh: &NasshTarget{RelayHost: "relay.test:8443"}},
				},
			},
		},
	} {
		ep, err := New(
			rand.New(rand.NewSource(1)),
			WithConfig(config),
			WithDisabledNasshAuthentication(true),
			WithNasshpMods(nasshp.WithSymmetricOptions(token.WithGeneratedSymmetricKey(0))),
		)
		require.NoError(t, err)
		require.NoError(t, ep.Close())
	}
}

func TestExplicitNasshRelayRouteOwnsItsAuthentication(t *testing.T) {
	verifyingKey, _, err := token.GenerateSigningKey(rand.New(rand.NewSource(2)))
	require.NoError(t, err)
	external := oauth.DefaultRedirectorFlags()
	external.AuthURL = "https://identity.example.test/login"
	external.SymmetricKey = bytes.Repeat([]byte{1}, 16)
	external.TokenVerifyingKey = append([]byte(nil), verifyingKey[:]...)

	config := Config{
		AuthenticationModules: map[string]AuthenticationModule{
			"identity": {External: external},
		},
		Policies: map[string]authorization.PolicyConfig{
			"default": {Rules: []string{"+domain:example.test"}},
		},
		Mapping: []Mapping{
			{
				From:   httpp.HostPath{Host: "frontend.test", Path: "/"},
				Auth:   httpp.MappingPublic,
				Target: Target{Nassh: &NasshTarget{RelayHost: "relay.test:8443"}},
			},
			{
				From:   httpp.HostPath{Host: "relay.test:8443", Path: "/"},
				Auth:   httpp.MappingAuth("identity"),
				Target: Target{Nassh: &NasshTarget{RelayHost: "relay.test:8443"}},
			},
		},
	}

	var frontend string
	var wait sync.WaitGroup
	ep, err := New(
		rand.New(rand.NewSource(1)),
		WithConfig(config),
		WithTestFrontend(Server(&wait, &frontend)),
		WithNasshpMods(nasshp.WithSymmetricOptions(token.WithGeneratedSymmetricKey(0))),
	)
	require.NoError(t, err)
	RunWithFrontend(t, ep)

	response, _ := GetWithHost(t, frontend+"cookie?ext=test-ext&path=html/nassh.html", "frontend.test")
	require.NotNil(t, response)
	assert.Equal(t, http.StatusTemporaryRedirect, response.StatusCode)
	assert.Contains(t, response.Header.Get("Location"), "#nasshp-enkit@relay.test:8443")

	response, _ = GetWithHost(t, frontend+"cookie?ext=test-ext&path=html/nassh.html", "relay.test:8443")
	require.NotNil(t, response)
	assert.Equal(t, http.StatusTemporaryRedirect, response.StatusCode)
	assert.True(t, strings.HasPrefix(response.Header.Get("Location"), external.AuthURL))
}

func TestApplyConfigStructRejectsDuplicateExplicitNasshMappingsOnSameHost(t *testing.T) {
	config := Config{
		Mapping: []Mapping{
			{
				From:   httpp.HostPath{Host: "relay.test:8443", Path: "/"},
				Target: Target{Nassh: &NasshTarget{RelayHost: "relay.test:8443"}},
			},
			{
				From:   httpp.HostPath{Host: "relay.test:8443", Path: "/"},
				Target: Target{Nassh: &NasshTarget{RelayHost: "relay.test:8443"}},
			},
		},
	}

	_, err := New(
		rand.New(rand.NewSource(1)),
		WithConfig(config),
		WithDisabledNasshAuthentication(true),
		WithNasshpMods(nasshp.WithSymmetricOptions(token.WithGeneratedSymmetricKey(0))),
	)
	require.Error(t, err)
	assert.ErrorContains(t, err, "duplicate route")
}

func TestNasshTargetRelayHostDoesNotReplaceModule(t *testing.T) {

	initial := Config{
		NasshModules: map[string]NasshModule{
			"module": {},
		},
		Mapping: []Mapping{
			{
				Module: "module",
				From: httpp.HostPath{
					Host: "frontend.test",
					Path: "/",
				},
				Target: Target{Nassh: &NasshTarget{RelayHost: "old.test:443"}},
			},
		},
	}
	updated := Config{
		NasshModules: map[string]NasshModule{
			"module": {},
		},
		Mapping: []Mapping{
			{
				Module: "module",
				From: httpp.HostPath{
					Host: "frontend.test",
					Path: "/",
				},
				Target: Target{Nassh: &NasshTarget{RelayHost: "new.test:443"}},
			},
		},
	}

	rng := rand.New(rand.NewSource(1))
	var fe string
	var wg sync.WaitGroup
	ep, err := New(
		rng,
		WithTestFrontend(Server(&wg, &fe)),
		WithConfig(initial),
		WithDisabledNasshAuthentication(true),
		WithNasshpMods(nasshp.WithSymmetricOptions(token.WithGeneratedSymmetricKey(0))),
	)
	assert.NoError(t, err)
	module, ok := ep.modules["nassh:module"].(*nasshRuntimeModule)
	assert.True(t, ok)

	err = ep.ApplyConfigStruct(updated)
	assert.NoError(t, err)
	updatedModule, ok := ep.modules["nassh:module"].(*nasshRuntimeModule)
	assert.True(t, ok)
	assert.Same(t, module.proxy, updatedModule.proxy)
	assert.ElementsMatch(t, []string{"frontend.test"}, ep.domains)

	RunWithFrontend(t, ep)

	resp, _ := GetWithHost(t, fe+"cookie?ext=test-ext&path=html/nassh.html", "frontend.test")
	assert.Equal(t, http.StatusTemporaryRedirect, resp.StatusCode)
	assert.Contains(t, resp.Header.Get("Location"), "#nasshp-enkit@new.test:443")

	resp, _ = GetWithHost(t, fe+"cookie?ext=test-ext&path=html/nassh.html", "new.test:443")
	assert.Equal(t, http.StatusNotFound, resp.StatusCode)

	resp, _ = GetWithHost(t, fe+"cookie?ext=test-ext&path=html/nassh.html", "old.test:443")
	assert.Equal(t, http.StatusNotFound, resp.StatusCode)
}

func TestApplyConfigStructDoesNotCollectAdvertisedNasshRelayDomains(t *testing.T) {
	config := Config{
		NasshModules: map[string]NasshModule{
			"module": {RelayHost: "relay.test:8443"},
		},
		Mapping: []Mapping{
			{
				Module: "module",
				From: httpp.HostPath{
					Host: "frontend.test",
					Path: "/",
				},
				Target: Target{Nassh: &NasshTarget{}},
			},
		},
	}

	rng := rand.New(rand.NewSource(1))
	ep, err := New(
		rng,
		WithConfig(config),
		WithDisabledNasshAuthentication(true),
		WithNasshpMods(nasshp.WithSymmetricOptions(token.WithGeneratedSymmetricKey(0))),
	)
	assert.NoError(t, err)
	assert.ElementsMatch(t, []string{"frontend.test"}, ep.domains)
}

func TestApplyConfigStructReusesUnchangedProxyHandlers(t *testing.T) {
	s1, err := ktest.Start(http.HandlerFunc(ktest.StringHandler("s1")))
	assert.NoError(t, err)
	s2, err := ktest.Start(http.HandlerFunc(ktest.StringHandler("s2")))
	assert.NoError(t, err)

	initial := Config{
		ProxyModules: map[string]ProxyModule{
			"default": {To: s1},
		},
		Mapping: []Mapping{
			{
				From: httpp.HostPath{Host: "test.lan", Path: "/"},
				Auth: httpp.MappingPublic,
				Target: Target{
					Proxy: &ProxyTarget{},
				},
			},
		},
	}
	updated := Config{
		ProxyModules: map[string]ProxyModule{
			"default": {To: s2},
		},
		Mapping: initial.Mapping,
	}

	rng := rand.New(rand.NewSource(1))
	ep, err := New(rng, WithConfig(initial))
	assert.NoError(t, err)

	reused := singleProxyModule(t, ep.modules)
	initialEffective := httpp.Mapping{
		From: httpp.HostPath{Host: "test.lan", Path: "/"},
		Auth: httpp.MappingPublic,
		To:   s1,
	}
	updatedEffective := initialEffective
	updatedEffective.To = s2
	initialHandler := proxyHandlerForMapping(t, reused, initialEffective)

	err = ep.ApplyConfigStruct(initial)
	assert.NoError(t, err)
	sameConfig := singleProxyModule(t, ep.modules)
	assert.True(t, sameProxyHandlerCache(reused, sameConfig))
	assert.Same(t, initialHandler, proxyHandlerForMapping(t, sameConfig, initialEffective))

	err = ep.ApplyConfigStruct(updated)
	assert.NoError(t, err)
	changedConfig := singleProxyModule(t, ep.modules)
	assert.True(t, sameProxyHandlerCache(reused, changedConfig))
	assert.NotSame(t, initialHandler, proxyHandlerForMapping(t, changedConfig, updatedEffective))
}

func TestApplyConfigStructReplacesNamedProxyHandlerAcrossBackendChange(t *testing.T) {
	s1, err := ktest.Start(http.HandlerFunc(ktest.StringHandler("s1")))
	assert.NoError(t, err)
	s2, err := ktest.Start(http.HandlerFunc(ktest.StringHandler("s2")))
	assert.NoError(t, err)

	initialMapping := httpp.Mapping{
		Name: "api",
		From: httpp.HostPath{Host: "test.lan", Path: "/"},
		Auth: httpp.MappingPublic,
		To:   s1,
	}
	updatedMapping := initialMapping
	updatedMapping.To = s2
	initial := Config{
		Mapping: ProxyMappings(initialMapping),
	}
	updated := Config{
		Mapping: ProxyMappings(updatedMapping),
	}

	rng := rand.New(rand.NewSource(1))
	var fe string
	var wg sync.WaitGroup
	ep, err := New(rng, WithTestFrontend(Server(&wg, &fe)), WithConfig(initial))
	assert.NoError(t, err)

	RunWithFrontend(t, ep)

	body := ""
	err = protocol.Get(fe, protocol.Read(protocol.String(&body)), protocol.WithRequestOptions(krequest.SetHost("test.lan")))
	assert.NoError(t, err)
	assert.Equal(t, "s1", body)

	initialHandler := proxyHandlerForMapping(t, singleProxyModule(t, ep.modules), initialMapping)

	err = ep.ApplyConfigStruct(updated)
	assert.NoError(t, err)
	assert.NotSame(t, initialHandler, proxyHandlerForMapping(t, singleProxyModule(t, ep.modules), updatedMapping))

	err = protocol.Get(
		fe,
		protocol.Read(protocol.String(&body)),
		protocol.WithClientOptions(kclient.WithTransport(&http.Transport{DisableKeepAlives: true})),
		protocol.WithRequestOptions(krequest.SetHost("test.lan")),
	)
	assert.NoError(t, err)
	assert.Equal(t, "s2", body)
}

func TestRejectedProxyReloadDoesNotCommitStagedHandlers(t *testing.T) {
	s1, err := ktest.Start(http.HandlerFunc(ktest.StringHandler("s1")))
	assert.NoError(t, err)
	s2, err := ktest.Start(http.HandlerFunc(ktest.StringHandler("s2")))
	assert.NoError(t, err)
	s3, err := ktest.Start(http.HandlerFunc(ktest.StringHandler("s3")))
	assert.NoError(t, err)

	initial := Config{
		Mapping: ProxyMappings(httpp.Mapping{
			From: httpp.HostPath{Host: "test.lan", Path: "/"},
			Auth: httpp.MappingPublic,
			To:   s1,
		}),
	}
	updated := Config{
		Mapping: ProxyMappings(
			httpp.Mapping{
				From: httpp.HostPath{Host: "test.lan", Path: "/"},
				Auth: httpp.MappingPublic,
				To:   s2,
			},
			httpp.Mapping{
				From: httpp.HostPath{Host: "test.lan", Path: "/"},
				Auth: httpp.MappingPublic,
				To:   s3,
			},
		),
	}

	rng := rand.New(rand.NewSource(1))
	ep, err := New(rng, WithConfig(initial))
	assert.NoError(t, err)
	module := singleProxyModule(t, ep.modules)
	assert.Len(t, module.handlers, 1)

	err = ep.ApplyConfigStruct(updated)
	assert.ErrorContains(t, err, "duplicate route")
	assert.Same(t, module, singleProxyModule(t, ep.modules))
	assert.Len(t, module.handlers, 1)
}

func TestRejectedNamedProxyReloadDoesNotSwapInnerHandler(t *testing.T) {
	s1, err := ktest.Start(http.HandlerFunc(ktest.StringHandler("s1")))
	assert.NoError(t, err)
	s2, err := ktest.Start(http.HandlerFunc(ktest.StringHandler("s2")))
	assert.NoError(t, err)
	s3, err := ktest.Start(http.HandlerFunc(ktest.StringHandler("s3")))
	assert.NoError(t, err)

	initialMapping := httpp.Mapping{
		Name: "api",
		From: httpp.HostPath{Host: "test.lan", Path: "/"},
		Auth: httpp.MappingPublic,
		To:   s1,
	}
	updatedMapping := initialMapping
	updatedMapping.To = s2
	initial := Config{
		Mapping: ProxyMappings(initialMapping),
	}
	updated := Config{
		Mapping: ProxyMappings(
			updatedMapping,
			httpp.Mapping{
				From: httpp.HostPath{Host: "test.lan", Path: "/"},
				Auth: httpp.MappingPublic,
				To:   s3,
			},
		),
	}

	rng := rand.New(rand.NewSource(1))
	var fe string
	var wg sync.WaitGroup
	ep, err := New(rng, WithTestFrontend(Server(&wg, &fe)), WithConfig(initial))
	assert.NoError(t, err)

	RunWithFrontend(t, ep)

	body := ""
	err = protocol.Get(fe, protocol.Read(protocol.String(&body)), protocol.WithRequestOptions(krequest.SetHost("test.lan")))
	assert.NoError(t, err)
	assert.Equal(t, "s1", body)

	module := singleProxyModule(t, ep.modules)
	initialHandler := proxyHandlerForMapping(t, module, initialMapping)

	err = ep.ApplyConfigStruct(updated)
	assert.ErrorContains(t, err, "duplicate route")
	assert.Same(t, module, singleProxyModule(t, ep.modules))
	assert.Same(t, initialHandler, proxyHandlerForMapping(t, module, initialMapping))

	err = protocol.Get(fe, protocol.Read(protocol.String(&body)), protocol.WithRequestOptions(krequest.SetHost("test.lan")))
	assert.NoError(t, err)
	assert.Equal(t, "s1", body)
}

func TestApplyConfigStructSharesModulesAcrossHosts(t *testing.T) {
	s1, err := ktest.Start(http.HandlerFunc(ktest.StringHandler("s1")))
	assert.NoError(t, err)

	config := Config{
		Mapping: ProxyMappings(
			httpp.Mapping{
				From: httpp.HostPath{
					Host: "one.lan",
					Path: "/",
				},
				Auth: httpp.MappingPublic,
				To:   s1,
			},
			httpp.Mapping{
				From: httpp.HostPath{
					Host: "two.lan",
					Path: "/",
				},
				Auth: httpp.MappingPublic,
				To:   s1,
			},
		),
	}

	rng := rand.New(rand.NewSource(1))
	ep, err := New(rng, WithConfig(config))
	assert.NoError(t, err)
	assert.Equal(t, 1, countProxyModules(ep.modules))
}

func TestApplyConfigStructSeparatesNamedModules(t *testing.T) {
	s1, err := ktest.Start(http.HandlerFunc(ktest.StringHandler("s1")))
	assert.NoError(t, err)

	config := Config{
		ProxyModules: map[string]ProxyModule{
			"one": {},
			"two": {},
		},
		Mapping: []Mapping{
			NamedProxyMapping("one", httpp.Mapping{
				Name: "one",
				From: httpp.HostPath{
					Host: "one.lan",
					Path: "/",
				},
				Auth: httpp.MappingPublic,
				To:   s1,
			}),
			NamedProxyMapping("two", httpp.Mapping{
				Name: "two",
				From: httpp.HostPath{
					Host: "two.lan",
					Path: "/",
				},
				Auth: httpp.MappingPublic,
				To:   s1,
			}),
		},
	}

	rng := rand.New(rand.NewSource(1))
	ep, err := New(rng, WithConfig(config))
	assert.NoError(t, err)
	assert.Equal(t, 2, countProxyModules(ep.modules))
}

func TestSimpleHTTP(t *testing.T) {
	// Create a few http servers to use as backends.
	s1, err := ktest.Start(http.HandlerFunc(ktest.StringHandler("s1")))
	assert.Nil(t, err)
	s2, err := ktest.Start(http.HandlerFunc(ktest.StringHandler("s2")))
	assert.Nil(t, err)
	s3, err := ktest.Start(http.HandlerFunc(ktest.StringHandler("s3")))
	assert.Nil(t, err)
	s4, err := ktest.Start(http.HandlerFunc(ktest.StringHandler("s4")))
	assert.Nil(t, err)

	// Frontend proxy config.
	config := Config{
		Mapping: append(
			ProxyMappings(
				// A single file path on this host.
				httpp.Mapping{
					From: httpp.HostPath{
						Host: "test1.lan",
						Path: "/glad",
					},
					Auth: httpp.MappingPublic,
					To:   s1,
				},

				// Multiple overlapping paths on test2.
				httpp.Mapping{
					From: httpp.HostPath{
						Host: "test2.lan",
						Path: "/",
					},
					Auth: httpp.MappingPublic,
					To:   s2,
				},

				// ... this one is private (but a directory).
				httpp.Mapping{
					From: httpp.HostPath{
						Host: "test2.lan",
						Path: "/oppose/",
					},
					To: s3,
				},

				// ... this one is also private - but access will be denied.
				httpp.Mapping{
					From: httpp.HostPath{
						Host: "test2.lan",
						Path: "/deny/",
					},
					To: s3,
				},

				// ... this one is a prefix of /oppose and public.
				httpp.Mapping{
					From: httpp.HostPath{
						Host: "test2.lan",
						Path: "/opp/",
					},
					Auth: httpp.MappingPublic,
					To:   s4,
				},
			),
			NasshMapping(""),
		),
		Policies: map[string]authorization.PolicyConfig{
			"default": {Rules: []string{"+user:username"}},
		},
	}

	cookie := &oauth.CredentialsCookie{
		Identity: oauth.Identity{
			Id:           "id",
			Username:     "username",
			Organization: "organization",
		},
	}

	rng := rand.New(rand.NewSource(1))

	var fe string
	var metrics string
	var wg sync.WaitGroup
	reg := prometheus.NewRegistry()
	accessLog := []string{}
	accumulator := logger.NewAccumulator()
	ep, err := New(rng, WithTestFrontend(Server(&wg, &fe)), WithConfig(config), WithMetricsStarter(MetricsServer(&wg, &metrics)),
		WithLogging(accumulator), WithAuthenticator(Deny(cookie, []string{"//test2.lan/deny"}, &accessLog)),
		WithNasshpMods(nasshp.WithSymmetricOptions(token.WithGeneratedSymmetricKey(0))),
		WithPrometheus(reg, reg))
	assert.NoError(t, err)
	assert.NotNil(t, ep)

	RunWithFrontend(t, ep)

	var herr *protocol.HTTPError
	body := ""
	metrics += "/metrics"

	// The root fe for test1.lan is not mapped anywhere, should return an error.
	err = protocol.Get(fe, protocol.Read(protocol.String(&body)), protocol.WithRequestOptions(krequest.SetHost("test1.lan")))
	assert.ErrorAs(t, err, &herr)
	assert.Equal(t, http.StatusNotFound, herr.Resp.StatusCode)

	// /glad for test1.lan is mapped to s1, let's check that.
	err = protocol.Get(fe+"glad", protocol.Read(protocol.String(&body)), protocol.WithRequestOptions(krequest.SetHost("test1.lan")))
	assert.NoError(t, err)
	assert.Equal(t, "s1", body)
	// /glad should be an exact match, so /gladder should not match.
	err = protocol.Get(fe+"gladder", protocol.Read(protocol.String(&body)), protocol.WithRequestOptions(krequest.SetHost("test1.lan")))
	assert.ErrorAs(t, err, &herr)
	assert.Equal(t, http.StatusNotFound, herr.Resp.StatusCode)
	// /glad/glod should also not work, as /glad was not configured as a path prefix (not /glad/).
	err = protocol.Get(fe+"glad/glod", protocol.Read(protocol.String(&body)), protocol.WithRequestOptions(krequest.SetHost("test1.lan")))
	assert.ErrorAs(t, err, &herr)
	assert.Equal(t, http.StatusNotFound, herr.Resp.StatusCode)

	// Let's try a single request to test2.lan root.
	err = protocol.Get(fe, protocol.Read(protocol.String(&body)), protocol.WithRequestOptions(krequest.SetHost("test2.lan")))
	assert.NoError(t, err)
	assert.Equal(t, "s2", body)
	// test2.lan maps all prefixes to s2, as it has a default path. Let's test it.
	err = protocol.Get(fe+"darwin/was/right", protocol.Read(protocol.String(&body)), protocol.WithRequestOptions(krequest.SetHost("test2.lan")))
	assert.NoError(t, err)
	assert.Equal(t, "s2", body)

	// Before making any private request, let's ensure no private request was made so far.
	assert.Equal(t, 0, len(accessLog))

	// Private request, should be allowed, but checked with the authenticator.
	// Note that this verifies both that the map works correctly, and that authentication is enforced.
	err = protocol.Get(fe+"oppose", protocol.Read(protocol.String(&body)), protocol.WithRequestOptions(krequest.SetHost("test2.lan")))
	assert.NoError(t, err)
	assert.Equal(t, "s3", body)
	assert.Equal(t, "//test2.lan/oppose", accessLog[len(accessLog)-1])
	// Same for subdirectories.
	err = protocol.Get(fe+"oppose/censorship", protocol.Read(protocol.String(&body)), protocol.WithRequestOptions(krequest.SetHost("test2.lan")))
	assert.NoError(t, err)
	assert.Equal(t, "s3", body)
	assert.Equal(t, "//test2.lan/oppose/censorship", accessLog[len(accessLog)-1])

	// Let's see what happens if the authentication layer denies a request.
	err = protocol.Get(fe+"deny/oppression", protocol.Read(protocol.String(&body)), protocol.WithRequestOptions(krequest.SetHost("test2.lan")))
	assert.ErrorAs(t, err, &herr)
	assert.Equal(t, http.StatusUnauthorized, herr.Resp.StatusCode)
	assert.Equal(t, "//test2.lan/deny/oppression", accessLog[len(accessLog)-1])

	// /opp is a prefix of /oppose, but should still work as expected.
	err = protocol.Get(fe+"opp", protocol.Read(protocol.String(&body)), protocol.WithRequestOptions(krequest.SetHost("test2.lan")))
	assert.NoError(t, err)
	assert.Equal(t, "s4", body)

	// Start an echo server to use as a tunnel backend.
	e, err := echo.New("127.0.0.1:0")
	assert.NoError(t, err)
	assert.NotNil(t, e)

	echoaddress, err := e.Address()
	assert.NoError(t, err)

	defer e.Close()
	go e.Run()

	proxy, err := url.Parse(fe)
	assert.NoError(t, err)

	// Try a tunnel connection.
	pool := nasshp.NewBufferPool(8192)
	tlog := logger.NewAccumulator()
	tunnel, err := ptunnel.NewTunnel(pool, ptunnel.WithLogger(tlog))
	assert.NoError(t, err)
	assert.NotNil(t, tunnel)

	defer tunnel.Close()
	go tunnel.KeepConnected(proxy, echoaddress.IP.String(), uint16(echoaddress.Port))

	send, write := io.Pipe()
	go tunnel.Send(send)

	read, receive := io.Pipe()
	go tunnel.Receive(receive)

	quote := "You never change things by fighting the existing reality. To change something, build a new model that makes the existing model obsolete.\n"
	l, err := write.Write([]byte(quote))
	assert.NoError(t, err)
	assert.Equal(t, len(quote), l)

	rback, err := bufio.NewReader(read).ReadString('\n')
	assert.NoError(t, err)
	assert.Equal(t, quote, rback)

	assert.Nil(t, tlog.Retrieve())

	// This is for defense in depth: check that the test actually connected to the echo server VIA THE PROXY.
	// We do so by verifying that there is a log entry reporting the connection.
	// TODO: once we have better metrics and introspection, do something smarter.
	events := accumulator.Retrieve()
	assert.True(t, len(events) > 1)
	assert.Regexp(t, "- connects "+echoaddress.String(), events[len(events)-1].Message)

	err = protocol.Get(metrics, protocol.Read(protocol.String(&body)))
	assert.NoError(t, err)
	lines := strings.Split(body, "\n")
	// Surely there are more than 10 metrics...
	assert.True(t, len(lines) > 10)
	// Check that all metrics are expected...
	assert.Regexp(t, "(?m)^(#|nasshp_)", body, "%s", body)
}

// Generate metrics through a prometheus PedanticRegistry, so that it will
// report errors like conflicting metric names, incorrect representations, and such.
func TestPedanticMetrics(t *testing.T) {
	// Create a few http servers to use as backends.
	s1, err := ktest.Start(http.HandlerFunc(ktest.StringHandler("s1")))
	assert.Nil(t, err)

	// Simple proxy config.
	config := Config{
		Mapping: append(
			ProxyMappings(
				httpp.Mapping{
					From: httpp.HostPath{
						Host: "test1.lan",
						Path: "/glad",
					},
					Auth: httpp.MappingPublic,
					To:   s1,
				},
			),
			NasshMapping(""),
		),
		Policies: map[string]authorization.PolicyConfig{
			"default": {Rules: []string{"+user:username"}},
		},
	}

	cookie := &oauth.CredentialsCookie{
		Identity: oauth.Identity{
			Id:           "id",
			Username:     "username",
			Organization: "organization",
		},
	}

	var proxy string
	var metrics string
	var wg sync.WaitGroup
	rng := rand.New(rand.NewSource(1))

	// Ensures that no other variables are registered (eg, golang defaults) and...
	// errors out in case there are inconsistencies in the declared variables.
	reg := prometheus.NewPedanticRegistry()
	accumulator := logger.NewAccumulator()
	ep, err := New(rng, WithTestFrontend(Server(&wg, &proxy)), WithMetricsStarter(MetricsServer(&wg, &metrics)),
		WithConfig(config), WithLogging(accumulator), WithAuthenticator(Deny(cookie, nil, nil)),
		WithNasshpMods(nasshp.WithSymmetricOptions(token.WithGeneratedSymmetricKey(0))),
		WithPrometheus(reg, reg))
	assert.NoError(t, err)
	assert.NotNil(t, ep)

	RunWithFrontend(t, ep)

	metrics += "/metrics"
	body := ""

	// The root fe for test1.lan is not mapped anywhere, should return an error.
	err = protocol.Get(metrics, protocol.Read(protocol.String(&body)))
	assert.NoError(t, err, "%s - %r", err, accumulator.Retrieve())
	lines := strings.Split(body, "\n")
	// Surely there are more than 10 metrics...
	assert.True(t, len(lines) > 10)
	// Check that all metrics are expected...
	assert.Regexp(t, "(?m)^(#|nasshp_)", body, "%s", body)
}

func TestMetricsListenerIncludesDefaultGathererMetrics(t *testing.T) {
	backend, err := ktest.Start(http.HandlerFunc(ktest.StringHandler("ok")))
	assert.NoError(t, err)

	name := fmt.Sprintf("enproxy_default_metrics_%d", time.Now().UnixNano())
	counter := prometheus.NewCounter(prometheus.CounterOpts{
		Name: name,
		Help: "test metric registered in the global default registry",
	})
	require.NoError(t, prometheus.DefaultRegisterer.Register(counter))
	defer prometheus.DefaultRegisterer.Unregister(counter)
	counter.Inc()

	var proxy string
	var metrics string
	var wg sync.WaitGroup
	ep, err := New(
		rand.New(rand.NewSource(1)),
		WithTestFrontend(Server(&wg, &proxy)),
		WithMetricsStarter(MetricsServer(&wg, &metrics)),
		WithConfig(PublicConfig("proxy.test", "/", backend)),
	)
	assert.NoError(t, err)
	assert.False(t, samePrometheusValue(ep.register, prometheus.DefaultRegisterer))

	RunWithFrontend(t, ep)

	body := ""
	err = protocol.Get(metrics+"/metrics", protocol.Read(protocol.String(&body)))
	assert.NoError(t, err)
	assert.Contains(t, body, name+" 1")
}

func TestMetricsExportEveryNasshModule(t *testing.T) {
	config := Config{
		NasshModules: map[string]NasshModule{
			"alpha": {RelayHost: "alpha.test"},
			"beta":  {RelayHost: "beta.test:8443"},
		},
		Mapping: []Mapping{
			{
				Module: "alpha",
				From: httpp.HostPath{
					Host: "frontend-alpha.test",
					Path: "/",
				},
				Target: Target{Nassh: &NasshTarget{}},
			},
			{
				Module: "beta",
				From: httpp.HostPath{
					Host: "frontend-beta.test",
					Path: "/",
				},
				Target: Target{Nassh: &NasshTarget{}},
			},
		},
	}

	var proxy string
	var metrics string
	var wg sync.WaitGroup
	rng := rand.New(rand.NewSource(1))
	reg := prometheus.NewPedanticRegistry()
	ep, err := New(
		rng,
		WithTestFrontend(Server(&wg, &proxy)),
		WithMetricsStarter(MetricsServer(&wg, &metrics)),
		WithConfig(config),
		WithDisabledNasshAuthentication(true),
		WithNasshpMods(nasshp.WithSymmetricOptions(token.WithGeneratedSymmetricKey(0))),
		WithPrometheus(reg, reg),
	)
	assert.NoError(t, err)

	RunWithFrontend(t, ep)

	body := ""
	err = protocol.Get(metrics+"/metrics", protocol.Read(protocol.String(&body)))
	assert.NoError(t, err)
	assert.Contains(t, body, `nasshp_pool_gets{module="alpha"} 0`)
	assert.Contains(t, body, `nasshp_pool_gets{module="beta"} 0`)
	assert.NotContains(t, body, "nasshp_pool_gets 0")
}

func TestMetricsModuleServesGathererOnProxyListener(t *testing.T) {
	config := Config{
		Mapping: []Mapping{
			MetricsMapping("metrics.test", "/metrics"),
			NasshMapping("nassh.test"),
		},
	}

	var proxy string
	var wg sync.WaitGroup
	rng := rand.New(rand.NewSource(1))
	reg := prometheus.NewPedanticRegistry()
	ep, err := New(
		rng,
		WithTestFrontend(Server(&wg, &proxy)),
		WithConfig(config),
		WithDisabledNasshAuthentication(true),
		WithNasshpMods(nasshp.WithSymmetricOptions(token.WithGeneratedSymmetricKey(0))),
		WithPrometheus(reg, reg),
	)
	assert.NoError(t, err)

	RunWithFrontend(t, ep)

	body := ""
	err = protocol.Get(proxy+"metrics", protocol.Read(protocol.String(&body)), protocol.WithRequestOptions(krequest.SetHost("metrics.test")))
	assert.NoError(t, err)
	assert.Contains(t, body, `nasshp_pool_gets{module="default"} 0`)

	var herr *protocol.HTTPError
	err = protocol.Get(proxy+"metrics", protocol.Read(protocol.String(&body)), protocol.WithRequestOptions(krequest.SetHost("nassh.test")))
	assert.ErrorAs(t, err, &herr)
	assert.Equal(t, http.StatusNotFound, herr.Resp.StatusCode)
}

func TestMetricsModuleExpandsTrailingSlashRoute(t *testing.T) {
	config := Config{
		Mapping: []Mapping{
			MetricsMapping("metrics.test", "/metrics/"),
			NasshMapping("nassh.test"),
		},
	}

	var proxy string
	var wg sync.WaitGroup
	rng := rand.New(rand.NewSource(1))
	reg := prometheus.NewPedanticRegistry()
	ep, err := New(
		rng,
		WithTestFrontend(Server(&wg, &proxy)),
		WithConfig(config),
		WithDisabledNasshAuthentication(true),
		WithNasshpMods(nasshp.WithSymmetricOptions(token.WithGeneratedSymmetricKey(0))),
		WithPrometheus(reg, reg),
	)
	assert.NoError(t, err)

	RunWithFrontend(t, ep)

	body := ""
	err = protocol.Get(proxy+"metrics/", protocol.Read(protocol.String(&body)), protocol.WithRequestOptions(krequest.SetHost("metrics.test")))
	assert.NoError(t, err)
	assert.Contains(t, body, `nasshp_pool_gets{module="default"} 0`)

	body = ""
	err = protocol.Get(proxy+"metrics/scrape", protocol.Read(protocol.String(&body)), protocol.WithRequestOptions(krequest.SetHost("metrics.test")))
	assert.NoError(t, err)
	assert.Contains(t, body, `nasshp_pool_gets{module="default"} 0`)
}

func TestControlModuleServesUIAndGRPCWeb(t *testing.T) {
	config := Config{
		Mapping: []Mapping{
			ControlMapping("", "/control"),
		},
	}

	started := startControlEndpoint(t, WithConfig(config))
	fe := started.frontend

	resp, _ := GetWithHost(t, fe+"control", "")
	require.NotNil(t, resp)
	assert.Equal(t, http.StatusPermanentRedirect, resp.StatusCode)
	assert.Equal(t, "/control/", resp.Header.Get("Location"))

	resp, body := GetWithHost(t, fe+"control/", "")
	require.NotNil(t, resp)
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Contains(t, body, "enproxy control")

	client := started.control
	activeConfig, err := client.GetActiveConfig(context.Background(), &controlpb.GetActiveConfigRequest{Format: "json"})
	require.NoError(t, err)
	assert.Equal(t, uint64(1), activeConfig.GetAppliedGeneration())
	assert.Empty(t, activeConfig.GetConfigStore())
	assert.Contains(t, activeConfig.GetConfigText(), "\n  \"mapping\":")
	assert.Contains(t, activeConfig.GetJsonConfigText(), "\n  \"mapping\":")
	assert.Contains(t, activeConfig.GetConfigText(), "\n        \"path\": \"/control\"")

	runtimeClient := started.runtime
	runtimeStatus, err := runtimeClient.GetRuntimeDiagnostics(context.Background(), &runtimepb.GetRuntimeDiagnosticsRequest{
		GoroutineGroupLimit: 10,
	})
	require.NoError(t, err)
	runtimeData := runtimeStatus.GetData()
	require.NotNil(t, runtimeData.GetGoRuntime())
	require.NotNil(t, runtimeData.GetProcess())
	assert.Greater(t, runtimeData.GetGoRuntime().GetGoroutines(), int32(0))
	assert.Equal(t, int32(os.Getpid()), runtimeData.GetProcess().GetPid())
	assert.Greater(t, runtimeData.GetProcess().GetThreadCount(), int32(0))
	assert.NotEmpty(t, runtimeData.GetGoroutineGroups())
	assert.NotEmpty(t, runtimeData.GetThreads())
	assert.True(t, runtimeStatus.GetConfig().GetGoroutinesAvailable())
}

func TestControlModuleAppliesDraftConfig(t *testing.T) {
	config := Config{
		Mapping: []Mapping{
			ControlMapping("", "/control"),
		},
	}

	started := startControlEndpoint(t, WithConfig(config))
	ep := started.ep
	client := started.control
	resp, err := client.ApplyConfig(context.Background(), &controlpb.ValidateConfigRequest{
		Format: "yaml",
		ConfigText: `
mapping:
  - name: applied
    from:
      path: /control
    auth: public
    target:
      control: {}
`,
	})
	require.NoError(t, err)
	assert.Equal(t, uint64(2), resp.GetAppliedGeneration())
	assert.Contains(t, resp.GetConfigText(), "name: applied")
	assert.Contains(t, resp.GetJsonConfigText(), "\"name\": \"applied\"")

	_, err = client.ApplyConfig(context.Background(), &controlpb.ValidateConfigRequest{
		Format:     "yaml",
		ConfigText: "mapping: []",
	})
	require.Error(t, err)
	assert.Equal(t, codes.FailedPrecondition, status.Code(err))
	after := ep.GetActiveConfig()
	assert.Equal(t, uint64(2), after.AppliedGeneration)
	assert.Equal(t, "applied", after.Config.Mapping[0].Name)
}

func TestControlModuleSavesDraftConfigToStore(t *testing.T) {
	flags := DefaultFlags()
	setTestHTTPFlags(flags)
	flags.ConfigStore = factory.DefaultAppConfigFlags()
	flags.ConfigStore.Directory.Path = t.TempDir()
	writeDefaultConfigForFlags(t, flags.ConfigStore, Config{
		Mapping: []Mapping{
			ControlMapping("", "/control"),
		},
	})

	started := startControlEndpoint(t, FromFlags(flags))
	client := started.control
	saveResp, err := client.ValidateAndWriteConfig(context.Background(), &controlpb.ValidateConfigRequest{
		Format: "yaml",
		ConfigText: `
mapping:
  - name: saved
    from:
      path: /control
    auth: public
    target:
      control: {}
`,
	})
	require.NoError(t, err)
	assert.True(t, saveResp.GetValid())
	assert.Contains(t, saveResp.GetNormalizedConfigText(), "name: saved")

	activeConfig, err := client.GetActiveConfig(context.Background(), &controlpb.GetActiveConfigRequest{Format: "json"})
	require.NoError(t, err)
	assert.Equal(t, uint64(1), activeConfig.GetAppliedGeneration())
	assert.NotEmpty(t, activeConfig.GetConfigStore())
	assert.Contains(t, activeConfig.GetConfigText(), "\"control\"")

	workspace, store, binding, _, err := OpenConfigBinding(rand.New(rand.NewSource(2)), flags)
	require.NoError(t, err)
	defer workspace.Close()
	defer store.Close()
	stored, _, err := ParseConfigBinding(binding, "")
	require.NoError(t, err)
	require.Len(t, stored.Mapping, 1)
	assert.Equal(t, "saved", stored.Mapping[0].Name)

	reloadResp, err := client.ReadAndApplyConfig(context.Background(), &controlpb.ReadAndApplyConfigRequest{Format: "json"})
	require.NoError(t, err)
	assert.Equal(t, uint64(2), reloadResp.GetAppliedGeneration())
	assert.Contains(t, reloadResp.GetConfigText(), "\"name\": \"saved\"")
}

func TestControlModuleRejectsGobFormat(t *testing.T) {
	ep, err := New(rand.New(rand.NewSource(1)), WithConfig(Config{
		Mapping: []Mapping{
			ControlMapping("", "/control"),
		},
	}))
	require.NoError(t, err)

	client := newControlService(ep)
	_, err = client.GetActiveConfig(context.Background(), &controlpb.GetActiveConfigRequest{Format: "gob"})
	require.Error(t, err)
	assert.Equal(t, codes.InvalidArgument, status.Code(err))

	_, err = client.ValidateConfig(context.Background(), &controlpb.ValidateConfigRequest{
		Format:     "gob",
		ConfigText: "not used",
	})
	require.Error(t, err)
	assert.Equal(t, codes.InvalidArgument, status.Code(err))

	_, err = client.ValidateConfig(context.Background(), &controlpb.ValidateConfigRequest{
		Format:       "yaml",
		OutputFormat: "gob",
		ConfigText: `
mapping:
  - from:
      path: /control
    auth: public
    target:
      control: {}
`,
	})
	require.Error(t, err)
	assert.Equal(t, codes.InvalidArgument, status.Code(err))
}

func TestControlModuleSaveDraftRejectsBadOutputFormatBeforeWritingStore(t *testing.T) {
	flags := DefaultFlags()
	setTestHTTPFlags(flags)
	flags.ConfigStore = factory.DefaultAppConfigFlags()
	flags.ConfigStore.Directory.Path = t.TempDir()
	writeDefaultConfigForFlags(t, flags.ConfigStore, Config{
		Mapping: []Mapping{
			{
				Name:   "initial",
				From:   httpp.HostPath{Path: "/control"},
				Auth:   httpp.MappingPublic,
				Target: Target{Control: &ControlTarget{}},
			},
		},
	})

	ep, err := New(rand.New(rand.NewSource(1)), FromFlags(flags))
	require.NoError(t, err)

	client := newControlService(ep)
	_, err = client.ValidateAndWriteConfig(context.Background(), &controlpb.ValidateConfigRequest{
		Format:       "yaml",
		OutputFormat: "xml",
		ConfigText: `
mapping:
  - name: saved
    from:
      path: /control
    auth: public
    target:
      control: {}
`,
	})
	require.Error(t, err)
	assert.Equal(t, codes.InvalidArgument, status.Code(err))

	workspace, store, binding, _, err := OpenConfigBinding(rand.New(rand.NewSource(2)), flags)
	require.NoError(t, err)
	defer workspace.Close()
	defer store.Close()
	stored, _, err := ParseConfigBinding(binding, "")
	require.NoError(t, err)
	require.Len(t, stored.Mapping, 1)
	assert.Equal(t, "initial", stored.Mapping[0].Name)
}

func TestControlModuleSaveDraftReportsStoreWriteFailureAsRPCError(t *testing.T) {
	ep, err := New(rand.New(rand.NewSource(1)), WithConfig(Config{
		Mapping: []Mapping{
			ControlMapping("", "/control"),
		},
	}))
	require.NoError(t, err)
	ep.mu.Lock()
	ep.configBinding = failingConfigBinding{err: errors.New("disk full")}
	ep.configStoreLabel = "failing store"
	ep.mu.Unlock()

	client := newControlService(ep)
	resp, err := client.ValidateAndWriteConfig(context.Background(), &controlpb.ValidateConfigRequest{
		Format: "yaml",
		ConfigText: `
mapping:
  - name: saved
    from:
      path: /control
    auth: public
    target:
      control: {}
`,
	})
	require.Error(t, err)
	assert.Nil(t, resp)
	assert.Equal(t, codes.Internal, status.Code(err))
	assert.Contains(t, status.Convert(err).Message(), "failed to write configuration")
	assert.Contains(t, status.Convert(err).Message(), "disk full")
}

func TestControlModuleSaveDraftRequiresConfigStore(t *testing.T) {
	config := Config{
		Mapping: []Mapping{
			ControlMapping("", "/control"),
		},
	}

	started := startControlEndpoint(t, WithConfig(config))
	client := started.control
	_, err := client.ValidateAndWriteConfig(context.Background(), &controlpb.ValidateConfigRequest{
		Format: "yaml",
		ConfigText: `
mapping:
  - from:
      path: /control
    auth: public
    target:
      control: {}
`,
	})
	require.Error(t, err)
	assert.Equal(t, codes.FailedPrecondition, status.Code(err))
}

func TestControlModuleCanMountGRPCWebWithoutUI(t *testing.T) {
	web := false
	config := Config{
		Mapping: []Mapping{
			{
				From: httpp.HostPath{Path: "/control"},
				Auth: httpp.MappingPublic,
				Target: Target{Control: &ControlTarget{
					WebUI: &web,
				}},
			},
		},
	}

	started := startControlEndpoint(t, WithConfig(config))
	fe := started.frontend

	resp, _ := GetWithHost(t, fe+"control/", "")
	require.NotNil(t, resp)
	assert.Equal(t, http.StatusNotFound, resp.StatusCode)

	client := started.control
	_, err := client.GetActiveConfig(context.Background(), &controlpb.GetActiveConfigRequest{})
	require.NoError(t, err)
}

func TestControlModuleRequiresAuthenticationByDefault(t *testing.T) {
	config := Config{
		Mapping: []Mapping{
			{
				From:   httpp.HostPath{Path: "/control"},
				Target: Target{Control: &ControlTarget{}},
			},
		},
	}

	_, err := New(rand.New(rand.NewSource(1)), WithConfig(config))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "control target requires authentication")
}

func TestRejectedControlReloadDoesNotUpdateActiveSnapshot(t *testing.T) {
	initial := Config{
		Mapping: []Mapping{
			ControlMapping("", "/control"),
		},
	}
	updated := Config{
		Mapping: []Mapping{
			ControlMapping("", "/control"),
			ControlMapping("", "/control"),
		},
	}

	ep, err := New(rand.New(rand.NewSource(1)), WithConfig(initial))
	require.NoError(t, err)
	before := ep.GetActiveConfig()
	require.Equal(t, uint64(1), before.AppliedGeneration)

	err = ep.ApplyConfigStruct(updated)
	require.Error(t, err)
	after := ep.GetActiveConfig()
	assert.Equal(t, before.AppliedGeneration, after.AppliedGeneration)
	assert.Equal(t, before.Config.Mapping[0].From.Path, after.Config.Mapping[0].From.Path)
}

func TestMetricsModuleRequiresAuthenticationByDefault(t *testing.T) {
	config := Config{
		Mapping: []Mapping{
			{
				From: httpp.HostPath{
					Host: "metrics.test",
					Path: "/metrics",
				},
				Target: Target{Metrics: &MetricsTarget{}},
			},
		},
	}

	rng := rand.New(rand.NewSource(1))
	reg := prometheus.NewPedanticRegistry()
	_, err := New(
		rng,
		WithConfig(config),
		WithPrometheus(reg, reg),
	)
	assert.ErrorContains(t, err, "metrics target requires authentication")
}

func TestMetricsModuleUsesHTTPAuthWhenConfigured(t *testing.T) {
	cookie := &oauth.CredentialsCookie{
		Identity: oauth.Identity{
			Id:           "id",
			Username:     "username",
			Organization: "organization",
		},
	}
	config := Config{
		Mapping: []Mapping{
			{
				From: httpp.HostPath{
					Host: "metrics.test",
					Path: "/metrics",
				},
				Target: Target{Metrics: &MetricsTarget{}},
			},
		},
	}

	var proxy string
	var wg sync.WaitGroup
	rng := rand.New(rand.NewSource(1))
	reg := prometheus.NewPedanticRegistry()
	ep, err := New(
		rng,
		WithTestFrontend(Server(&wg, &proxy)),
		WithConfig(config),
		WithAuthenticator(Allow(cookie)),
		WithPrometheus(reg, reg),
	)
	assert.NoError(t, err)

	RunWithFrontend(t, ep)

	body := ""
	err = protocol.Get(proxy+"metrics", protocol.Read(protocol.String(&body)), protocol.WithRequestOptions(krequest.SetHost("metrics.test")))
	assert.NoError(t, err)
}

func TestDisabledNasshAuthenticationPreservesHTTPAuthentication(t *testing.T) {
	cookie := &oauth.CredentialsCookie{
		Identity: oauth.Identity{
			Id:           "id",
			Username:     "username",
			Organization: "organization",
		},
	}
	config := Config{
		Mapping: []Mapping{
			NasshMapping("nassh.test"),
			{
				From: httpp.HostPath{
					Host: "metrics.test",
					Path: "/metrics",
				},
				Target: Target{Metrics: &MetricsTarget{}},
			},
		},
	}

	var proxy string
	var wg sync.WaitGroup
	rng := rand.New(rand.NewSource(1))
	reg := prometheus.NewPedanticRegistry()
	ep, err := New(
		rng,
		WithTestFrontend(Server(&wg, &proxy)),
		WithConfig(config),
		WithAuthenticator(Allow(cookie)),
		WithDisabledNasshAuthentication(true),
		WithNasshpMods(nasshp.WithSymmetricOptions(token.WithGeneratedSymmetricKey(0))),
		WithPrometheus(reg, reg),
	)
	if !assert.NoError(t, err) {
		return
	}
	defer ep.Close()

	RunWithFrontend(t, ep)

	body := ""
	err = protocol.Get(proxy+"metrics", protocol.Read(protocol.String(&body)), protocol.WithRequestOptions(krequest.SetHost("metrics.test")))
	assert.NoError(t, err)
}

func TestRejectedMetricsModuleKeepsPrivatePrometheusRegistry(t *testing.T) {
	backend, err := ktest.Start(http.HandlerFunc(ktest.StringHandler("ok")))
	assert.NoError(t, err)

	initial := PublicConfig("proxy.test", "/", backend)
	updated := Config{
		Mapping: []Mapping{
			MetricsMapping("metrics.test", "/metrics"),
			{
				From: httpp.HostPath{
					Host: "proxy.test",
					Path: "/",
				},
				Target: Target{Proxy: &ProxyTarget{}},
			},
		},
	}

	rng := rand.New(rand.NewSource(1))
	ep, err := New(rng, WithConfig(initial))
	assert.NoError(t, err)
	gatherer := ep.gatherer
	register := ep.register
	metricsRegister := ep.moduleMetrics.register
	assert.NotNil(t, gatherer)
	assert.NotNil(t, register)
	assert.NotNil(t, metricsRegister)

	err = ep.ApplyConfigStruct(updated)
	assert.ErrorContains(t, err, "proxy target is missing a backend address")
	assert.True(t, samePrometheusValue(gatherer, ep.gatherer))
	assert.True(t, samePrometheusValue(register, ep.register))
	assert.True(t, samePrometheusValue(metricsRegister, ep.moduleMetrics.register))

	err = ep.ApplyConfigStruct(initial)
	assert.NoError(t, err)
	assert.True(t, samePrometheusValue(gatherer, ep.gatherer))
	assert.True(t, samePrometheusValue(register, ep.register))
	assert.True(t, samePrometheusValue(metricsRegister, ep.moduleMetrics.register))
}

func TestRemovedMetricsModuleKeepsPrivatePrometheusRegistry(t *testing.T) {
	initial := Config{
		Mapping: []Mapping{
			MetricsMapping("metrics.test", "/metrics"),
			NasshMapping("nassh.test"),
		},
	}
	updated := Config{
		Mapping: []Mapping{
			NasshMapping("nassh.test"),
		},
	}

	rng := rand.New(rand.NewSource(1))
	ep, err := New(
		rng,
		WithConfig(initial),
		WithDisabledNasshAuthentication(true),
		WithNasshpMods(nasshp.WithSymmetricOptions(token.WithGeneratedSymmetricKey(0))),
	)
	assert.NoError(t, err)
	defer ep.Close()
	gatherer := ep.gatherer
	register := ep.register
	metricsRegister := ep.moduleMetrics.register
	assert.NotNil(t, gatherer)
	assert.NotNil(t, register)
	assert.NotNil(t, metricsRegister)

	err = ep.ApplyConfigStruct(updated)
	assert.NoError(t, err)
	assert.True(t, samePrometheusValue(gatherer, ep.gatherer))
	assert.True(t, samePrometheusValue(register, ep.register))
	assert.True(t, samePrometheusValue(metricsRegister, ep.moduleMetrics.register))

	next, err := New(
		rand.New(rand.NewSource(2)),
		WithConfig(initial),
		WithDisabledNasshAuthentication(true),
		WithNasshpMods(nasshp.WithSymmetricOptions(token.WithGeneratedSymmetricKey(0))),
	)
	assert.NoError(t, err)
	defer next.Close()
	assert.False(t, samePrometheusValue(register, next.register))
	assert.False(t, samePrometheusValue(gatherer, next.gatherer))
}

func TestRejectedNasshReloadDoesNotSwapMetrics(t *testing.T) {
	initial := Config{
		NasshModules: map[string]NasshModule{
			"default": {RelayHost: "nassh.test"},
		},
		Mapping: []Mapping{
			{
				From: httpp.HostPath{
					Host: "nassh.test",
					Path: "/",
				},
				Target: Target{Nassh: &NasshTarget{}},
			},
		},
	}
	updated := Config{
		NasshModules: map[string]NasshModule{
			"default": {RelayHost: "other.test"},
		},
		Mapping: []Mapping{
			{
				From: httpp.HostPath{
					Host: "other.test",
					Path: "/",
				},
				Target: Target{Nassh: &NasshTarget{}},
			},
			{
				From: httpp.HostPath{
					Host: "other.test",
					Path: "/",
				},
				Target: Target{Nassh: &NasshTarget{}},
			},
		},
	}

	var proxy string
	var metrics string
	var wg sync.WaitGroup
	rng := rand.New(rand.NewSource(1))
	reg := prometheus.NewPedanticRegistry()
	ep, err := New(
		rng,
		WithTestFrontend(Server(&wg, &proxy)),
		WithMetricsStarter(MetricsServer(&wg, &metrics)),
		WithConfig(initial),
		WithDisabledNasshAuthentication(true),
		WithNasshpMods(nasshp.WithSymmetricOptions(token.WithGeneratedSymmetricKey(0))),
		WithPrometheus(reg, reg),
	)
	assert.NoError(t, err)
	nasshBefore, ok := ep.modules["nassh:default"].(*nasshRuntimeModule)
	assert.True(t, ok)
	RunWithFrontend(t, ep)

	resp, _ := GetWithHost(t, proxy+"cookie", "nassh.test")
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode)

	body := ""
	err = protocol.Get(metrics+"/metrics", protocol.Read(protocol.String(&body)))
	assert.NoError(t, err)
	assert.Contains(t, body, `nasshp_url_errors{error="invalid parameters",module="default",type="bad client",url="/cookie"} 1`)

	err = ep.ApplyConfigStruct(updated)
	assert.Regexp(t, "duplicate route", err)
	nasshAfter, ok := ep.modules["nassh:default"].(*nasshRuntimeModule)
	assert.True(t, ok)
	assert.Same(t, nasshBefore, nasshAfter)

	body = ""
	err = protocol.Get(metrics+"/metrics", protocol.Read(protocol.String(&body)))
	assert.NoError(t, err)
	assert.Contains(t, body, `nasshp_url_errors{error="invalid parameters",module="default",type="bad client",url="/cookie"} 1`)
}

func TestRemovedNasshModuleUnregistersMetrics(t *testing.T) {
	backend, err := ktest.Start(http.HandlerFunc(ktest.StringHandler("ok")))
	assert.NoError(t, err)

	proxyMapping := ProxyMapping(httpp.Mapping{
		From: httpp.HostPath{
			Host: "proxy.test",
			Path: "/",
		},
		Auth: httpp.MappingPublic,
		To:   backend,
	})

	initial := Config{
		NasshModules: map[string]NasshModule{
			"old": {RelayHost: "nassh.test"},
		},
		Mapping: []Mapping{
			{
				Module: "old",
				From: httpp.HostPath{
					Host: "nassh.test",
					Path: "/",
				},
				Target: Target{Nassh: &NasshTarget{}},
			},
			proxyMapping,
		},
	}
	updated := Config{
		Domains: []string{"nassh.test"},
		Mapping: []Mapping{proxyMapping},
	}

	var proxy string
	var metrics string
	var wg sync.WaitGroup
	rng := rand.New(rand.NewSource(1))
	reg := prometheus.NewPedanticRegistry()
	ep, err := New(
		rng,
		WithTestFrontend(Server(&wg, &proxy)),
		WithMetricsStarter(MetricsServer(&wg, &metrics)),
		WithConfig(initial),
		WithDisabledNasshAuthentication(true),
		WithNasshpMods(nasshp.WithSymmetricOptions(token.WithGeneratedSymmetricKey(0))),
		WithPrometheus(reg, reg),
	)
	assert.NoError(t, err)

	RunWithFrontend(t, ep)

	body := ""
	err = protocol.Get(metrics+"/metrics", protocol.Read(protocol.String(&body)))
	assert.NoError(t, err)
	assert.Contains(t, body, `nasshp_pool_gets{module="old"} 0`)

	err = ep.ApplyConfigStruct(updated)
	assert.NoError(t, err)

	body = ""
	err = protocol.Get(metrics+"/metrics", protocol.Read(protocol.String(&body)))
	assert.NoError(t, err)
	assert.NotContains(t, body, `module="old"`)
	assert.NotContains(t, body, "nasshp_pool_gets")
}

func TestBandwidth(t *testing.T) {
	config := Config{
		Mapping: []Mapping{
			NasshMapping(""),
		},
		Policies: map[string]authorization.PolicyConfig{
			"default": {Rules: []string{"+user:username"}},
		},
	}

	cookie := &oauth.CredentialsCookie{
		Identity: oauth.Identity{
			Id:           "id",
			Username:     "username",
			Organization: "organization",
		},
	}

	var fe string
	rng := rand.New(rand.NewSource(1))

	ep, err := New(rng, WithTestFrontend(Server(&sync.WaitGroup{}, &fe)), WithConfig(config),
		WithLogging(logger.DefaultLogger{Printer: log.Printf}), WithAuthenticator(Allow(cookie)),
		WithNasshpMods(nasshp.WithSymmetricOptions(token.WithGeneratedSymmetricKey(0))))
	assert.NoError(t, err)
	assert.NotNil(t, ep)

	RunWithFrontend(t, ep)

	// Start an echo server to use as a tunnel backend.
	e, err := echo.New("127.0.0.1:0")
	assert.NoError(t, err)
	assert.NotNil(t, e)

	echoaddress, err := e.Address()
	assert.NoError(t, err)

	defer e.Close()
	go e.Run()

	proxy, err := url.Parse(fe)
	assert.NoError(t, err)

	// Try a tunnel connection.
	pool := nasshp.NewBufferPool(8192)
	tlog := logger.NewAccumulator()
	tunnel, err := ptunnel.NewTunnel(pool, ptunnel.WithLogger(tlog))
	assert.NoError(t, err)
	assert.NotNil(t, tunnel)

	defer tunnel.Close()
	go tunnel.KeepConnected(proxy, echoaddress.IP.String(), uint16(echoaddress.Port))

	send, write := io.Pipe()
	go func() {
		tunnel.Send(send)
		tunnel.Close()
		send.Close()
	}()

	read, receive := io.Pipe()
	go func() {
		tunnel.Receive(receive)
		tunnel.Close()
		receive.Close()
	}()

	var wg sync.WaitGroup
	wg.Add(2)

	const kTotalBytes = 1000 * 1048576
	quote := "You never change things by fighting the existing reality. To change something, build a new model that makes the existing model obsolete.\n"

	start := time.Now()

	var total_write uint64
	go func() {
		defer wg.Done()

		for count := 0; atomic.LoadUint64(&total_write) < kTotalBytes; count++ {
			l, err := write.Write([]byte(fmt.Sprintf("%09d %s", count, quote)))
			assert.NoError(t, err)
			assert.Equal(t, len(quote)+10, l)
			atomic.AddUint64(&total_write, uint64(l))
		}
		write.Close()
	}()

	var total_read uint64
	go func() {
		defer wg.Done()

		reader := bufio.NewReader(read)
		for count := 0; atomic.LoadUint64(&total_read) < kTotalBytes; count++ {
			rback, err := reader.ReadString('\n')
			if err == io.EOF {
				break
			}
			assert.NoError(t, err)
			assert.Equal(t, fmt.Sprintf("%09d %s", count, quote), rback, "incorrect at offset %d - count %d", atomic.LoadUint64(&total_read), count)
			atomic.AddUint64(&total_read, uint64(len(rback)))
		}
		read.Close()
	}()

	go func() {
		for {
			time.Sleep(1 * time.Second)
			log.Printf("Progress: read %d - write %d", atomic.LoadUint64(&total_read), atomic.LoadUint64(&total_write))
		}
	}()
	wg.Wait()

	done := time.Now()
	logs := tlog.Retrieve()
	assert.True(t, len(logs) <= 0, "more than one log entry: %v", logs)

	delta := done.Sub(start)
	rate := (kTotalBytes / delta.Seconds()) / 1024
	assert.True(t, rate >= 10, "total run time: %s - rate %f KBps", delta, rate)
	log.Printf("total run time: %s - rate %f KBps", delta, rate)
}
