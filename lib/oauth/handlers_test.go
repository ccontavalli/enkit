package oauth

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ccontavalli/enkit/lib/khttp"
	"github.com/ccontavalli/enkit/lib/khttp/kassets"
	"github.com/ccontavalli/enkit/lib/khttp/kcookie"
	"github.com/stretchr/testify/assert"
)

type testCacheAuthenticator struct{}

func (testCacheAuthenticator) PerformLogin(w http.ResponseWriter, r *http.Request, lm ...LoginModifier) error {
	return nil
}

func (testCacheAuthenticator) PerformAuth(w http.ResponseWriter, r *http.Request, mods ...kcookie.Modifier) (AuthData, error) {
	return AuthData{}, nil
}

func (testCacheAuthenticator) GetCredentialsFromRequest(r *http.Request) (*CredentialsCookie, string, error) {
	if r.Header.Get("X-Test-Auth") != "ok" {
		return nil, "", ErrorNotAuthenticated
	}
	return &CredentialsCookie{
		Identity: Identity{
			Id:           "email:user@example.com",
			Username:     "user",
			Organization: "example.com",
		},
	}, "", nil
}

type testInProgressAuthenticator struct{}

func (testInProgressAuthenticator) PerformLogin(http.ResponseWriter, *http.Request, ...LoginModifier) error {
	return nil
}

func (testInProgressAuthenticator) PerformAuth(w http.ResponseWriter, r *http.Request, _ ...kcookie.Modifier) (AuthData, error) {
	http.Redirect(w, r, "/next", http.StatusTemporaryRedirect)
	return AuthData{}, nil
}

func (testInProgressAuthenticator) GetCredentialsFromRequest(*http.Request) (*CredentialsCookie, string, error) {
	return nil, "", ErrorNotAuthenticated
}

func TestMapperMarksProtectedAssetsNoCache(t *testing.T) {
	mux := http.NewServeMux()
	kassets.RegisterAssets(nil, map[string][]byte{
		"app.js": []byte("console.log('ok');"),
	}, "", Mapper(testCacheAuthenticator{}, kassets.BasicMapper(kassets.MuxMapper(mux))))

	req := httptest.NewRequest(http.MethodGet, "/app.js", nil)
	req.Header.Set("X-Test-Auth", "ok")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, kassets.DefaultNoCacheControl, rec.Header().Get("Cache-Control"))
}

func TestAuthHandlersLeaveInProgressResponseUntouched(t *testing.T) {
	fallbackCalled := false
	tests := []struct {
		name    string
		handler khttp.FuncHandler
	}{
		{name: "AuthHandler", handler: AuthHandler(testInProgressAuthenticator{})},
		{name: "MakeAuthHandler", handler: MakeAuthHandler(testInProgressAuthenticator{}, func(w http.ResponseWriter, r *http.Request) {
			fallbackCalled = true
		})},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			fallbackCalled = false
			req := httptest.NewRequest(http.MethodGet, "/callback", nil)
			rec := httptest.NewRecorder()

			test.handler(rec, req)

			assert.Equal(t, http.StatusTemporaryRedirect, rec.Code)
			assert.Equal(t, "/next", rec.Header().Get("Location"))
			assert.False(t, fallbackCalled, "fallback handler ran while authentication was in progress")
		})
	}
}
