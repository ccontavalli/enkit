package oauth

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/ccontavalli/enkit/lib/srand"

	"github.com/ccontavalli/enkit/lib/khttp/kcookie"
	"github.com/ccontavalli/enkit/lib/logger"
	"github.com/ccontavalli/enkit/lib/oauth/cookie"
	"github.com/ccontavalli/enkit/lib/token"
	"golang.org/x/oauth2"
)

type Authenticator struct {
	Extractor

	rng         srand.Rand
	log         logger.Logger
	authEncoder *token.TypeEncoder

	conf *oauth2.Config

	verifiers   []Verifier
	callbackURL *url.URL
	authTime    time.Duration
}

// writeStateCookie emits a state cookie with the library's fixed scope and
// security attributes. Issuance and expiration both use this method so the
// browser selects the same cookie when it is later removed. Leaving Domain
// unset makes the cookie host-only; Path limits it to the configured callback.
func (a *Authenticator) writeStateCookie(
	w http.ResponseWriter,
	cookie http.Cookie,
) {
	path := a.callbackURL.Path
	if path == "" || !strings.HasPrefix(path, "/") {
		path = "/"
	}
	cookie.Name = authEncoder(a.baseCookie)
	cookie.Path = path
	cookie.Secure = strings.EqualFold(a.callbackURL.Scheme, "https")
	cookie.HttpOnly = true
	cookie.SameSite = http.SameSiteLaxMode
	http.SetCookie(w, &cookie)
}

// issueStateCookie stores the encrypted per-login secret in the browser. The
// OAuth state parameter carries the same secret inside its authenticated
// LoginState value. ExtractAuth compares the two copies, binding the provider
// callback to the browser that initiated the login and preventing login CSRF.
// This short-lived state cookie is distinct from the credential cookie issued
// after authentication succeeds.
func (a *Authenticator) issueStateCookie(w http.ResponseWriter, encodedSecret []byte) {
	maxAge := int(math.Ceil(a.authTime.Seconds()))
	a.writeStateCookie(w, http.Cookie{
		Value:   string(encodedSecret),
		Expires: time.Now().Add(a.authTime).UTC(),
		MaxAge:  maxAge,
	})
}

// expireStateCookie removes the browser-binding cookie after its secret has
// matched the callback state.
func (a *Authenticator) expireStateCookie(w http.ResponseWriter) {
	a.writeStateCookie(w, http.Cookie{
		Expires: time.Unix(0, 0).UTC(),
		MaxAge:  -1,
	})
}

// LoginURL computes the URL the user is redirected to to perform login.
//
// After the user authenticates, it is redirected back to URL set as auth handler,
// which verifies the credentials, and creates the authentication cookie.
//
// At this point, either the auth handler returns a page directly (for example, when
// you set up your own handler with MakeAuthHandler), or, if a target parameter is
// set, the user is redirected to the configured target.
//
// State is not used by the auth handler. You can basically pass anything you like
// and have it forwarded to you at the end of the authentication.
//
// Returns: the url to use, a secure token, and nil or an error, in order.
func (a *Authenticator) LoginURL(target string, state interface{}) (string, []byte, error) {
	secret := make([]byte, 16)
	_, err := a.rng.Read(secret)
	if err != nil {
		return "", nil, err
	}
	// This is not necessary. We could just pass the secret to the AuthCodeURL function.
	// But it needs to be escaped. AuthoCookie.Encode will sign it, as well as Encode it. Cannot hurt.
	esecret, err := a.authEncoder.Encode(LoginState{Secret: secret, Target: target, State: state})
	if err != nil {
		return "", nil, err
	}
	url := a.conf.AuthCodeURL(string(esecret))
	///* oauth2.AccessTypeOffline, oauth2.SetAuthURLParam("prompt", "login"), oauth2.SetAuthURLParam("approval_prompt", "force"), oauth2.SetAuthURLParam("max_age", "0") */)
	return url, secret, nil
}

// PerformLogin writes the response to the request to actually perform the login.
// The browser-visible login and callback URLs must share a hostname so that the
// host-only state cookie set here is sent to the callback. This cannot be
// validated from r.Host because reverse proxies may rewrite it.
func (a *Authenticator) PerformLogin(w http.ResponseWriter, r *http.Request, lm ...LoginModifier) error {
	options := LoginModifiers(lm).Apply(&LoginOptions{})
	url, secret, err := a.LoginURL(options.Target, options.State)
	if err != nil {
		return err
	}

	authcookie, err := a.authEncoder.Encode(secret)
	if err != nil {
		return err
	}

	a.issueStateCookie(w, authcookie)

	http.Redirect(w, r, url, http.StatusTemporaryRedirect)
	return nil
}

// ExtractAuth validates an OAuth provider callback and returns credentials
// without issuing the final credential cookie. Applications that need to apply
// authorization or credential processing before login should call ExtractAuth,
// then call SetAuthCookie only after those checks succeed.
func (a *Authenticator) ExtractAuth(w http.ResponseWriter, r *http.Request) (AuthData, error) {
	cookie, err := r.Cookie(authEncoder(a.baseCookie))
	if err != nil || cookie == nil {
		return AuthData{}, ErrorNotAuthenticated
	}

	var secretExpected []byte
	if _, err := a.authEncoder.Decode(context.Background(), []byte(cookie.Value), &secretExpected); err != nil {
		return AuthData{}, fmt.Errorf("Cookie decoding failed - %w", err)
	}

	query := r.URL.Query()
	state := query.Get("state")
	var received LoginState
	if _, err := a.authEncoder.Decode(context.Background(), []byte(state), &received); err != nil {
		return AuthData{}, fmt.Errorf("State decoding failed - %w", err)
	}

	if !bytes.Equal(secretExpected, received.Secret) {
		return AuthData{}, fmt.Errorf("Secret did not match")
	}

	a.expireStateCookie(w)
	code := query.Get("code")
	tok, err := a.conf.Exchange(oauth2.NoContext, code)
	if err != nil {
		return AuthData{}, fmt.Errorf("Could not retrieve token - %w", err)
	}
	if !tok.Valid() {
		return AuthData{}, fmt.Errorf("Invalid token retrieved")
	}

	identity := &Identity{}
	for _, verifier := range a.verifiers {
		identity, err = verifier.Verify(a.log, identity, tok)
		if err != nil {
			return AuthData{}, fmt.Errorf("Invalid token - %w", err)
		}
	}
	if identity.Id == "" || identity.Username == "" {
		return AuthData{}, fmt.Errorf("Authentication process succeeded with no credentials")
	}

	creds := CredentialsCookie{Identity: *identity, Token: *tok}
	return AuthData{Creds: &creds, Target: received.Target, State: received.State}, nil
}

// Legacy method for SetCredentialsOnResponse.
func (a *Authenticator) SetAuthCookie(ad AuthData, w http.ResponseWriter, co ...kcookie.Modifier) (AuthData, error) {
	return a.SetCredentialsOnResponse(ad, w, co...)
}

// CredentialsCookie will create an http.Cookie object containing the user credentials.
func (a *Authenticator) CredentialsCookie(value string, co ...kcookie.Modifier) *http.Cookie {
	return cookie.CredentialsCookie(a.baseCookie, value, co...)
}

// PerformAuth validates an OAuth provider callback and issues the credential
// cookie. Use ExtractAuth followed by SetAuthCookie when application checks must
// run before the cookie is written.
func (a *Authenticator) PerformAuth(w http.ResponseWriter, r *http.Request, co ...kcookie.Modifier) (AuthData, error) {
	auth, err := a.ExtractAuth(w, r)
	if err != nil {
		return AuthData{}, err
	}

	auth, err = a.SetAuthCookie(auth, w, co...)
	if err != nil {
		return AuthData{}, err
	}

	return auth, nil
}
