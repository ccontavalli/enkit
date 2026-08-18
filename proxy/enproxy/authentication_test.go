package enproxy

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ccontavalli/enkit/lib/config/marshal"
	"github.com/ccontavalli/enkit/lib/kflags"
	"github.com/ccontavalli/enkit/lib/oauth"
	"github.com/ccontavalli/enkit/lib/oauth/authorization"
	"github.com/ccontavalli/enkit/lib/token"
	authbackend "github.com/ccontavalli/enkit/lib/uiblocks/auth/backend"
	authpb "github.com/ccontavalli/enkit/lib/uiblocks/auth/proto"
	"github.com/ccontavalli/enkit/proxy/httpp"
	"github.com/ccontavalli/enkit/proxy/nasshp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEnproxyFlagsExposeHostedAuthentication(t *testing.T) {
	flags := DefaultFlags()
	set := flag.NewFlagSet("enproxy-auth", flag.ContinueOnError)
	flags.Register(&kflags.GoFlagSet{FlagSet: set}, "")

	require.NoError(t, set.Parse([]string{
		"--auth-method=email",
		"--auth-method=github",
		"--auth-email-resend-cooldown=45s",
		"--auth-authorized=+domain:example.test",
	}))
	assert.Equal(t, []string{"email", "github"}, flags.Auth.Methods)
	assert.Equal(t, 45*time.Second, flags.Auth.EmailResendCooldown)
	assert.Equal(t, []string{"+domain:example.test"}, flags.Authorization.Rules)
}

func TestRuntimeFlagsValidateIssuerPolicySelection(t *testing.T) {
	flags := DefaultFlags()
	flags.Auth.Methods = []string{authbackend.AuthMethodRedirect}
	flags.AuthPolicy = "staff"
	flags.Authorization.Rules = []string{"+group:staff"}
	_, err := RuntimeModifiersFromFlags(flags)
	assert.ErrorContains(t, err, "cannot be combined")

	flags.AuthPolicy = ""
	flags.Authorization.Rules = []string{"+email:"}
	_, err = RuntimeModifiersFromFlags(flags)
	assert.ErrorContains(t, err, "invalid --auth-authorized")

}

func TestAuthenticationConfigRoundTripsSupportedFormats(t *testing.T) {
	external := oauth.DefaultRedirectorFlags()
	external.AuthURL = "https://identity.example.test/login"
	external.BaseCookie = "Identity"
	hosted := authbackend.DefaultFlags()
	hosted.AllowRelativeTargets = false
	hosted.CookieSecure = false
	hosted.Methods = []string{
		authbackend.AuthMethodGoogle,
		authbackend.AuthMethodGitHub,
		authbackend.AuthMethodRedirect,
	}
	hosted.PublicURL = "https://app.example.test/login/"
	hosted.Google.OauthSecretID = "google-client"
	hosted.Google.OauthSecretKey = "google-secret"
	hosted.Google.BaseCookie = "HostedGoogle"
	hosted.Google.SymmetricKey = []byte("google-symmetric")
	hosted.Google.TokenVerifyingKey = []byte("google-verifying")
	hosted.Google.TokenSigningKey = []byte("google-signing")
	hosted.Google.GroupsKeep = "google-(.*)"
	hosted.Google.GroupsRename = "$1"
	hosted.Google.Google.FetchMethod = "api"
	hosted.Google.Google.GroupsPolicy = "enforced"
	hosted.GitHub.OauthSecretID = "github-client"
	hosted.GitHub.OauthSecretKey = "github-secret"
	hosted.GitHub.BaseCookie = "HostedGitHub"
	hosted.GitHub.SymmetricKey = []byte("github-symmetric")
	hosted.GitHub.TokenVerifyingKey = []byte("github-verifying")
	hosted.GitHub.TokenSigningKey = []byte("github-signing")
	hosted.GitHub.GroupsKeep = "github-(.*)"
	hosted.GitHub.GroupsRename = "$1"
	hosted.Redirect = &oauth.RedirectorFlags{
		ExtractorFlags: oauth.ExtractorFlags{BaseCookie: "Hosted"},
		AuthURL:        "https://identity.example.test/login",
	}
	config := Config{AuthenticationModules: map[string]AuthenticationModule{
		"identity": {External: external, Policy: "staff"},
		"hosted":   {Hosted: hosted, Authorized: []string{"+domain:example.test"}},
	}, Policies: map[string]authorization.PolicyConfig{
		"staff": {Rules: []string{"+group:staff"}},
	}}

	for _, format := range []string{"json", "yaml", "toml"} {
		t.Run(format, func(t *testing.T) {
			codec := marshal.ByFormat(format)
			require.NotNil(t, codec)
			data, err := codec.Marshal(config)
			require.NoError(t, err)

			var decoded Config
			require.NoError(t, codec.Unmarshal(data, &decoded))
			module := decoded.AuthenticationModules["identity"]
			require.NotNil(t, module.External)
			assert.Equal(t, external.AuthURL, module.External.AuthURL)
			assert.Equal(t, external.BaseCookie, module.External.BaseCookie)
			assert.Equal(t, "staff", module.Policy)

			hostedModule := decoded.AuthenticationModules["hosted"]
			require.NotNil(t, hostedModule.Hosted)
			assert.Equal(t, hosted.Methods, hostedModule.Hosted.Methods)
			assert.Equal(t, hosted.PublicURL, hostedModule.Hosted.PublicURL)
			assert.False(t, hostedModule.Hosted.AllowRelativeTargets)
			assert.False(t, hostedModule.Hosted.CookieSecure)
			assert.Equal(t, []string{"+domain:example.test"}, hostedModule.Authorized)
			assert.Equal(t, []string{"+group:staff"}, decoded.Policies["staff"].Rules)
			require.NotNil(t, hostedModule.Hosted.Redirect)
			assert.Equal(t, hosted.Redirect.AuthURL, hostedModule.Hosted.Redirect.AuthURL)
			assert.Equal(
				t,
				hosted.Redirect.BaseCookie,
				hostedModule.Hosted.Redirect.BaseCookie,
			)
			assert.Equal(
				t,
				oauth.DefaultExtractorFlags().LoginTime,
				hostedModule.Hosted.Redirect.LoginTime,
			)
			assert.Equal(
				t,
				oauth.DefaultExtractorFlags().MaxLoginTime,
				hostedModule.Hosted.Redirect.MaxLoginTime,
			)
			require.NotNil(t, hostedModule.Hosted.Google)
			assert.Equal(t, hosted.Google.Provider, hostedModule.Hosted.Google.Provider)
			assert.Equal(t, hosted.Google.OauthSecretID, hostedModule.Hosted.Google.OauthSecretID)
			assert.Equal(t, hosted.Google.OauthSecretKey, hostedModule.Hosted.Google.OauthSecretKey)
			assert.Equal(t, hosted.Google.BaseCookie, hostedModule.Hosted.Google.BaseCookie)
			assert.Equal(t, hosted.Google.SymmetricKey, hostedModule.Hosted.Google.SymmetricKey)
			assert.Equal(t, hosted.Google.TokenVerifyingKey, hostedModule.Hosted.Google.TokenVerifyingKey)
			assert.Equal(t, hosted.Google.TokenSigningKey, hostedModule.Hosted.Google.TokenSigningKey)
			assert.Equal(t, hosted.Google.GroupsKeep, hostedModule.Hosted.Google.GroupsKeep)
			assert.Equal(t, hosted.Google.GroupsRename, hostedModule.Hosted.Google.GroupsRename)
			require.NotNil(t, hostedModule.Hosted.Google.Google)
			assert.Equal(t, hosted.Google.Google.FetchMethod, hostedModule.Hosted.Google.Google.FetchMethod)
			assert.Equal(t, hosted.Google.Google.GroupsPolicy, hostedModule.Hosted.Google.Google.GroupsPolicy)
			require.NotNil(t, hostedModule.Hosted.GitHub)
			assert.Equal(t, hosted.GitHub.Provider, hostedModule.Hosted.GitHub.Provider)
			assert.Equal(t, hosted.GitHub.OauthSecretID, hostedModule.Hosted.GitHub.OauthSecretID)
			assert.Equal(t, hosted.GitHub.OauthSecretKey, hostedModule.Hosted.GitHub.OauthSecretKey)
			assert.Equal(t, hosted.GitHub.BaseCookie, hostedModule.Hosted.GitHub.BaseCookie)
			assert.Equal(t, hosted.GitHub.SymmetricKey, hostedModule.Hosted.GitHub.SymmetricKey)
			assert.Equal(t, hosted.GitHub.TokenVerifyingKey, hostedModule.Hosted.GitHub.TokenVerifyingKey)
			assert.Equal(t, hosted.GitHub.TokenSigningKey, hostedModule.Hosted.GitHub.TokenSigningKey)
			assert.Equal(t, hosted.GitHub.GroupsKeep, hostedModule.Hosted.GitHub.GroupsKeep)
			assert.Equal(t, hosted.GitHub.GroupsRename, hostedModule.Hosted.GitHub.GroupsRename)
			assert.Equal(
				t,
				authbackend.DefaultResendCooldown,
				hostedModule.Hosted.EmailResendCooldown,
			)
		})
	}
}

func TestConfigNormalizerAppliesExternalAuthenticationDefaults(t *testing.T) {
	config := Config{AuthenticationModules: map[string]AuthenticationModule{
		"identity": {
			External: &oauth.RedirectorFlags{
				ExtractorFlags: oauth.ExtractorFlags{BaseCookie: "External"},
				AuthURL:        "https://identity.example.test/login",
			},
		},
	}}
	normalizer, err := NewConfigNormalizer("", false, false)
	require.NoError(t, err)

	normalized, _, err := normalizer.NormalizeConfig(config)
	require.NoError(t, err)
	external := normalized.AuthenticationModules["identity"].External
	require.NotNil(t, external)
	assert.Equal(t, oauth.DefaultExtractorFlags().LoginTime, external.LoginTime)
	assert.Equal(t, oauth.DefaultExtractorFlags().MaxLoginTime, external.MaxLoginTime)
	assert.Zero(t, config.AuthenticationModules["identity"].External.LoginTime)
	assert.Zero(t, config.AuthenticationModules["identity"].External.MaxLoginTime)
}

func TestAuthenticationModulePoliciesUseSharedRules(t *testing.T) {
	policies, err := compilePolicies(Config{Policies: map[string]authorization.PolicyConfig{
		"staff": {Rules: []string{"+group:staff"}},
	}}, defaultRouteAuthorizationModifiers())
	require.NoError(t, err)

	named, err := authenticationModuleAuthorizer(AuthenticationModule{Policy: "staff"}, policies, nil)
	require.NoError(t, err)
	assert.NoError(t, named.Authorize(context.Background(), oauth.Identity{Groups: []string{"staff"}}))
	assert.Error(t, named.Authorize(context.Background(), oauth.Identity{Groups: []string{"guest"}}))

	inline, err := authenticationModuleAuthorizer(AuthenticationModule{
		Authorized: []string{"+domain:example.test"},
	}, policies, nil)
	require.NoError(t, err)
	assert.NoError(t, inline.Authorize(context.Background(), oauth.Identity{Organization: "EXAMPLE.TEST"}))
	assert.Error(t, inline.Authorize(context.Background(), oauth.Identity{Organization: "other.test"}))
}

func TestAuthenticationModulePolicyRejectsExtractedSessions(t *testing.T) {
	policy, err := authorization.Compile(authorization.WithConfig(authorization.PolicyConfig{Rules: []string{"+group:staff"}}))
	require.NoError(t, err)
	authenticate := authenticateWithAuthorizer(
		func(http.ResponseWriter, *http.Request, *url.URL) (*oauth.CredentialsCookie, error) {
			return &oauth.CredentialsCookie{Identity: oauth.Identity{Groups: []string{"guest"}}}, nil
		},
		policy,
	)
	creds, err := authenticate(
		httptest.NewRecorder(),
		httptest.NewRequest(http.MethodGet, "https://app.example.test/", nil),
		nil,
	)
	assert.Nil(t, creds)
	assert.Error(t, err)
}

func TestAuthenticationModulesRejectOverlappingCredentialCookies(t *testing.T) {
	config := Config{AuthenticationModules: map[string]AuthenticationModule{
		"first":  hostedRedirectAuthenticationModule(t, "https://app.example.test/first/", ""),
		"second": hostedRedirectAuthenticationModule(t, "https://app.example.test/second/", ""),
	}}

	_, _, err := reconcileAuthentications(config, nil, nil, nil, nil, nil, nil, nil, false)
	require.Error(t, err)
	assert.ErrorContains(t, err, `"RedirectCreds"`)
	assert.ErrorContains(t, err, `"first"`)
	assert.ErrorContains(t, err, `"second"`)

	config.AuthenticationModules["second"] = hostedRedirectAuthenticationModule(
		t,
		"https://other.example.test/second/",
		"",
	)
	instances, _, err := reconcileAuthentications(config, nil, nil, nil, nil, nil, nil, nil, false)
	require.NoError(t, err)
	assert.Len(t, instances, 2)

	config.AuthenticationModules["second"] = hostedRedirectAuthenticationModule(
		t,
		"https://app.example.test/second/",
		"Second",
	)
	instances, _, err = reconcileAuthentications(config, nil, nil, nil, nil, nil, nil, nil, false)
	require.NoError(t, err)
	assert.Len(t, instances, 2)
}

func TestAuthenticationPolicyReloadReusesCredentialIssuer(t *testing.T) {
	module := hostedRedirectAuthenticationModule(t, "https://app.example.test/login/", "")
	module.Authorized = []string{"+group:staff"}
	config := Config{AuthenticationModules: map[string]AuthenticationModule{"login": module}}
	instances, _, err := reconcileAuthentications(config, map[string]*authorization.Policy{}, nil, nil, nil, nil, nil, nil, false)
	require.NoError(t, err)
	before := instances["login"]
	require.NotNil(t, before)
	assert.NoError(t, before.authorizer.Authorize(context.Background(), oauth.Identity{Groups: []string{"staff"}}))

	module.Authorized = []string{"+group:guests"}
	config.AuthenticationModules["login"] = module
	instances, replacements, err := reconcileAuthentications(config, map[string]*authorization.Policy{}, nil, nil, nil, nil, nil, instances, false)
	require.NoError(t, err)
	after := instances["login"]
	assert.Same(t, before, after)
	assert.Len(t, replacements, 1)
	assert.NoError(t, after.authorizer.Authorize(context.Background(), oauth.Identity{Groups: []string{"staff"}}))
	assert.Error(t, after.authorizer.Authorize(context.Background(), oauth.Identity{Groups: []string{"guests"}}))
	for _, replacement := range replacements {
		replacement.commit()
	}
	assert.Error(t, after.authorizer.Authorize(context.Background(), oauth.Identity{Groups: []string{"staff"}}))
	assert.NoError(t, after.authorizer.Authorize(context.Background(), oauth.Identity{Groups: []string{"guests"}}))
}

func TestRejectedConfigDoesNotReplaceLiveAuthenticationPolicy(t *testing.T) {
	module := hostedRedirectAuthenticationModule(t, "https://app.example.test/login/", "")
	module.Authorized = []string{"+group:staff"}
	config := Config{
		AuthenticationModules: map[string]AuthenticationModule{"login": module},
		Listeners:             []Listener{{Name: "http", Bind: "127.0.0.1:0"}},
		Mapping: []Mapping{
			{
				Module: "login",
				From:   httpp.HostPath{Host: "app.example.test", Path: "/login/"},
				Auth:   httpp.MappingPublic,
				Target: Target{Authentication: &AuthenticationTarget{}},
			},
			{
				From:   httpp.HostPath{Host: "app.example.test", Path: "/app/"},
				Auth:   httpp.MappingAuth("login"),
				Target: Target{Proxy: &ProxyTarget{To: "http://backend.example.test"}},
			},
		},
	}
	ep, err := New(rand.New(rand.NewSource(1)), WithConfig(config))
	require.NoError(t, err)
	defer ep.Close()

	live := ep.authentications["login"]
	require.NotNil(t, live)
	assert.NoError(t, live.authorizer.Authorize(context.Background(), oauth.Identity{Groups: []string{"staff"}}))

	module.Authorized = []string{"+group:guests"}
	rejected := config
	rejected.AuthenticationModules = map[string]AuthenticationModule{"login": module}
	rejected.Mapping = append(append([]Mapping(nil), config.Mapping...), config.Mapping[1])
	require.Error(t, ep.ApplyConfigStruct(rejected))

	assert.Same(t, live, ep.authentications["login"])
	assert.NoError(t, live.authorizer.Authorize(context.Background(), oauth.Identity{Groups: []string{"staff"}}))
	assert.Error(t, live.authorizer.Authorize(context.Background(), oauth.Identity{Groups: []string{"guests"}}))
}

func TestHostedAuthenticationMountedCanonicalizesHTTPAuthority(t *testing.T) {
	tests := []struct {
		name      string
		publicURL string
		mapping   string
		want      bool
	}{
		{name: "trailing DNS dot", publicURL: "https://app.test./login", mapping: "app.test", want: true},
		{name: "public default HTTPS port", publicURL: "https://app.test:443/login", mapping: "app.test", want: true},
		{name: "mapping default HTTPS port is not a runtime match", publicURL: "https://app.test/login", mapping: "app.test:443", want: false},
		{name: "mapping default HTTP port is not a runtime match", publicURL: "http://app.test/login", mapping: "app.test:80", want: false},
		{name: "matching non-default port", publicURL: "https://app.test:8443/login", mapping: "app.test:8443", want: true},
		{name: "different non-default port", publicURL: "https://app.test:8443/login", mapping: "app.test", want: false},
		{name: "different host", publicURL: "https://app.test/login", mapping: "other.test", want: false},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			publicURL, err := url.Parse(test.publicURL)
			require.NoError(t, err)
			config := Config{
				Listeners: []Listener{{Name: "https", Muxes: []string{defaultMuxName}}},
				Mapping: []Mapping{{
					Module: "identity",
					From:   httpp.HostPath{Host: test.mapping, Path: "/login"},
					Target: Target{Authentication: &AuthenticationTarget{}},
				}},
			}
			assert.Equal(t, test.want, hostedAuthenticationMounted(config, "identity", publicURL))
		})
	}
}

func TestHostedAuthenticationCanonicalizesSameApplicationTargetOnlyWhenRelativeTargetsAreAllowed(t *testing.T) {
	publicURL, err := url.Parse("https://app.test.:443/login/")
	require.NoError(t, err)
	target, err := url.Parse("https://app.test/dashboard")
	require.NoError(t, err)

	for _, test := range []struct {
		name          string
		allowRelative bool
		wantTarget    string
	}{
		{name: "allowed", allowRelative: true, wantTarget: "/dashboard"},
		{name: "disabled", allowRelative: false, wantTarget: "https://app.test/dashboard"},
	} {
		t.Run(test.name, func(t *testing.T) {
			response := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodGet, "https://app.test/protected", nil)
			credentials, authErr := authenticateWithExtractors(
				nil,
				publicURL,
				test.allowRelative,
				nil,
			)(response, request, target)
			require.NoError(t, authErr)
			assert.Nil(t, credentials)

			location, parseErr := url.Parse(response.Header().Get("Location"))
			require.NoError(t, parseErr)
			assert.Equal(t, test.wantTarget, location.Query().Get("target"))
		})
	}
}

func TestHostedAuthenticationMountedRequiresListenerReachableMux(t *testing.T) {
	publicURL, err := url.Parse("https://app.test/login/")
	require.NoError(t, err)
	config := Config{
		Listeners: []Listener{{Name: "https", Muxes: []string{"application"}}},
		Muxes: map[string]Mux{
			"application": {Mapping: []Mapping{{
				From:   httpp.HostPath{Host: "app.test", Path: "/app/"},
				Target: Target{Proxy: &ProxyTarget{To: "http://backend.test"}},
			}}},
			"login": {Mapping: []Mapping{{
				Module: "identity",
				From:   httpp.HostPath{Host: "app.test", Path: "/login/"},
				Auth:   httpp.MappingPublic,
				Target: Target{Authentication: &AuthenticationTarget{}},
			}}},
		},
	}

	assert.False(t, hostedAuthenticationMounted(config, "identity", publicURL))
	config.Listeners[0].Muxes = append(config.Listeners[0].Muxes, "login")
	assert.True(t, hostedAuthenticationMounted(config, "identity", publicURL))
	config.Listeners[0].Redirect.Mode = "https"
	assert.False(t, hostedAuthenticationMounted(config, "identity", publicURL))
}

func TestConfigParseValidatesSecurityModulesAndReferences(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(*Config)
		message string
	}{
		{
			name: "empty authentication module",
			mutate: func(config *Config) {
				config.AuthenticationModules = map[string]AuthenticationModule{"empty": {}}
			},
			message: "must define exactly one of hosted or external",
		},
		{
			name: "empty policy",
			mutate: func(config *Config) {
				config.Policies = map[string]authorization.PolicyConfig{"empty": {}}
			},
			message: "at least one rule is required",
		},
		{
			name: "unknown authentication reference",
			mutate: func(config *Config) {
				config.Mapping[0].Auth = httpp.MappingAuth("missing")
			},
			message: `unknown authentication module "missing"`,
		},
		{
			name: "unknown policy reference",
			mutate: func(config *Config) {
				config.Mapping[0].Auth = httpp.MappingAuthenticated
				config.Mapping[0].Policy = "missing"
			},
			message: `unknown policy "missing"`,
		},
		{
			name: "unknown issuer policy reference",
			mutate: func(config *Config) {
				external := oauth.DefaultRedirectorFlags()
				config.AuthenticationModules = map[string]AuthenticationModule{
					"external": {External: external, Policy: "missing"},
				}
			},
			message: `references unknown policy "missing"`,
		},
		{
			name: "conflicting issuer policy forms",
			mutate: func(config *Config) {
				external := oauth.DefaultRedirectorFlags()
				config.AuthenticationModules = map[string]AuthenticationModule{
					"external": {External: external, Policy: "staff", Authorized: []string{"+group:staff"}},
				}
			},
			message: "cannot define both policy and authorized",
		},
		{
			name: "external authentication target",
			mutate: func(config *Config) {
				external := oauth.DefaultRedirectorFlags()
				config.AuthenticationModules = map[string]AuthenticationModule{
					"external": {External: external},
				}
				config.Mapping[0] = Mapping{
					From:   httpp.HostPath{Host: "app.example.test", Path: "/login"},
					Auth:   httpp.MappingPublic,
					Module: "external",
					Target: Target{Authentication: &AuthenticationTarget{}},
				}
			},
			message: `authentication module "external" is external and cannot be mounted`,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			config := PublicConfig("app.example.test", "/", "http://backend.example.test", "*")
			test.mutate(&config)
			_, err := config.Parse()
			require.Error(t, err)
			assert.ErrorContains(t, err, test.message)
		})
	}
}

func TestAuthenticationReloadContinuesStrippingRetiredCookies(t *testing.T) {
	seenCookies := make(chan string, 3)
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenCookies <- r.Header.Get("Cookie")
		w.WriteHeader(http.StatusNoContent)
	}))
	defer backend.Close()

	verifyingKey, _, err := token.GenerateSigningKey(rand.New(rand.NewSource(2)))
	require.NoError(t, err)
	external := func(baseCookie string) AuthenticationModule {
		flags := oauth.DefaultRedirectorFlags()
		flags.AuthURL = "https://identity.example.test/login"
		flags.BaseCookie = baseCookie
		flags.SymmetricKey = bytes.Repeat([]byte{1}, 16)
		flags.TokenVerifyingKey = append([]byte(nil), verifyingKey[:]...)
		return AuthenticationModule{External: flags}
	}

	config := PublicConfig("app.test", "/", backend.URL, "*")
	config.AuthenticationModules = map[string]AuthenticationModule{
		"identity": external("Old"),
	}

	var frontend string
	var wait sync.WaitGroup
	ep, err := New(
		rand.New(rand.NewSource(1)),
		WithConfig(config),
		WithTestFrontend(Server(&wait, &frontend)),
	)
	require.NoError(t, err)
	defer ep.Close()
	RunWithFrontend(t, ep)

	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
	request := func(cookieNames ...string) string {
		req, requestErr := http.NewRequest(http.MethodGet, frontend, nil)
		require.NoError(t, requestErr)
		req.Host = "app.test"
		for _, name := range cookieNames {
			req.AddCookie(&http.Cookie{Name: name, Value: "secret"})
		}
		response, requestErr := client.Do(req)
		require.NoError(t, requestErr)
		require.NoError(t, response.Body.Close())
		return <-seenCookies
	}

	got := request("OldCreds", "Other")
	assert.NotContains(t, got, "OldCreds=secret")
	assert.Contains(t, got, "Other=secret")

	renamed := config
	renamed.AuthenticationModules = map[string]AuthenticationModule{
		"identity": external("New"),
	}
	require.NoError(t, ep.ApplyConfigStruct(renamed))
	got = request("OldCreds", "NewCreds", "Other")
	assert.NotContains(t, got, "OldCreds=secret")
	assert.NotContains(t, got, "NewCreds=secret")
	assert.Contains(t, got, "Other=secret")

	rejectedModule := external("Rejected")
	rejectedModule.External.AuthURL = ""
	rejected := renamed
	rejected.AuthenticationModules = map[string]AuthenticationModule{
		"identity": rejectedModule,
	}
	require.Error(t, ep.ApplyConfigStruct(rejected))
	got = request("OldCreds", "NewCreds", "RejectedCreds", "Other")
	assert.NotContains(t, got, "OldCreds=secret")
	assert.NotContains(t, got, "NewCreds=secret")
	assert.Contains(t, got, "RejectedCreds=secret")
	assert.Contains(t, got, "Other=secret")

	removed := renamed
	removed.AuthenticationModules = nil
	require.NoError(t, ep.ApplyConfigStruct(removed))
	got = request("OldCreds", "NewCreds", "Other")
	assert.NotContains(t, got, "OldCreds=secret")
	assert.NotContains(t, got, "NewCreds=secret")
	assert.Contains(t, got, "Other=secret")
}

func hostedRedirectAuthenticationModule(
	t *testing.T,
	publicURL string,
	baseCookie string,
) AuthenticationModule {
	t.Helper()
	flags := authbackend.DefaultFlags()
	flags.Methods = []string{authbackend.AuthMethodRedirect}
	flags.PublicURL = publicURL
	flags.Redirect.AuthURL = "https://identity.example.test/login"
	flags.Redirect.SymmetricKey = bytes.Repeat([]byte{7}, 16)
	verifyingKey, _, err := token.GenerateSigningKey(rand.New(rand.NewSource(9)))
	require.NoError(t, err)
	flags.Redirect.TokenVerifyingKey = append([]byte(nil), verifyingKey[:]...)
	if baseCookie != "" {
		flags.Redirect.BaseCookie = baseCookie
	}
	return AuthenticationModule{Hosted: flags}
}

func TestDisabledAuthenticationStillStripsConfiguredCookieNames(t *testing.T) {
	external := oauth.DefaultRedirectorFlags()
	external.BaseCookie = "Disabled"
	config := Config{AuthenticationModules: map[string]AuthenticationModule{
		"identity": {External: external},
	}}
	ep := &Enproxy{withoutAuthentication: true}

	security, authentications, err := ep.compileRouteSecurity(config, nil, nil)

	require.NoError(t, err)
	assert.Empty(t, authentications)
	assert.Equal(t, []string{"DisabledCreds"}, security.cookieNames)
}

func TestAuthorizationPolicyRuleEffects(t *testing.T) {
	policy, err := authorization.Compile(authorization.WithConfig(authorization.PolicyConfig{Rules: []string{
		"&domain:example.com",
		"-group:suspended",
		"+group:engineering",
		"user:break-glass",
	}}))
	require.NoError(t, err)

	identity := func(username, organization string, groups ...string) oauth.Identity {
		return oauth.Identity{
			Username:     username,
			Organization: organization,
			Groups:       groups,
		}
	}

	assert.NoError(t, policy.Authorize(context.Background(), identity(
		"alice", "example.com", "engineering",
	)))
	assert.Error(t, policy.Authorize(context.Background(), identity(
		"alice", "example.com", "engineering", "suspended",
	)))
	assert.Error(t, policy.Authorize(context.Background(), identity(
		"break-glass", "elsewhere.test",
	)))
	assert.NoError(t, policy.Authorize(context.Background(), identity(
		"break-glass", "example.com",
	)))
	assert.Error(t, policy.Authorize(context.Background(), identity(
		"alice", "example.com", "sales",
	)))
}

func TestRoutePoliciesMatchDestinationFacts(t *testing.T) {
	policy, err := compilePolicy(authorization.PolicyConfig{Rules: []string{
		"&dest-protocol:tcp",
		"&dest-port:22",
		"&dest-domain:example.test",
		"&dest-ip:10.0.0.0/8",
		"+user:alice",
	}}, defaultRouteAuthorizationModifiers())
	require.NoError(t, err)

	identity := oauth.Identity{Username: "alice"}
	ctx := authorization.SetDestination(context.Background(), authorization.Destination{
		Protocol: "tcp",
		Hostname: "db.corp.example.test.",
		IP:       netip.MustParseAddr("10.2.3.4"),
		Port:     22,
	})
	assert.NoError(t, policy.Authorize(ctx, identity))

	wrongPort := authorization.SetDestination(context.Background(), authorization.Destination{
		Protocol: "tcp",
		Hostname: "db.corp.example.test",
		IP:       netip.MustParseAddr("10.2.3.4"),
		Port:     443,
	})
	assert.ErrorIs(t, policy.Authorize(wrongPort, identity), authorization.ErrDenied)
	assert.ErrorContains(t, policy.Authorize(context.Background(), identity), "destination is unavailable")

	missingIP, err := compilePolicy(authorization.PolicyConfig{
		Rules: []string{"+dest-ip:10.0.0.0/8", "+user:alice"},
	}, defaultRouteAuthorizationModifiers())
	require.NoError(t, err)
	assert.ErrorContains(t, missingIP.Authorize(
		authorization.SetDestination(context.Background(), authorization.Destination{Hostname: "backend.example.test"}),
		identity,
	), "destination IP is unavailable")
}

func TestConfigParseValidatesRouteDestinationCapabilities(t *testing.T) {
	policy := map[string]authorization.PolicyConfig{
		defaultModuleName: {Rules: []string{"&dest-ip:192.0.2.0/24", "+user:alice"}},
	}

	hostnameProxy := Config{
		Policies: policy,
		Mapping: []Mapping{{
			From:   httpp.HostPath{Host: "app.example.test", Path: "/"},
			Target: Target{Proxy: &ProxyTarget{To: "https://backend.example.test"}},
		}},
	}
	_, err := hostnameProxy.Parse()
	assert.ErrorContains(t, err, "is a hostname")
	assert.ErrorContains(t, err, "use dest-domain")

	ipProxy := hostnameProxy
	ipProxy.Mapping = append([]Mapping(nil), hostnameProxy.Mapping...)
	ipProxy.Mapping[0].Target.Proxy = &ProxyTarget{To: "https://192.0.2.10"}
	_, err = ipProxy.Parse()
	assert.NoError(t, err)

	moduleProxy := hostnameProxy
	moduleProxy.ProxyModules = map[string]ProxyModule{
		defaultModuleName: {To: "https://192.0.2.20"},
	}
	moduleProxy.Mapping = append([]Mapping(nil), hostnameProxy.Mapping...)
	moduleProxy.Mapping[0].Target.Proxy = &ProxyTarget{}
	_, err = moduleProxy.Parse()
	assert.NoError(t, err)

	control := Config{
		Policies: policy,
		Mapping: []Mapping{{
			From:   httpp.HostPath{Host: "control.example.test", Path: "/"},
			Target: Target{Control: &ControlTarget{}},
		}},
	}
	_, err = control.Parse()
	assert.ErrorContains(t, err, "control targets do not provide a destination")

	nassh := Config{
		Policies: policy,
		Mapping:  []Mapping{NasshMapping("relay.example.test")},
	}
	_, err = nassh.Parse()
	assert.NoError(t, err)
}

func TestDefaultPolicyIsImplicitForProtectedMappings(t *testing.T) {
	config := Config{Policies: map[string]authorization.PolicyConfig{
		defaultModuleName: {Rules: []string{"+user:alice"}},
	}}
	assert.Equal(t, defaultModuleName, mappingPolicyName(config, Mapping{}))
	assert.Equal(t, "staff", mappingPolicyName(config, Mapping{Policy: "staff"}))
	assert.Empty(t, mappingPolicyName(config, Mapping{Auth: httpp.MappingPublic}))
}

func TestProtectedNasshMappingRequiresDestinationPolicy(t *testing.T) {
	config := Config{Mapping: []Mapping{NasshMapping("relay.example.test")}}
	_, err := config.Parse()
	assert.ErrorContains(t, err, "nassh mapping requires an explicit policy or policies.default")

	config.Policies = map[string]authorization.PolicyConfig{
		defaultModuleName: {Rules: []string{"&dest-port:22", "+group:operators"}},
	}
	_, err = config.Parse()
	assert.NoError(t, err)
}

func TestWithAuthorizationMatcherExtendsEnproxyPolicies(t *testing.T) {
	config := Config{
		Mapping: []Mapping{{
			From:   httpp.HostPath{Host: "app.example.test", Path: "/"},
			Target: Target{Proxy: &ProxyTarget{To: "https://backend.example.test"}},
		}},
		Policies: map[string]authorization.PolicyConfig{
			defaultModuleName: {Rules: []string{"+tenant:blue"}},
		},
	}
	_, err := config.Parse()
	require.ErrorContains(t, err, `unknown matcher "tenant"`)

	compiler := func(value string) (authorization.Matcher, error) {
		return func(_ context.Context, identity oauth.Identity) (bool, error) {
			return identity.Organization == value, nil
		}, nil
	}
	ep, err := New(
		rand.New(rand.NewSource(1)),
		WithConfig(config),
		WithAuthenticator(Allow(&oauth.CredentialsCookie{Identity: oauth.Identity{Organization: "blue"}})),
		WithAuthorizationMatcher("tenant", compiler),
	)
	require.NoError(t, err)
	require.NoError(t, ep.Close())
}

func TestCustomIdentityMatchersWorkInInlineModuleRules(t *testing.T) {
	compiler := func(value string) (authorization.Matcher, error) {
		return func(_ context.Context, identity oauth.Identity) (bool, error) {
			return identity.Organization == value, nil
		}, nil
	}
	registrations := []authorization.Modifier{authorization.RegisterMatcher("tenant", compiler)}
	module := AuthenticationModule{
		External:   oauth.DefaultRedirectorFlags(),
		Authorized: []string{"+tenant:blue"},
	}
	require.ErrorContains(t, validateAuthenticationModule("login", module, nil), `unknown matcher "tenant"`)
	require.NoError(t, validateAuthenticationModule("login", module, registrations))
	authorizer, err := authenticationModuleAuthorizer(module, nil, registrations)
	require.NoError(t, err)
	assert.NoError(t, authorizer.Authorize(context.Background(), oauth.Identity{Organization: "blue"}))
	assert.ErrorIs(t, authorizer.Authorize(context.Background(), oauth.Identity{Organization: "red"}), authorization.ErrDenied)
}

func TestConfigParseRejectsRouteOnlyPolicyOnAuthenticationModule(t *testing.T) {
	config := PublicConfig("app.example.test", "/", "https://backend.example.test")
	config.AuthenticationModules = map[string]AuthenticationModule{
		"login": {
			External: oauth.DefaultRedirectorFlags(),
			Policy:   "ssh",
		},
	}
	config.Policies = map[string]authorization.PolicyConfig{
		"ssh": {Rules: []string{"+dest-port:22"}},
	}
	_, err := config.Parse()
	assert.ErrorContains(t, err, `authentication module "login" policy "ssh"`)
	assert.ErrorContains(t, err, `unknown matcher "dest-port"`)
}

func TestRouteSecurityProvidesStaticProxyDestination(t *testing.T) {
	policy, err := compilePolicy(authorization.PolicyConfig{Rules: []string{
		"&dest-protocol:https",
		"&dest-domain:backend.example.test",
		"&dest-port:443",
		"+user:alice",
	}}, defaultRouteAuthorizationModifiers())
	require.NoError(t, err)
	security := &routeSecurity{
		authentications: map[string]*authenticationInstance{
			defaultModuleName: {authenticate: func(http.ResponseWriter, *http.Request, *url.URL) (*oauth.CredentialsCookie, error) {
				return &oauth.CredentialsCookie{Identity: oauth.Identity{Username: "alice"}}, nil
			}},
		},
		policies: map[string]*authorization.Policy{"backend": policy},
	}
	handler := security.wrap(moduleTarget{
		Policy: "backend",
		Config: &ProxyTarget{To: "https://api.backend.example.test/v1"},
	}, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "https://app.example.test/", nil))
	assert.Equal(t, http.StatusNoContent, recorder.Code)
}

func TestProxyModuleBackendProvidesRouteDestination(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(backend.Close)
	backendURL, err := url.Parse(backend.URL)
	require.NoError(t, err)

	config := Config{
		ProxyModules: map[string]ProxyModule{
			defaultModuleName: {To: backend.URL},
		},
		Policies: map[string]authorization.PolicyConfig{
			defaultModuleName: {Rules: []string{
				"&dest-protocol:http",
				"&dest-ip:127.0.0.0/8",
				"&dest-port:" + backendURL.Port(),
				"+user:alice",
			}},
		},
		Mapping: []Mapping{{
			From:   httpp.HostPath{Host: "app.test", Path: "/"},
			Target: Target{Proxy: &ProxyTarget{}},
		}},
	}
	var frontend string
	var wait sync.WaitGroup
	ep, err := New(
		rand.New(rand.NewSource(1)),
		WithConfig(config),
		WithAuthenticator(Allow(&oauth.CredentialsCookie{Identity: oauth.Identity{Username: "alice"}})),
		WithTestFrontend(Server(&wait, &frontend)),
	)
	require.NoError(t, err)
	RunWithFrontend(t, ep)

	response, _ := GetWithHost(t, frontend, "app.test")
	require.NotNil(t, response)
	assert.Equal(t, http.StatusNoContent, response.StatusCode)
}

func TestNasshRouteAuthorizersRemainScopedToEachConcreteRoute(t *testing.T) {
	compile := func(port string) *authorization.Policy {
		policy, err := compilePolicy(authorization.PolicyConfig{Rules: []string{
			"&dest-port:" + port,
			"+user:alice",
		}}, defaultRouteAuthorizationModifiers())
		require.NoError(t, err)
		return policy
	}
	creds := &oauth.CredentialsCookie{Identity: oauth.Identity{Username: "alice"}}
	security := &routeSecurity{
		authentications: map[string]*authenticationInstance{
			defaultModuleName: {authenticate: func(http.ResponseWriter, *http.Request, *url.URL) (*oauth.CredentialsCookie, error) {
				return creds, nil
			}},
		},
		policies: map[string]*authorization.Policy{
			"ssh":   compile("22"),
			"https": compile("443"),
		},
	}

	request := func(policyName string, port uint16) int {
		handler := security.wrap(moduleTarget{
			Policy: policyName,
			Config: &NasshTarget{},
		}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			authorizer := nasshp.GetAuthorizer(r.Context())
			require.NotNil(t, authorizer)
			ctx := authorization.SetDestination(r.Context(), authorization.Destination{
				Protocol: "tcp",
				Hostname: "server.example.test",
				IP:       netip.MustParseAddr("192.0.2.20"),
				Port:     port,
			})
			if err := authorizer.Authorize(ctx, creds.Identity); err != nil {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		}))
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "https://relay.example.test/proxy", nil))
		return recorder.Code
	}

	assert.Equal(t, http.StatusNoContent, request("ssh", 22))
	assert.Equal(t, http.StatusForbidden, request("https", 22))
	assert.Equal(t, http.StatusNoContent, request("https", 443))
}

func TestRouteSecuritySelectsAuthenticationAndAuthorization(t *testing.T) {
	var selected string
	creds := &oauth.CredentialsCookie{Identity: oauth.Identity{
		Username:     "alice",
		Organization: "example.com",
		Groups:       []string{"engineering"},
	}}
	authenticate := func(name string) oauth.Authenticate {
		return func(http.ResponseWriter, *http.Request, *url.URL) (*oauth.CredentialsCookie, error) {
			selected = name
			return creds, nil
		}
	}
	policy, err := authorization.Compile(authorization.WithConfig(authorization.PolicyConfig{
		Rules: []string{"group:engineering"},
	}))
	require.NoError(t, err)
	security := &routeSecurity{
		authentications: map[string]*authenticationInstance{
			"one": {
				authenticate: authenticate("one"),
				cookieNames:  []string{"OneCreds"},
			},
			"two": {authenticate: authenticate("two")},
		},
		policies:    map[string]*authorization.Policy{"engineers": policy},
		cookieNames: []string{"OneCreds"},
	}
	target := moduleTarget{
		Auth:                       httpp.MappingAuth("one"),
		Policy:                     "engineers",
		StripAuthenticationCookies: true,
	}
	handler := security.wrap(target, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Same(t, creds, oauth.GetCredentials(r.Context()))
		assert.NotContains(t, r.Header.Get("Cookie"), "OneCreds")
		assert.Contains(t, r.Header.Get("Cookie"), "Other=keep")
		w.WriteHeader(http.StatusNoContent)
	}))

	request := httptest.NewRequest(http.MethodGet, "https://app.example.test/", nil)
	request.AddCookie(&http.Cookie{Name: "OneCreds", Value: "secret"})
	request.AddCookie(&http.Cookie{Name: "Other", Value: "keep"})
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)

	assert.Equal(t, http.StatusNoContent, recorder.Code)
	assert.Equal(t, "one", selected)
}

func TestRouteSecurityDoesNotExposeAuthenticationErrors(t *testing.T) {
	security := &routeSecurity{
		authentications: map[string]*authenticationInstance{
			defaultModuleName: {
				authenticate: func(
					http.ResponseWriter,
					*http.Request,
					*url.URL,
				) (*oauth.CredentialsCookie, error) {
					return nil, errors.New("sensitive token parsing detail")
				},
			},
		},
	}
	handler := security.wrap(moduleTarget{}, http.HandlerFunc(
		func(http.ResponseWriter, *http.Request) {
			assert.Fail(t, "protected handler must not run")
		},
	))
	recorder := httptest.NewRecorder()

	handler.ServeHTTP(
		recorder,
		httptest.NewRequest(http.MethodGet, "https://app.example.test/", nil),
	)

	assert.Equal(t, http.StatusBadRequest, recorder.Code)
	assert.NotContains(t, recorder.Body.String(), "sensitive")
	assert.Contains(t, recorder.Body.String(), "authentication failed")
}

func TestRouteSecurityDistinguishesIssuerDenialFromFailure(t *testing.T) {
	tests := []struct {
		name   string
		err    error
		status int
		body   string
	}{
		{name: "denied", err: authorization.ErrDenied, status: http.StatusForbidden, body: "forbidden"},
		{name: "unavailable", err: errors.New("policy database unavailable"), status: http.StatusServiceUnavailable, body: "authorization unavailable"},
	}
	for _, current := range tests {
		t.Run(current.name, func(t *testing.T) {
			authenticate := authenticateWithAuthorizer(
				func(http.ResponseWriter, *http.Request, *url.URL) (*oauth.CredentialsCookie, error) {
					return &oauth.CredentialsCookie{Identity: oauth.Identity{Username: "alice"}}, nil
				},
				authorization.AuthorizerFunc(
					func(context.Context, oauth.Identity) error { return current.err },
				),
			)
			security := &routeSecurity{authentications: map[string]*authenticationInstance{
				defaultModuleName: {authenticate: authenticate},
			}}
			handler := security.wrap(moduleTarget{}, http.HandlerFunc(
				func(http.ResponseWriter, *http.Request) {
					assert.Fail(t, "protected handler must not run")
				},
			))
			recorder := httptest.NewRecorder()

			handler.ServeHTTP(
				recorder,
				httptest.NewRequest(http.MethodGet, "https://app.example.test/", nil),
			)

			assert.Equal(t, current.status, recorder.Code)
			assert.Contains(t, recorder.Body.String(), current.body)
			assert.NotContains(t, recorder.Body.String(), "database")
		})
	}
}

func TestRouteSecurityReportsPolicyEvaluationFailureAsUnavailable(t *testing.T) {
	policy, err := compilePolicy(authorization.PolicyConfig{
		Rules: []string{"+dest-ip:192.0.2.0/24"},
	}, defaultRouteAuthorizationModifiers())
	require.NoError(t, err)
	security := &routeSecurity{
		authentications: map[string]*authenticationInstance{
			defaultModuleName: {
				authenticate: func(http.ResponseWriter, *http.Request, *url.URL) (*oauth.CredentialsCookie, error) {
					return &oauth.CredentialsCookie{Identity: oauth.Identity{Username: "alice"}}, nil
				},
			},
		},
		policies: map[string]*authorization.Policy{"network": policy},
	}
	handler := security.wrap(moduleTarget{Policy: "network"}, http.HandlerFunc(
		func(http.ResponseWriter, *http.Request) {
			assert.Fail(t, "protected handler must not run")
		},
	))
	recorder := httptest.NewRecorder()

	handler.ServeHTTP(
		recorder,
		httptest.NewRequest(http.MethodGet, "https://app.example.test/", nil),
	)

	assert.Equal(t, http.StatusServiceUnavailable, recorder.Code)
	assert.Contains(t, recorder.Body.String(), "authorization unavailable")
}

func TestNamedExternalAuthenticationRoutesRedirectIndependently(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	defer backend.Close()

	verifyingKey, _, err := token.GenerateSigningKey(rand.New(rand.NewSource(2)))
	require.NoError(t, err)
	external := func(authURL, cookie string) AuthenticationModule {
		flags := oauth.DefaultRedirectorFlags()
		flags.AuthURL = authURL
		flags.BaseCookie = cookie
		flags.SymmetricKey = bytes.Repeat([]byte{1}, 16)
		flags.TokenVerifyingKey = append([]byte(nil), verifyingKey[:]...)
		return AuthenticationModule{External: flags}
	}
	config := Config{
		AuthenticationModules: map[string]AuthenticationModule{
			"staff": external("https://staff-auth.example.test/login", "Staff"),
			"admin": external("https://admin-auth.example.test/login", "Admin"),
		},
		Mapping: []Mapping{
			{
				From:   httpp.HostPath{Host: "app.test", Path: "/staff"},
				Auth:   httpp.MappingAuth("staff"),
				Target: Target{Proxy: &ProxyTarget{To: backend.URL}},
			},
			{
				From:   httpp.HostPath{Host: "app.test", Path: "/admin"},
				Auth:   httpp.MappingAuth("admin"),
				Target: Target{Proxy: &ProxyTarget{To: backend.URL}},
			},
		},
	}

	var frontend string
	var wait sync.WaitGroup
	ep, err := New(
		rand.New(rand.NewSource(1)),
		WithConfig(config),
		WithTestFrontend(Server(&wait, &frontend)),
	)
	require.NoError(t, err)
	RunWithFrontend(t, ep)

	for path, expected := range map[string]string{
		"staff": "https://staff-auth.example.test/login",
		"admin": "https://admin-auth.example.test/login",
	} {
		response, _ := GetWithHost(t, frontend+path, "app.test")
		require.NotNil(t, response)
		assert.Equal(t, http.StatusTemporaryRedirect, response.StatusCode)
		assert.True(t, strings.HasPrefix(response.Header.Get("Location"), expected))
	}

	updated := config
	updated.AuthenticationModules = map[string]AuthenticationModule{
		"staff": external("https://new-staff-auth.example.test/login", "Staff"),
		"admin": config.AuthenticationModules["admin"],
	}
	require.NoError(t, ep.ApplyConfigStruct(updated))
	http.DefaultTransport.(*http.Transport).CloseIdleConnections()
	response, _ := GetWithHost(t, frontend+"staff", "app.test")
	require.NotNil(t, response)
	location := response.Header.Get("Location")
	assert.Truef(t, strings.HasPrefix(
		location,
		"https://new-staff-auth.example.test/login",
	), "unexpected redirect %q", location)

	rejected := updated
	rejected.Mapping = append([]Mapping(nil), updated.Mapping...)
	rejected.Mapping[0].Auth = httpp.MappingAuth("missing")
	require.Error(t, ep.ApplyConfigStruct(rejected))
	http.DefaultTransport.(*http.Transport).CloseIdleConnections()
	response, _ = GetWithHost(t, frontend+"staff", "app.test")
	require.NotNil(t, response)
	location = response.Header.Get("Location")
	assert.Truef(t, strings.HasPrefix(
		location,
		"https://new-staff-auth.example.test/login",
	), "unexpected redirect %q", location)
}

func TestHostedAuthenticationTargetServesReusableUI(t *testing.T) {
	verifyingKey, _, err := token.GenerateSigningKey(rand.New(rand.NewSource(2)))
	require.NoError(t, err)
	flags := authbackend.DefaultFlags()
	flags.Methods = []string{authbackend.AuthMethodRedirect}
	flags.PublicURL = "https://app.test/login/"
	flags.OAuthBasePath = "/login/"
	flags.Redirect.AuthURL = "https://identity.example.test/login"
	flags.Redirect.SymmetricKey = bytes.Repeat([]byte{2}, 16)
	flags.Redirect.TokenVerifyingKey = verifyingKey[:]

	config := Config{
		AuthenticationModules: map[string]AuthenticationModule{
			"default": {Hosted: flags},
		},
		Mapping: []Mapping{
			{
				From: httpp.HostPath{Host: "app.test", Path: "/login/"},
				Auth: httpp.MappingPublic,
				Target: Target{Authentication: &AuthenticationTarget{
					ProductName:  "Example",
					LogoURL:      "https://app.test/logo.svg",
					BrandHeading: "Sign in to Example",
				}},
			},
			{
				From:   httpp.HostPath{Host: "app.test", Path: "/app/"},
				Target: Target{Proxy: &ProxyTarget{To: "http://backend.example.test"}},
			},
		},
	}

	var frontend string
	var wait sync.WaitGroup
	ep, err := New(
		rand.New(rand.NewSource(1)),
		WithConfig(config),
		WithTestFrontend(Server(&wait, &frontend)),
	)
	require.NoError(t, err)
	RunWithFrontend(t, ep)

	response, body := GetWithHost(t, frontend+"login/", "app.test")
	require.NotNil(t, response)
	assert.Equal(t, http.StatusOK, response.StatusCode)
	assert.Contains(t, body, "__ENPROXY_AUTH__")
	assert.Contains(t, body, `"productName":"Example"`)
	assert.Contains(t, body, `"logo":{"src":"https://app.test/logo.svg","alt":"Example"}`)
	assert.Contains(t, body, `"brandHeading":"Sign in to Example"`)
	assert.NotContains(t, body, `"productname"`)

	response, _ = GetWithHost(
		t,
		frontend+"login?target=%2Fapp%2Fdashboard&token=magic",
		"app.test",
	)
	require.NotNil(t, response)
	assert.Equal(t, http.StatusPermanentRedirect, response.StatusCode)
	location, err := url.Parse(response.Header.Get("Location"))
	require.NoError(t, err)
	assert.Equal(t, "/login/", location.Path)
	assert.Equal(t, "/app/dashboard", location.Query().Get("target"))
	assert.Equal(t, "magic", location.Query().Get("token"))

	response, _ = GetWithHost(t, frontend+"app/", "app.test")
	require.NotNil(t, response)
	assert.Equal(t, http.StatusTemporaryRedirect, response.StatusCode)
	location, err = url.Parse(response.Header.Get("Location"))
	require.NoError(t, err)
	assert.Equal(t, "https://app.test/login/", location.Scheme+"://"+location.Host+location.Path)
	target := location.Query().Get("target")
	assert.True(t, strings.HasPrefix(target, "/app/"))
	methods, err := ep.authentications["default"].hosted.server.GetAuthMethods(
		context.Background(),
		&authpb.GetAuthMethodsRequest{Target: target},
	)
	require.NoError(t, err)
	require.Len(t, methods.GetMethods(), 1)
	redirectURL, err := url.Parse(methods.GetMethods()[0].GetAuthUrl())
	require.NoError(t, err)
	returnURL, err := url.Parse(redirectURL.Query().Get("r"))
	require.NoError(t, err)
	assert.Equal(t, "https", returnURL.Scheme)
	assert.Equal(t, "app.test", returnURL.Host)
	assert.Equal(t, "/app/", returnURL.Path)
}
