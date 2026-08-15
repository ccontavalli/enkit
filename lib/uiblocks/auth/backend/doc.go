// Package authbackend provides reusable authentication and authorization RPCs,
// HTTP OAuth routes, and credential-cookie handling for UI applications.
//
// # Command-line configuration
//
// [Flags] can construct a complete server with any combination of the built-in
// email, Google, GitHub, and external redirect methods:
//
//	flags := DefaultFlags().Register(flagSet, "auth-")
//	server, err := NewServer(WithFlags(flags))
//
// The auth-method flag is repeatable. OAuth callback URLs are derived from
// auth-public-url and the registered provider routes. Email links use
// auth-email-callback-url, or auth-public-url when no separate UI callback is
// configured. WithFlags also applies target, cookie, and cooldown policy.
// Identity restrictions are supplied separately with [WithAuthorizer]; an
// omitted authorizer accepts any identity produced by a configured method.
// The shared authorization package can provide a static ordered policy:
//
//	policy, err := authorization.Compile(authorization.WithConfig(
//		authorization.PolicyConfig{Rules: []string{
//			"-email:former-employee@example.com",
//			"&domain:example.com",
//			"+group:engineering",
//		}},
//	))
//	server, err := NewServer(WithFlags(flags), WithAuthorizer(policy))
//
// [WithAuthorizer] accepts the authorization.Authorizer interface, so callers
// may instead consult a database or another service. An authorizer returns nil
// to allow, authorization.ErrDenied for a conclusive denial, and another error
// when it could not determine an answer. The server exposes those outcomes as
// success, PermissionDenied, and Unavailable respectively.
//
// # Alternative login methods
//
// A server may expose several independent login methods:
//
//	server, err := NewServer(
//		WithEmailAuthenticator(emailAuth),
//		WithOAuthProviders(
//			OAuthProviderConfig{ID: "google", Authenticator: googleAuth},
//			OAuthProviderConfig{ID: "github", Authenticator: githubAuth},
//		),
//	)
//
// Email, Google, and GitHub are alternatives in this example. A user chooses one
// method, and that method issues its own credential cookie. The server registers
// each issuer's extractor so GetProfile and Logout can accept any one of those
// cookies. Multiple extractors therefore implement OR semantics; they do not
// combine identities.
//
// # Chained authentication
//
// An OAuthProviderConfig may instead contain an oauth.MultiOauth:
//
//	chained := oauth.NewMultiOAuth(requiredAuth, supplementaryAuth)
//	server, err := NewServer(WithOAuthProviders(
//		OAuthProviderConfig{ID: "company", Authenticator: chained},
//	))
//
// This is one login method containing several sequential authentication steps.
// Every supplementary authenticator runs before requiredAuth. Only requiredAuth
// issues the final credential cookie; supplementary identities are returned in
// oauth.AuthData.Identities.
//
// [WithRedirector] adds another alternative login method backed by an external
// authentication service. [WithExtractors] only adds accepted cookie formats; it
// does not expose a login method.
//
// Custom token validators that return
// [TokenValidation.IssueCredentialsCookie] must configure
// [WithCredentialIssuer]. The issuer remains server-owned and is automatically
// registered as an accepted credential extractor.
//
// # Identity enrichment
//
// [WithAuthDataProcessor] may enrich a successful login with groups or other
// application facts before credentials are issued. The processor runs before
// final authorization. If it changes the redirect target, the target is
// validated again; if it changes the identity, [WithAuthorizer] evaluates that
// final identity. Ordinary processor failures are treated as temporary service
// failures. A processor may return an explicit gRPC status when it needs a more
// specific result.
package authbackend
