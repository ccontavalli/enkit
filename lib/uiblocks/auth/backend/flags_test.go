package authbackend

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"math/rand"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/ccontavalli/enkit/lib/kflags"
	"github.com/ccontavalli/enkit/lib/khttp/kcookie"
	"github.com/ccontavalli/enkit/lib/oauth"
	"github.com/ccontavalli/enkit/lib/oauth/providers"
	"github.com/ccontavalli/enkit/lib/token"
	authpb "github.com/ccontavalli/enkit/lib/uiblocks/auth/proto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFlagsRegisterCompleteAuthConfiguration(t *testing.T) {
	flags := DefaultFlags()
	set := flag.NewFlagSet("auth", flag.ContinueOnError)
	flags.Register(&kflags.GoFlagSet{FlagSet: set}, "test-auth-")

	require.NoError(t, set.Parse([]string{
		"--test-auth-method=email",
		"--test-auth-method=google",
		"--test-auth-email-resend-cooldown=45s",
		"--test-auth-cookie-secure=false",
	}))
	assert.Equal(t, []string{"email", "google"}, flags.Methods)
	assert.Equal(t, 45*time.Second, flags.EmailResendCooldown)
	assert.False(t, flags.CookieSecure)
	assert.NotNil(t, set.Lookup("test-auth-email-smtp-host"))
	assert.NotNil(t, set.Lookup("test-auth-google-secret-id"))
	assert.NotNil(t, set.Lookup("test-auth-google-fetch-method"))
	assert.NotNil(t, set.Lookup("test-auth-github-secret-id"))
	assert.Nil(t, set.Lookup("test-auth-github-fetch-method"))
	assert.Nil(t, set.Lookup("test-auth-google-provider"))
	assert.NotNil(t, set.Lookup("test-auth-redirect-auth-url"))
}

func TestWithFlagsBuildsAllBuiltInMethods(t *testing.T) {
	flags := configuredAllMethodFlags(t)
	server, err := NewServer(WithFlags(flags))
	require.NoError(t, err)

	assert.NotNil(t, server.emailAuth)
	require.NotNil(t, server.oauthOptions)
	require.Len(t, server.oauthOptions.Providers, 2)
	assert.Equal(t, AuthMethodGoogle, server.oauthOptions.Providers[0].ID)
	assert.Equal(t, AuthMethodGitHub, server.oauthOptions.Providers[1].ID)
	assert.Equal(t, "/auth/oauth", server.oauthOptions.BasePath)
	require.Len(t, server.redirectMethods, 1)
	assert.Equal(t, AuthMethodRedirect, server.redirectMethods[0].ID)
	assert.Len(t, server.extractors, 4)
	assert.Equal(t, 45*time.Second, server.resendCooldown)
	assert.Empty(t, flags.Google.TargetURL)
	assert.Empty(t, flags.GitHub.TargetURL)
	for index, expectedCallback := range []string{
		"https://login.example.test/auth/oauth/google/callback",
		"https://login.example.test/auth/oauth/github/callback",
	} {
		authenticator, ok := server.oauthOptions.Providers[index].Authenticator.(*oauth.Authenticator)
		require.True(t, ok)
		loginURL, _, err := authenticator.LoginURL("/app", nil)
		require.NoError(t, err)
		parsed, err := url.Parse(loginURL)
		require.NoError(t, err)
		assert.Equal(t, expectedCallback, parsed.Query().Get("redirect_uri"))
	}

	response, err := server.GetAuthMethods(context.Background(), &authpb.GetAuthMethodsRequest{Target: "/app"})
	require.NoError(t, err)
	assert.Equal(t, "/app", response.GetTarget())
	require.Len(t, response.GetMethods(), 4)
	assert.Equal(t, authpb.AuthMethodKind_AUTH_METHOD_KIND_EMAIL, response.GetMethods()[0].GetKind())
	assert.Equal(t, AuthMethodGoogle, response.GetMethods()[1].GetId())
	assert.True(t, strings.HasPrefix(
		response.GetMethods()[1].GetAuthUrl(),
		"https://login.example.test/auth/oauth/google?",
	))
	assert.Equal(t, AuthMethodGitHub, response.GetMethods()[2].GetId())
	assert.Equal(t, AuthMethodRedirect, response.GetMethods()[3].GetId())
	redirectURL, err := url.Parse(response.GetMethods()[3].GetAuthUrl())
	require.NoError(t, err)
	assert.Equal(t, "https://login.example.test/app", redirectURL.Query().Get(DefaultRedirectTargetParam))

	cookie := kcookie.Modifiers(cookieModifiersFromFlags(flags)).Apply(&http.Cookie{})
	assert.Equal(t, ".example.test", cookie.Domain)
	assert.True(t, cookie.Secure)
	assert.Equal(t, http.SameSiteLaxMode, cookie.SameSite)
}

func TestWithFlagsSupportsRedirectOnly(t *testing.T) {
	flags := DefaultFlags()
	flags.Methods = []string{AuthMethodRedirect}
	flags.PublicURL = "https://login.example.test/base"
	configureRedirectFlags(t, flags)

	server, err := NewServer(WithFlags(flags))
	require.NoError(t, err)
	assert.Nil(t, server.emailAuth)
	assert.Nil(t, server.oauthOptions)
	require.Len(t, server.redirectMethods, 1)
	assert.Len(t, server.extractors, 1)

	response, err := server.GetAuthMethods(context.Background(), &authpb.GetAuthMethodsRequest{Target: "/dashboard?tab=active"})
	require.NoError(t, err)
	require.Len(t, response.GetMethods(), 1)
	redirectURL, err := url.Parse(response.GetMethods()[0].GetAuthUrl())
	require.NoError(t, err)
	assert.Equal(
		t,
		"https://login.example.test/dashboard?tab=active",
		redirectURL.Query().Get(DefaultRedirectTargetParam),
	)
}

func TestWithFlagsSupportsEveryBuiltInMethodCombination(t *testing.T) {
	allMethods := []string{AuthMethodEmail, AuthMethodGoogle, AuthMethodGitHub, AuthMethodRedirect}
	for mask := 1; mask < 1<<len(allMethods); mask++ {
		flags := configuredAllMethodFlags(t)
		flags.Methods = nil
		for index, method := range allMethods {
			if mask&(1<<index) != 0 {
				flags.Methods = append(flags.Methods, method)
			}
		}
		t.Run(strings.Join(flags.Methods, "+"), func(t *testing.T) {
			server, err := NewServer(WithFlags(flags))
			require.NoError(t, err)
			assert.Len(t, server.extractors, len(flags.Methods))
		})
	}
}

func TestFlagsUnmarshalTOMLDecodesPromotedProviderFields(t *testing.T) {
	tests := []struct {
		name     string
		method   string
		field    string
		provider string
		selectFn func(*Flags) *providers.Flags
	}{
		{
			name:     "google",
			method:   AuthMethodGoogle,
			field:    "google",
			provider: AuthMethodGoogle,
			selectFn: func(flags *Flags) *providers.Flags { return flags.Google },
		},
		{
			name:     "github",
			method:   AuthMethodGitHub,
			field:    "github",
			provider: AuthMethodGitHub,
			selectFn: func(flags *Flags) *providers.Flags { return flags.GitHub },
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			flags := DefaultFlags()
			require.NoError(t, flags.UnmarshalTOML(map[string]interface{}{
				"methods":   []string{test.method},
				"publicurl": "https://login.example.test/",
				test.field: map[string]interface{}{
					"OauthSecretID":  test.name + "-client",
					"OauthSecretKey": test.name + "-secret",
					"BaseCookie":     test.name + "-cookie",
					"LoginTime":      2 * time.Hour,
					"AuthTime":       15 * time.Minute,
				},
			}))

			provider := test.selectFn(flags)
			require.NotNil(t, provider)
			assert.Equal(t, test.provider, provider.Provider)
			assert.Equal(t, test.name+"-client", provider.OauthSecretID)
			assert.Equal(t, test.name+"-secret", provider.OauthSecretKey)
			assert.Equal(t, test.name+"-cookie", provider.BaseCookie)
			assert.Equal(t, 2*time.Hour, provider.LoginTime)
			assert.Equal(t, 15*time.Minute, provider.AuthTime)

			server, err := NewServer(WithFlags(flags))
			require.NoError(t, err)
			assert.NotEmpty(t, server.Extractors())
		})
	}
}

func TestWithFlagsValidatesMethods(t *testing.T) {
	_, err := NewServer(WithFlags(DefaultFlags()))
	assert.ErrorContains(t, err, "at least one --auth-method")

	flags := DefaultFlags()
	flags.Methods = []string{"unknown"}
	_, err = NewServer(WithFlags(flags))
	assert.ErrorContains(t, err, "unknown auth method")
}

func TestWithFlagsRedirectRequiresPublicURL(t *testing.T) {
	flags := DefaultFlags()
	flags.Methods = []string{AuthMethodRedirect}
	configureRedirectFlags(t, flags)
	_, err := NewServer(WithFlags(flags))
	assert.ErrorContains(t, err, "valid --auth-public-url is required")
}

func TestSerializedPartialMethodConfigsInheritSecureDefaults(t *testing.T) {
	tests := []struct {
		name   string
		method string
		config string
	}{
		{
			name:   "email",
			method: AuthMethodEmail,
			config: `"email":{"SmtpHost":"smtp.example.test","FromAddress":"login@example.test"}`,
		},
		{
			name:   "google",
			method: AuthMethodGoogle,
			config: `"google":{"OauthSecretID":"client","OauthSecretKey":"secret"}`,
		},
		{
			name:   "github",
			method: AuthMethodGitHub,
			config: `"github":{"OauthSecretID":"client","OauthSecretKey":"secret"}`,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var flags Flags
			data := []byte(fmt.Sprintf(
				`{"methods":[%q],"publicurl":"https://login.example.test/",%s}`,
				test.method,
				test.config,
			))
			require.NoError(t, json.Unmarshal(data, &flags))
			assert.True(t, flags.CookieSecure)
			assert.Equal(t, DefaultResendCooldown, flags.EmailResendCooldown)

			server, err := NewServer(WithFlags(&flags))
			require.NoError(t, err)
			assert.NotEmpty(t, server.Extractors())
		})
	}
}

func TestProgrammaticPartialRedirectConfigDoesNotMutateInput(t *testing.T) {
	flags := &Flags{
		Methods:   []string{AuthMethodRedirect},
		PublicURL: "https://login.example.test/",
		Redirect: &oauth.RedirectorFlags{
			ExtractorFlags: oauth.ExtractorFlags{
				BaseCookie: "Partial",
			},
			AuthURL: "https://identity.example.test/login",
		},
	}
	configureRedirectFlags(t, flags)

	server, err := NewServer(WithFlags(flags))
	require.NoError(t, err)
	assert.NotEmpty(t, server.Extractors())
	assert.Zero(t, flags.Redirect.LoginTime)
	assert.Zero(t, flags.Redirect.MaxLoginTime)
}

func configuredAllMethodFlags(t *testing.T) *Flags {
	t.Helper()
	flags := DefaultFlags()
	flags.Methods = []string{AuthMethodEmail, AuthMethodGoogle, AuthMethodGitHub, AuthMethodRedirect}
	flags.PublicURL = "https://login.example.test/base"
	flags.EmailCallbackURL = "https://app.example.test/login"
	flags.OAuthBasePath = "/auth/oauth"
	flags.EmailResendCooldown = 45 * time.Second
	flags.CookieDomain = ".example.test"
	flags.Email.SmtpHost = "smtp.example.test"
	flags.Email.SmtpPort = 587
	flags.Email.FromAddress = "login@example.test"
	flags.Google.OauthSecretID = "google-client"
	flags.Google.OauthSecretKey = "google-secret"
	flags.Google.GroupsKeep = ""
	flags.GitHub.OauthSecretID = "github-client"
	flags.GitHub.OauthSecretKey = "github-secret"
	flags.GitHub.GroupsKeep = ""
	configureRedirectFlags(t, flags)
	return flags
}

func configureRedirectFlags(t *testing.T, flags *Flags) {
	t.Helper()
	rng := rand.New(rand.NewSource(1))
	symmetric, err := token.GenerateSymmetricKey(rng, 0)
	require.NoError(t, err)
	verify, _, err := token.GenerateSigningKey(rng)
	require.NoError(t, err)
	flags.Redirect.AuthURL = "https://identity.example.test/login"
	flags.Redirect.SymmetricKey = symmetric
	flags.Redirect.TokenVerifyingKey = (*verify.ToBytes())[:]
}
