package oauth

import (
	"io"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/ccontavalli/enkit/lib/khttp/kcookie"
	"github.com/ccontavalli/enkit/lib/logger"
	"github.com/ccontavalli/enkit/lib/token"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"
)

type multiTestVerifier struct {
	identity Identity
}

func (v multiTestVerifier) Scopes() []string {
	return []string{"identity"}
}

func (v multiTestVerifier) Verify(logger.Logger, *Identity, *oauth2.Token) (*Identity, error) {
	identity := v.identity
	return &identity, nil
}

func TestMultiOauthPerformAuthReturnsInProgressThenFinalCredentials(t *testing.T) {
	tokenServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-www-form-urlencoded")
		_, _ = io.WriteString(w, "access_token=test-token&token_type=Bearer")
	}))
	t.Cleanup(tokenServer.Close)

	optional := newMultiTestAuthenticator(t, tokenServer.URL, "optional", Identity{
		Id:           "optional-id",
		Username:     "optional",
		Organization: "optional.example",
	}, 1)
	required := newMultiTestAuthenticator(t, tokenServer.URL, "required", Identity{
		Id:           "required-id",
		Username:     "required",
		Organization: "required.example",
	}, 2)
	multi := NewMultiOAuth(rand.New(rand.NewSource(3)), required, optional)
	cookieMods := []kcookie.Modifier{
		kcookie.WithPath("/session"),
		kcookie.WithDomain("app.example"),
		kcookie.WithSecure(true),
	}

	loginReq := httptest.NewRequest(http.MethodGet, "/login", nil)
	loginReq.Host = "app.example"
	loginRec := httptest.NewRecorder()
	require.NoError(t, multi.PerformLogin(
		loginRec,
		loginReq,
		WithTarget("/done"),
		WithState("original-state"),
	))
	assertMultiTestStateCookie(
		t,
		multiTestResponseCookie(loginRec, authEncoder(optional.baseCookie)),
		false,
	)

	optionalReq := multiTestCallbackRequest(t, loginRec.Header().Get("Location"), loginRec.Result().Cookies())
	optionalRec := httptest.NewRecorder()
	data, err := multi.PerformAuth(optionalRec, optionalReq, cookieMods...)
	require.NoError(t, err)
	assert.Nil(t, data.Creds)
	assert.Empty(t, data.Cookie)
	assert.Empty(t, data.Target)
	assert.Nil(t, data.State)
	assert.Empty(t, data.Identities)
	assert.Equal(t, http.StatusTemporaryRedirect, optionalRec.Code)
	assertMultiTestStateCookie(
		t,
		multiTestResponseCookie(optionalRec, authEncoder(optional.baseCookie)),
		true,
	)
	assertMultiTestStateCookie(
		t,
		multiTestResponseCookie(optionalRec, authEncoder(required.baseCookie)),
		false,
	)
	cookie := multiTestResponseCookie(optionalRec, required.CredentialsCookieName())
	assert.True(t, cookie == nil || cookie.Value == "", "credentials cookie set before required authentication: %#v", cookie)

	requiredReq := multiTestCallbackRequest(t, optionalRec.Header().Get("Location"), optionalRec.Result().Cookies())
	requiredRec := httptest.NewRecorder()
	data, err = multi.PerformAuth(requiredRec, requiredReq, cookieMods...)
	require.NoError(t, err)
	assertMultiTestStateCookie(
		t,
		multiTestResponseCookie(requiredRec, authEncoder(required.baseCookie)),
		true,
	)
	require.True(t, data.Complete(), "required PerformAuth returned incomplete data: %#v", data)
	require.NotNil(t, data.Creds)
	assert.Equal(t, "required@required.example", data.Creds.Identity.GlobalName())
	require.Len(t, data.Identities, 1)
	assert.Equal(t, "optional@optional.example", data.Identities[0].GlobalName())
	assert.Equal(t, "/done", data.Target)
	assert.Equal(t, "original-state", data.State)
	cookie = multiTestResponseCookie(requiredRec, required.CredentialsCookieName())
	require.NotNil(t, cookie, "required credentials cookie was not set: %#v", requiredRec.Result().Cookies())
	assert.NotEmpty(t, cookie.Value)
	assert.Equal(t, "/session", cookie.Path)
	assert.Equal(t, "app.example", cookie.Domain)
	assert.True(t, cookie.Secure)
}

func TestMultiOauthInterleavedFlowsKeepTheirOwnTargets(t *testing.T) {
	tokenServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-www-form-urlencoded")
		_, _ = io.WriteString(w, "access_token=test-token&token_type=Bearer")
	}))
	t.Cleanup(tokenServer.Close)

	optional := newMultiTestAuthenticator(t, tokenServer.URL, "optional-interleaved", Identity{
		Id:           "optional-id",
		Username:     "optional",
		Organization: "optional.example",
	}, 4)
	required := newMultiTestAuthenticator(t, tokenServer.URL, "required-interleaved", Identity{
		Id:           "required-id",
		Username:     "required",
		Organization: "required.example",
	}, 5)
	multi := NewMultiOAuth(rand.New(rand.NewSource(6)), required, optional)

	start := func(target, state string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, "/login", nil)
		request.Host = "app.example"
		require.NoError(t, multi.PerformLogin(
			rec,
			request,
			WithTarget(target),
			WithState(state),
		))
		return rec
	}
	firstLogin := start("/first", "first-state")
	secondLogin := start("/second", "second-state")

	continueFlow := func(login *httptest.ResponseRecorder) *httptest.ResponseRecorder {
		req := multiTestCallbackRequest(t, login.Header().Get("Location"), login.Result().Cookies())
		rec := httptest.NewRecorder()
		data, err := multi.ExtractAuth(rec, req)
		require.NoError(t, err)
		assert.Nil(t, data.Creds)
		return rec
	}
	firstRequired := continueFlow(firstLogin)
	secondRequired := continueFlow(secondLogin)

	finishFlow := func(requiredLogin *httptest.ResponseRecorder) AuthData {
		req := multiTestCallbackRequest(
			t,
			requiredLogin.Header().Get("Location"),
			requiredLogin.Result().Cookies(),
		)
		rec := httptest.NewRecorder()
		data, err := multi.ExtractAuth(rec, req)
		require.NoError(t, err)
		require.True(t, data.Complete())
		return data
	}
	firstData := finishFlow(firstRequired)
	secondData := finishFlow(secondRequired)

	assert.Equal(t, "/first", firstData.Target)
	assert.Equal(t, "first-state", firstData.State)
	assert.Equal(t, "/second", secondData.Target)
	assert.Equal(t, "second-state", secondData.State)
}

func TestAuthenticatorDoesNotValidateLoginRequestHost(t *testing.T) {
	tokenServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-www-form-urlencoded")
		_, _ = io.WriteString(w, "access_token=test-token&token_type=Bearer")
	}))
	t.Cleanup(tokenServer.Close)
	auth := newMultiTestAuthenticator(t, tokenServer.URL, "host-check", Identity{
		Id:           "required-id",
		Username:     "required",
		Organization: "required.example",
	}, 7)
	request := httptest.NewRequest(http.MethodGet, "https://other.example/login", nil)

	recorder := httptest.NewRecorder()
	err := auth.PerformLogin(recorder, request)

	require.NoError(t, err)
	assert.Equal(t, http.StatusTemporaryRedirect, recorder.Code)
	assertMultiTestStateCookie(
		t,
		multiTestResponseCookie(recorder, authEncoder(auth.baseCookie)),
		false,
	)
}

func newMultiTestAuthenticator(t *testing.T, tokenURL, prefix string, identity Identity, seed int64) *Authenticator {
	t.Helper()
	rng := rand.New(rand.NewSource(seed))
	symmetricKey, err := token.GenerateSymmetricKey(rng, 0)
	require.NoError(t, err)
	verifyKey, signKey, err := token.GenerateSigningKey(rng)
	require.NoError(t, err)
	auth, err := New(
		rng,
		WithCookiePrefix(prefix),
		WithTargetURL("https://app.example/callback"),
		WithEndpoint(oauth2.Endpoint{
			AuthURL:  "https://provider.example/authorize/" + prefix,
			TokenURL: tokenURL,
		}),
		WithSecrets("client", "secret"),
		WithSymmetricOptions(token.UseSymmetricKey(symmetricKey)),
		WithSigningOptions(token.UseSigningKey(signKey), token.UseVerifyingKey(verifyKey)),
		WithFactory(func(*oauth2.Config) (Verifier, error) {
			return multiTestVerifier{identity: identity}, nil
		}),
	)
	require.NoError(t, err)
	return auth
}

func multiTestCallbackRequest(t *testing.T, location string, cookies []*http.Cookie) *http.Request {
	t.Helper()
	redirect, err := url.Parse(location)
	require.NoError(t, err)
	state := redirect.Query().Get("state")
	require.NotEmpty(t, state, "redirect has no state: %s", location)
	req := httptest.NewRequest(http.MethodGet, "https://app.example/callback?code=ok&state="+url.QueryEscape(state), nil)
	for _, cookie := range cookies {
		req.AddCookie(cookie)
	}
	return req
}

func multiTestResponseCookie(rec *httptest.ResponseRecorder, name string) *http.Cookie {
	for _, cookie := range rec.Result().Cookies() {
		if cookie.Name == name {
			return cookie
		}
	}
	return nil
}

func assertMultiTestStateCookie(t *testing.T, cookie *http.Cookie, expired bool) {
	t.Helper()
	require.NotNil(t, cookie)
	assert.Equal(t, "/callback", cookie.Path)
	assert.Empty(t, cookie.Domain)
	assert.True(t, cookie.Secure)
	assert.True(t, cookie.HttpOnly)
	assert.Equal(t, http.SameSiteLaxMode, cookie.SameSite)
	if expired {
		assert.Empty(t, cookie.Value)
		assert.Equal(t, -1, cookie.MaxAge)
	} else {
		assert.NotEmpty(t, cookie.Value)
		assert.Positive(t, cookie.MaxAge)
	}
}
