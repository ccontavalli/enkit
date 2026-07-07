package oauth

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ccontavalli/enkit/lib/khttp/kassets"
	"github.com/ccontavalli/enkit/lib/khttp/kcookie"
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

func TestMapperMarksProtectedAssetsNoCache(t *testing.T) {
	mux := http.NewServeMux()
	kassets.RegisterAssets(nil, map[string][]byte{
		"app.js": []byte("console.log('ok');"),
	}, "", Mapper(testCacheAuthenticator{}, kassets.BasicMapper(kassets.MuxMapper(mux))))

	req := httptest.NewRequest(http.MethodGet, "/app.js", nil)
	req.Header.Set("X-Test-Auth", "ok")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	if got := rec.Header().Get("Cache-Control"); got != kassets.DefaultNoCacheControl {
		t.Fatalf("Cache-Control = %q, want %q", got, kassets.DefaultNoCacheControl)
	}
}
