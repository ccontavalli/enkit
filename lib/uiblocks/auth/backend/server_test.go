package authbackend

import (
	"context"
	"errors"
	"io"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"testing"

	"github.com/ccontavalli/enkit/lib/khttp/kcookie"
	"github.com/ccontavalli/enkit/lib/logger"
	"github.com/ccontavalli/enkit/lib/oauth"
	"github.com/ccontavalli/enkit/lib/oauth/authorization"
	"github.com/ccontavalli/enkit/lib/oauth/omail"
	"github.com/ccontavalli/enkit/lib/token"
	authpb "github.com/ccontavalli/enkit/lib/uiblocks/auth/proto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

func withAuthorizedEmails(t *testing.T, emails []string) Option {
	t.Helper()
	rules := make([]string, 0, len(emails))
	for _, email := range emails {
		rules = append(rules, "+email:"+email)
	}
	policy, err := authorization.Compile(authorization.WithConfig(authorization.PolicyConfig{Rules: rules}))
	require.NoError(t, err)
	return WithAuthorizer(policy)
}

func TestRequestEmailLoginAuthorizesAndResolvesTarget(t *testing.T) {
	var gotEmail string
	var gotTarget string
	server, err := NewServer(
		WithEmailAuthenticator(&omail.Authenticator{Extractor: newSecurityTestExtractor(t, "request-email")}),
		WithEmailSender(func(ctx context.Context, email, target, origin string) error {
			gotEmail = email
			gotTarget = target
			return nil
		}),
		withAuthorizedEmails(t, []string{"User@Example.com"}),
		WithTargetPolicy(TargetPolicy{
			DefaultTarget:        "/",
			AllowRelativeTargets: true,
			AllowedRegexps:       []*regexp.Regexp{regexp.MustCompile(`^https://app\.example\.com/.*$`)},
		}),
	)
	require.NoError(t, err)

	resp, err := server.RequestEmailLogin(context.Background(), &authpb.RequestEmailLoginRequest{
		Email:  " User@Example.com ",
		Target: "https://app.example.com/admin",
	})
	require.NoError(t, err)
	assert.Equal(t, "user@example.com", gotEmail)
	assert.Equal(t, "https://app.example.com/admin", gotTarget)
	assert.Equal(t, int32(30), resp.GetResendCooldownSeconds())
}

func TestRequestEmailLoginRejectsUnauthorizedEmail(t *testing.T) {
	server, err := NewServer(
		WithEmailAuthenticator(&omail.Authenticator{Extractor: newSecurityTestExtractor(t, "reject-email")}),
		WithEmailSender(func(context.Context, string, string, string) error {
			assert.Fail(t, "sender should not run")
			return nil
		}),
		withAuthorizedEmails(t, []string{"allowed@example.com"}),
	)
	require.NoError(t, err)

	_, err = server.RequestEmailLogin(context.Background(), &authpb.RequestEmailLoginRequest{Email: "blocked@example.com"})
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
}

func TestRequestEmailLoginRejectsMalformedRecipients(t *testing.T) {
	var sent []string
	server, err := NewServer(
		WithEmailAuthenticator(&omail.Authenticator{Extractor: newSecurityTestExtractor(t, "recipient")}),
		WithEmailSender(func(_ context.Context, email, _, _ string) error {
			sent = append(sent, email)
			return nil
		}),
		WithResendCooldown(0),
	)
	require.NoError(t, err)

	for _, recipient := range []string{
		"a@@b",
		"a@example.com,b@example.com",
		"a@example.com\t",
		"a@example.com\nbcc:attacker@example.com",
		"a@example.com\x00",
	} {
		_, err := server.RequestEmailLogin(
			context.Background(),
			&authpb.RequestEmailLoginRequest{Email: recipient},
		)
		assert.Equal(t, codes.InvalidArgument, status.Code(err), recipient)
	}
	assert.Empty(t, sent)

	_, err = server.RequestEmailLogin(
		context.Background(),
		&authpb.RequestEmailLoginRequest{Email: "User Name <USER@Example.com>"},
	)
	require.NoError(t, err)
	assert.Equal(t, []string{"user@example.com"}, sent)
}

func TestValidateTokenUsesResultAndProcessor(t *testing.T) {
	policy, err := authorization.Compile(authorization.WithConfig(authorization.PolicyConfig{
		Rules: []string{"+group:subscriber"},
	}))
	require.NoError(t, err)
	server, err := NewServer(
		WithAuthorizer(policy),
		WithTokenValidators(func(ctx context.Context, token string) (TokenValidation, error) {
			if token != "good" {
				return TokenValidation{}, errors.New("bad token")
			}
			creds := &oauth.CredentialsCookie{Identity: identityForEmail("member@example.com")}
			return TokenValidation{
				Data:     oauth.AuthData{Creds: creds, Target: "/after"},
				Kind:     "preview",
				Metadata: map[string]string{"scope": "gallery"},
			}, nil
		}),
		WithAuthDataProcessor(func(ctx context.Context, data *oauth.AuthData) error {
			data.Creds.Identity.Groups = append(data.Creds.Identity.Groups, "subscriber")
			return nil
		}),
	)
	require.NoError(t, err)

	resp, err := server.ValidateToken(context.Background(), &authpb.ValidateTokenRequest{Token: "good"})
	require.NoError(t, err)
	assert.Equal(t, "member@example.com", resp.GetProfile().GetEmail())
	assert.Equal(t, []string{"subscriber"}, resp.GetProfile().GetGroups())
	assert.Equal(t, "/after", resp.GetTarget())
	assert.Equal(t, "preview", resp.GetTokenKind())
	assert.Equal(t, "gallery", resp.GetTokenMetadata()["scope"])
}

func TestValidateTokenAuthorizesTheProcessedIdentity(t *testing.T) {
	policy, err := authorization.Compile(authorization.WithConfig(authorization.PolicyConfig{
		Rules: []string{"+user:alice"},
	}))
	require.NoError(t, err)
	server, err := NewServer(
		WithAuthorizer(policy),
		WithTokenValidators(func(context.Context, string) (TokenValidation, error) {
			return TokenValidation{Data: oauth.AuthData{
				Creds:  &oauth.CredentialsCookie{Identity: oauth.Identity{Username: "alice"}},
				Target: "/after",
			}}, nil
		}),
		WithAuthDataProcessor(func(_ context.Context, data *oauth.AuthData) error {
			data.Creds.Identity.Username = "bob"
			return nil
		}),
	)
	require.NoError(t, err)

	_, err = server.ValidateToken(context.Background(), &authpb.ValidateTokenRequest{Token: "good"})
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
}

func TestValidateTokenRevalidatesTheProcessedTarget(t *testing.T) {
	server, err := NewServer(
		WithTargetPolicy(TargetPolicy{
			DefaultTarget:        "/",
			AllowRelativeTargets: true,
			AllowedRegexps:       []*regexp.Regexp{regexp.MustCompile(`^https://app\.example\.com/`)},
		}),
		WithTokenValidators(func(context.Context, string) (TokenValidation, error) {
			return TokenValidation{Data: oauth.AuthData{
				Creds:  &oauth.CredentialsCookie{Identity: identityForEmail("member@example.com")},
				Target: "/after",
			}}, nil
		}),
		WithAuthDataProcessor(func(_ context.Context, data *oauth.AuthData) error {
			data.Target = "https://untrusted.example/escape"
			return nil
		}),
	)
	require.NoError(t, err)

	_, err = server.ValidateToken(context.Background(), &authpb.ValidateTokenRequest{Token: "good"})
	assert.Equal(t, codes.InvalidArgument, status.Code(err))
}

func TestAuthorizationErrorsDistinguishDenialFromUnavailability(t *testing.T) {
	tests := []struct {
		name     string
		err      error
		expected codes.Code
	}{
		{name: "denied", err: authorization.ErrDenied, expected: codes.PermissionDenied},
		{name: "unavailable", err: errors.New("database unavailable"), expected: codes.Unavailable},
		{name: "explicit", err: status.Error(codes.Internal, "broken policy"), expected: codes.Internal},
	}
	for _, current := range tests {
		t.Run(current.name, func(t *testing.T) {
			server, err := NewServer(WithAuthorizer(authorization.AuthorizerFunc(
				func(context.Context, oauth.Identity) error { return current.err },
			)))
			require.NoError(t, err)
			assert.Equal(t, current.expected, status.Code(server.authorize(context.Background(), oauth.Identity{})))
		})
	}
}

func TestValidateTokenIssuesCookieWithConfiguredIssuer(t *testing.T) {
	issuer := newSecurityTestExtractor(t, "custom-token")
	server, err := NewServer(
		WithCredentialIssuer(issuer),
		WithTokenValidators(func(context.Context, string) (TokenValidation, error) {
			return TokenValidation{
				Data: oauth.AuthData{
					Creds:  &oauth.CredentialsCookie{Identity: identityForEmail("member@example.com")},
					Target: "/after",
				},
				IssueCredentialsCookie: true,
			}, nil
		}),
	)
	require.NoError(t, err)
	assert.Nil(t, server.emailAuth)

	stream := &recordingServerTransportStream{}
	ctx := grpc.NewContextWithServerTransportStream(context.Background(), stream)
	resp, err := server.ValidateToken(ctx, &authpb.ValidateTokenRequest{Token: "custom"})
	require.NoError(t, err)
	assert.Equal(t, "member@example.com", resp.GetProfile().GetEmail())

	cookies := (&http.Response{Header: http.Header{
		"Set-Cookie": stream.header.Get("set-cookie"),
	}}).Cookies()
	require.Len(t, cookies, 1)
	assert.Equal(t, issuer.CredentialsCookieName(), cookies[0].Name)
	assert.Equal(t, "/", cookies[0].Path)

	profile, err := server.GetProfile(
		metadata.NewIncomingContext(context.Background(), metadata.Pairs(
			"cookie",
			cookies[0].Name+"="+cookies[0].Value,
		)),
		&authpb.GetProfileRequest{},
	)
	require.NoError(t, err)
	assert.Equal(t, "member@example.com", profile.GetEmail())
}

func TestLogoutExpiresCredentialCookieAtItsIssuedPath(t *testing.T) {
	issuer := newSecurityTestExtractor(t, "pathless-cookie")
	server, err := NewServer(
		WithCredentialIssuer(issuer),
		WithCookieOptions(kcookie.WithSecure(true)),
		WithTokenValidators(func(context.Context, string) (TokenValidation, error) {
			return TokenValidation{
				Data: oauth.AuthData{
					Creds: &oauth.CredentialsCookie{Identity: identityForEmail("member@example.com")},
				},
				IssueCredentialsCookie: true,
			}, nil
		}),
	)
	require.NoError(t, err)

	issueStream := &recordingServerTransportStream{}
	issueContext := grpc.NewContextWithServerTransportStream(context.Background(), issueStream)
	_, err = server.ValidateToken(issueContext, &authpb.ValidateTokenRequest{Token: "custom"})
	require.NoError(t, err)
	issued := (&http.Response{Header: http.Header{
		"Set-Cookie": issueStream.header.Get("set-cookie"),
	}}).Cookies()
	require.Len(t, issued, 1)
	assert.Empty(t, issued[0].Path)
	assert.True(t, issued[0].Secure)

	logoutStream := &recordingServerTransportStream{}
	logoutContext := grpc.NewContextWithServerTransportStream(context.Background(), logoutStream)
	_, err = server.Logout(logoutContext, &authpb.LogoutRequest{})
	require.NoError(t, err)
	expired := (&http.Response{Header: http.Header{
		"Set-Cookie": logoutStream.header.Get("set-cookie"),
	}}).Cookies()
	require.Len(t, expired, 1)
	assert.Equal(t, issued[0].Name, expired[0].Name)
	assert.Equal(t, issued[0].Path, expired[0].Path)
	assert.Equal(t, issued[0].HttpOnly, expired[0].HttpOnly)
	assert.True(t, expired[0].Secure)
	assert.Equal(t, -1, expired[0].MaxAge)
}

func TestValidateTokenRequiresConfiguredIssuerForCookie(t *testing.T) {
	server, err := NewServer(
		WithTokenValidators(func(context.Context, string) (TokenValidation, error) {
			return TokenValidation{
				Data: oauth.AuthData{
					Creds: &oauth.CredentialsCookie{Identity: identityForEmail("member@example.com")},
				},
				IssueCredentialsCookie: true,
			}, nil
		}),
	)
	require.NoError(t, err)

	_, err = server.ValidateToken(context.Background(), &authpb.ValidateTokenRequest{Token: "custom"})
	assert.Equal(t, codes.FailedPrecondition, status.Code(err))
}

func TestTargetPolicyDecodesForValidationAndPreservesAllowedTarget(t *testing.T) {
	policy := TargetPolicy{AllowRelativeTargets: true}
	for _, target := range []string{
		"/safe/path",
		`/db/key\part`,
		"/%09/controls-are-legal",
	} {
		resolved, err := policy.Resolve(target)
		require.NoError(t, err, target)
		assert.Equal(t, target, resolved)
	}

	for input, expected := range map[string]string{
		"/\t/controls-are-legal": "/%09/controls-are-legal",
		"/\n/line-feed":          "/%0A/line-feed",
		"/\r/carriage-return":    "/%0D/carriage-return",
	} {
		resolved, err := policy.Resolve(input)
		require.NoError(t, err, input)
		assert.Equal(t, expected, resolved)
	}

	for _, target := range []string{
		"//evil.example/path",
		`/\evil.example/path`,
		"/%2fevil.example/path",
		"/%5cevil.example/path",
	} {
		_, err := policy.Resolve(target)
		assert.Error(t, err, target)
	}

	allowlisted := TargetPolicy{
		AllowRelativeTargets: true,
		AllowedRegexps:       []*regexp.Regexp{regexp.MustCompile(`^//app\.example\.com/`)},
	}
	for _, target := range []string{
		"//app.example.com/path",
		"%2f%2fapp.example.com/path",
	} {
		resolved, err := allowlisted.Resolve(target)
		require.NoError(t, err, target)
		assert.Equal(t, target, resolved)
	}

	_, err := policy.Resolve("/bad%2")
	assert.ErrorContains(t, err, "decode target")
}

func TestOAuthExtractorsIncludesMultiOauthRequiredAuthenticator(t *testing.T) {
	auth := newTestOAuthAuthenticator(t, "multi-extractor", "https://example.com/callback", "https://example.com/token", identityForEmail("user@example.com"))
	multi := oauth.NewMultiOAuth(auth)

	extractors := OAuthExtractors(&OAuthOptions{Providers: []OAuthProviderConfig{{
		ID:            "multi",
		Authenticator: multi,
	}}})
	require.Len(t, extractors, 1)
	assert.Equal(t, auth.CredentialsCookieName(), extractors[0].CredentialsCookieName())
}

func TestOAuthRouteCollisionsAreRejected(t *testing.T) {
	auth := &unsafeTestAuthenticator{}
	tests := []struct {
		name      string
		providers []OAuthProviderConfig
		path      string
	}{
		{
			name: "duplicate callback paths",
			providers: []OAuthProviderConfig{
				{ID: "first", Authenticator: auth, CallbackPath: "/shared/callback"},
				{ID: "second", Authenticator: auth, CallbackPath: "/shared/callback"},
			},
			path: "/shared/callback",
		},
		{
			name: "login collides with callback",
			providers: []OAuthProviderConfig{
				{
					ID:            "first",
					Authenticator: auth,
					LoginPath:     "/shared",
					CallbackPath:  "/first/callback",
				},
				{
					ID:            "second",
					Authenticator: auth,
					LoginPath:     "/second",
					CallbackPath:  "/shared",
				},
			},
			path: "/shared",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := NewServer(WithOAuthProviders(test.providers...))
			require.Error(t, err)
			assert.ErrorContains(t, err, "OAuth route")
			assert.ErrorContains(t, err, test.path)
		})
	}
}

func TestAuthenticationMethodIDsAreSafeAndUnique(t *testing.T) {
	auth := &unsafeTestAuthenticator{}
	for _, id := range []string{"../..", "nested/provider", ".", " provider"} {
		_, err := NewServer(WithOAuthProviders(OAuthProviderConfig{ID: id, Authenticator: auth}))
		assert.ErrorContains(t, err, "one safe path segment", id)
	}

	_, err := NewServer(WithOAuthProviders(
		OAuthProviderConfig{ID: "duplicate", Authenticator: auth},
		OAuthProviderConfig{ID: "duplicate", Authenticator: auth},
	))
	assert.ErrorContains(t, err, `authentication method ID "duplicate" is used by both`)

	_, err = NewServer(
		WithEmailAuthenticator(&omail.Authenticator{}),
		func(o *options) error {
			o.redirectMethods = append(o.redirectMethods, redirectAuthMethod{ID: DefaultEmailMethodID})
			return nil
		},
	)
	assert.ErrorContains(t, err, `authentication method ID "email" is used by both`)
}

func TestOAuthCallbackRejectsUnsupportedAuthenticatorWithoutPerformAuth(t *testing.T) {
	server, err := NewServer()
	require.NoError(t, err)
	auth := &unsafeTestAuthenticator{}
	rr := httptest.NewRecorder()

	server.oauthAuthHandler(auth)(rr, httptest.NewRequest("GET", "/callback", nil))

	assert.False(t, auth.called)
	assert.Equal(t, http.StatusInternalServerError, rr.Code)
	assert.Empty(t, rr.Result().Cookies())
}

func TestOAuthCallbackRejectsIncompleteSingleProviderAuth(t *testing.T) {
	tokenServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-www-form-urlencoded")
		_, _ = io.WriteString(w, "access_token=test-token&token_type=Bearer")
	}))
	t.Cleanup(tokenServer.Close)
	auth := newTestOAuthAuthenticator(t, "incomplete-callback", "https://example.com/callback", tokenServer.URL, oauth.Identity{
		Id:       "email:incomplete@example.com",
		Username: "incomplete",
	})
	server, err := NewServer()
	require.NoError(t, err)
	loginRR := httptest.NewRecorder()
	require.NoError(t, auth.PerformLogin(loginRR, httptest.NewRequest("GET", "/login", nil)))
	location, err := url.Parse(loginRR.Header().Get("Location"))
	require.NoError(t, err)
	state := location.Query().Get("state")
	require.NotEmpty(t, state, location.String())

	callbackReq := httptest.NewRequest("GET", "/callback?code=ok&state="+url.QueryEscape(state), nil)
	for _, cookie := range loginRR.Result().Cookies() {
		callbackReq.AddCookie(cookie)
	}
	callbackRR := httptest.NewRecorder()
	server.oauthAuthHandler(auth)(callbackRR, callbackReq)

	assert.Equal(t, http.StatusInternalServerError, callbackRR.Code)
	cookie := responseCookie(callbackRR, auth.CredentialsCookieName())
	assert.False(t, cookie != nil && cookie.Value != "" && cookie.MaxAge >= 0)
}

func TestOAuthCallbackDoesNotSetMultiOauthCookieBeforeAuthorization(t *testing.T) {
	callbackPath := "/login/oauth/test/callback"
	auth, mux := newTestOAuthMux(t, "blocked@example.com", []string{"allowed@example.com"}, callbackPath)

	callbackRR := performOAuthCallback(t, mux, "/login/oauth/test?target=/app", callbackPath)

	assert.Equal(t, http.StatusForbidden, callbackRR.Code)
	cookie := responseCookie(callbackRR, auth.CredentialsCookieName())
	assert.False(t, cookie != nil && cookie.Value != "" && cookie.MaxAge >= 0)
}

func TestOAuthCallbackSetsMultiOauthCookieAfterAuthorization(t *testing.T) {
	callbackPath := "/login/oauth/test/callback"
	auth, mux := newTestOAuthMux(t, "allowed@example.com", []string{"allowed@example.com"}, callbackPath)

	callbackRR := performOAuthCallback(t, mux, "/login/oauth/test?target=/app", callbackPath)

	require.Equal(t, http.StatusTemporaryRedirect, callbackRR.Code)
	cookie := responseCookie(callbackRR, auth.CredentialsCookieName())
	require.NotNil(t, cookie, callbackRR.Result().Cookies())
	require.NotEmpty(t, cookie.Value)
	assert.True(t, cookie.HttpOnly)
	credsReq := httptest.NewRequest("GET", "/", nil)
	credsReq.AddCookie(cookie)
	creds, _, err := auth.GetCredentialsFromRequest(credsReq)
	require.NoError(t, err)
	assert.Equal(t, "allowed@example.com", identityEmail(creds.Identity))
}

func TestOAuthCallbackReportsAuthorizationUnavailability(t *testing.T) {
	callbackPath := "/login/oauth/test/callback"
	auth, mux := newTestOAuthMuxWithAuthorizer(
		t,
		"allowed@example.com",
		authorization.AuthorizerFunc(func(context.Context, oauth.Identity) error {
			return errors.New("database unavailable")
		}),
		callbackPath,
	)

	callbackRR := performOAuthCallback(t, mux, "/login/oauth/test?target=/app", callbackPath)

	assert.Equal(t, http.StatusServiceUnavailable, callbackRR.Code)
	cookie := responseCookie(callbackRR, auth.CredentialsCookieName())
	assert.False(t, cookie != nil && cookie.Value != "" && cookie.MaxAge >= 0)
}

func TestOAuthStateCookieCoversAndIsClearedAtCustomCallback(t *testing.T) {
	const (
		loginPath    = "/oauth/start/provider"
		callbackPath = "/callbacks/provider"
	)
	tokenServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-www-form-urlencoded")
		_, _ = io.WriteString(w, "access_token=test-token&token_type=Bearer")
	}))
	t.Cleanup(tokenServer.Close)

	auth := newTestOAuthAuthenticator(
		t,
		"custom-routes",
		"https://example.com"+callbackPath,
		tokenServer.URL,
		identityForEmail("allowed@example.com"),
	)
	server, err := NewServer(
		WithOAuthProviders(OAuthProviderConfig{
			ID:            "provider",
			Authenticator: auth,
			LoginPath:     loginPath,
			CallbackPath:  callbackPath,
		}),
		WithCookieOptions(
			kcookie.WithPath("/session"),
			kcookie.WithSecure(true),
			kcookie.WithSameSite(http.SameSiteLaxMode),
		),
	)
	require.NoError(t, err)
	mux := http.NewServeMux()
	require.NoError(t, server.RegisterOAuthRoutes(mux))

	loginRR := httptest.NewRecorder()
	mux.ServeHTTP(loginRR, httptest.NewRequest(http.MethodGet, loginPath+"?target=/after", nil))
	require.Equal(t, http.StatusTemporaryRedirect, loginRR.Code)
	loginCookies := loginRR.Result().Cookies()
	require.Len(t, loginCookies, 1)
	stateCookie := loginCookies[0]
	assert.Equal(t, callbackPath, stateCookie.Path)
	assert.Empty(t, stateCookie.Domain)
	assert.True(t, stateCookie.HttpOnly)
	assert.True(t, stateCookie.Secure)
	assert.Equal(t, http.SameSiteLaxMode, stateCookie.SameSite)
	assert.Positive(t, stateCookie.MaxAge)

	location, err := url.Parse(loginRR.Header().Get("Location"))
	require.NoError(t, err)
	state := location.Query().Get("state")
	require.NotEmpty(t, state)
	callbackReq := httptest.NewRequest(
		http.MethodGet,
		callbackPath+"?code=ok&state="+url.QueryEscape(state),
		nil,
	)
	callbackReq.AddCookie(stateCookie)
	callbackRR := httptest.NewRecorder()
	mux.ServeHTTP(callbackRR, callbackReq)

	require.Equal(t, http.StatusTemporaryRedirect, callbackRR.Code)
	assert.Equal(t, "/after", callbackRR.Header().Get("Location"))
	expiredState := responseCookie(callbackRR, stateCookie.Name)
	require.NotNil(t, expiredState)
	assert.Equal(t, callbackPath, expiredState.Path)
	assert.Empty(t, expiredState.Domain)
	assert.True(t, expiredState.HttpOnly)
	assert.True(t, expiredState.Secure)
	assert.Equal(t, http.SameSiteLaxMode, expiredState.SameSite)
	assert.Equal(t, -1, expiredState.MaxAge)
	assert.Empty(t, expiredState.Value)
}

type unsafeTestAuthenticator struct {
	called bool
}

func (a *unsafeTestAuthenticator) PerformLogin(http.ResponseWriter, *http.Request, ...oauth.LoginModifier) error {
	return nil
}

func (a *unsafeTestAuthenticator) PerformAuth(w http.ResponseWriter, _ *http.Request, _ ...kcookie.Modifier) (oauth.AuthData, error) {
	a.called = true
	http.SetCookie(w, &http.Cookie{Name: "credentials", Value: "unsafe"})
	return oauth.AuthData{Creds: &oauth.CredentialsCookie{
		Identity: identityForEmail("blocked@example.com"),
		Token:    oauth2.Token{AccessToken: "unsafe"},
	}}, nil
}

func (a *unsafeTestAuthenticator) GetCredentialsFromRequest(*http.Request) (*oauth.CredentialsCookie, string, error) {
	return nil, "", oauth.ErrorNotAuthenticated
}

type staticVerifier struct {
	identity oauth.Identity
}

func (v staticVerifier) Scopes() []string {
	return []string{"email"}
}

func (v staticVerifier) Verify(logger.Logger, *oauth.Identity, *oauth2.Token) (*oauth.Identity, error) {
	identity := v.identity
	return &identity, nil
}

func newTestOAuthAuthenticator(t *testing.T, prefix, callbackURL, tokenURL string, identity oauth.Identity) *oauth.Authenticator {
	t.Helper()
	rng := rand.New(rand.NewSource(1))
	symmetricKey, err := token.GenerateSymmetricKey(rng, 0)
	require.NoError(t, err)
	verifyKey, signKey, err := token.GenerateSigningKey(rng)
	require.NoError(t, err)
	auth, err := oauth.New(
		rng,
		oauth.WithCookiePrefix(prefix),
		oauth.WithTargetURL(callbackURL),
		oauth.WithEndpoint(oauth2.Endpoint{
			AuthURL:  "https://provider.example/auth",
			TokenURL: tokenURL,
		}),
		oauth.WithSecrets("client", "secret"),
		oauth.WithSymmetricOptions(token.UseSymmetricKey(symmetricKey)),
		oauth.WithSigningOptions(token.UseSigningKey(signKey), token.UseVerifyingKey(verifyKey)),
		oauth.WithFactory(func(*oauth2.Config) (oauth.Verifier, error) {
			return staticVerifier{identity: identity}, nil
		}),
	)
	require.NoError(t, err)
	return auth
}

func newTestOAuthMux(t *testing.T, email string, allowedEmails []string, callbackPath string) (*oauth.Authenticator, *http.ServeMux) {
	t.Helper()
	rules := make([]string, 0, len(allowedEmails))
	for _, allowed := range allowedEmails {
		rules = append(rules, "+email:"+allowed)
	}
	policy, err := authorization.Compile(authorization.WithConfig(authorization.PolicyConfig{Rules: rules}))
	require.NoError(t, err)
	return newTestOAuthMuxWithAuthorizer(t, email, policy, callbackPath)
}

func newTestOAuthMuxWithAuthorizer(
	t *testing.T,
	email string,
	authorizer authorization.Authorizer,
	callbackPath string,
) (*oauth.Authenticator, *http.ServeMux) {
	t.Helper()
	tokenServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-www-form-urlencoded")
		_, _ = io.WriteString(w, "access_token=test-token&token_type=Bearer")
	}))
	t.Cleanup(tokenServer.Close)

	auth := newTestOAuthAuthenticator(t, "multi-callback", "https://example.com"+callbackPath, tokenServer.URL, identityForEmail(email))
	server, err := NewServer(
		WithOAuthProviders(OAuthProviderConfig{
			ID:            "test",
			Authenticator: oauth.NewMultiOAuth(auth),
		}),
		WithAuthorizer(authorizer),
	)
	require.NoError(t, err)
	mux := http.NewServeMux()
	require.NoError(t, server.RegisterOAuthRoutes(mux))
	return auth, mux
}

func performOAuthCallback(t *testing.T, mux *http.ServeMux, loginPath, callbackPath string) *httptest.ResponseRecorder {
	t.Helper()
	loginRR := httptest.NewRecorder()
	mux.ServeHTTP(loginRR, httptest.NewRequest("GET", loginPath, nil))
	require.Equal(t, http.StatusTemporaryRedirect, loginRR.Code)
	location, err := url.Parse(loginRR.Header().Get("Location"))
	require.NoError(t, err)
	state := location.Query().Get("state")
	require.NotEmpty(t, state, location.String())

	callbackReq := httptest.NewRequest("GET", callbackPath+"?code=ok&state="+url.QueryEscape(state), nil)
	for _, cookie := range loginRR.Result().Cookies() {
		callbackReq.AddCookie(cookie)
	}
	callbackRR := httptest.NewRecorder()
	mux.ServeHTTP(callbackRR, callbackReq)
	return callbackRR
}

func responseCookie(rr *httptest.ResponseRecorder, name string) *http.Cookie {
	for _, cookie := range rr.Result().Cookies() {
		if cookie.Name == name {
			return cookie
		}
	}
	return nil
}

type recordingServerTransportStream struct {
	header metadata.MD
}

func (*recordingServerTransportStream) Method() string {
	return authpb.AuthService_ValidateToken_FullMethodName
}

func (s *recordingServerTransportStream) SetHeader(md metadata.MD) error {
	s.header = metadata.Join(s.header, md)
	return nil
}

func (s *recordingServerTransportStream) SendHeader(md metadata.MD) error {
	return s.SetHeader(md)
}

func (*recordingServerTransportStream) SetTrailer(metadata.MD) error {
	return nil
}
