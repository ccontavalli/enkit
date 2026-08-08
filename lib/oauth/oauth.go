// Package oauth provides OAuth login flows and encrypted credential cookies for
// HTTP and gRPC services.
//
// # Authentication objects
//
// An [Extractor] validates an existing credential cookie. It is useful for APIs
// that accept authenticated requests but do not initiate login.
//
// A [Redirector] validates a credential cookie issued by a separate authentication
// service and can redirect an unauthenticated user to that service.
//
// An [Authenticator] implements a complete OAuth provider flow: [LoginHandler]
// starts login, the provider redirects back to [AuthHandler], and the authenticator
// exchanges and verifies the provider token before issuing a credential cookie.
//
// A typical HTTP setup is:
//
//	authenticator, err := New(rng, providerOptions...)
//	if err != nil {
//		return err
//	}
//	mux.HandleFunc("/login", LoginHandler(authenticator))
//	mux.HandleFunc("/auth/callback", AuthHandler(authenticator))
//	mux.HandleFunc("/private", WithCredentialsOrRedirect(authenticator, privateHandler, "/login"))
//
// Authenticated handlers retrieve credentials with [GetCredentials].
//
// # Callback contract
//
// [IAuthenticator.PerformAuth] has three outcomes:
//
//   - A non-nil error means authentication failed.
//   - A nil error and nil [AuthData.Creds] means authentication is still in
//     progress and the response has already been written, normally as a redirect.
//   - A nil error and non-nil [AuthData.Creds] means the terminal authentication
//     step returned credentials.
//
// Callers must return without writing another response for the in-progress result.
// [AuthHandler] and [MakeAuthHandler] implement this contract.
//
// [Authenticator.ExtractAuth] and [MultiOauth.ExtractAuth] validate callbacks
// without issuing the final credential cookie. This is useful when an application
// must authorize or process credentials before calling
// [Authenticator.SetAuthCookie]. [IAuthenticator.PerformAuth] is the convenience
// operation that extracts terminal credentials and issues the cookie.
//
// OAuth state cookies are internal to [Authenticator]. They are host-only,
// scoped to the configured callback path, and expire with the authentication
// attempt. Cookie modifiers passed to PerformAuth apply only to the final
// credential cookie. The browser-visible login URL and configured callback URL
// must therefore share a hostname. The library deliberately does not compare
// the callback host with request Host headers, which reverse proxies may rewrite.
//
// # Alternative authenticators and MultiOauth
//
// Configuring several independent authenticators gives a user alternative login
// methods. The user selects one provider, that provider issues its own credential
// cookie, and an API may accept a valid cookie from any configured issuer. Provider
// selection and routing are application concerns; the auth UI backend in
// lib/uiblocks/auth/backend supplies this configuration model.
//
// [MultiOauth] is different: it represents one chained login. It runs every
// configured supplementary authenticator in sequence and then runs the required
// authenticator. The required authenticator supplies [AuthData.Creds] and issues
// the final credential cookie. Supplementary identities are returned in
// [AuthData.Identities]; they do not issue independent session cookies.
package oauth
