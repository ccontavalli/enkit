package authbackend

import (
	"context"
	"fmt"
	"time"

	"github.com/ccontavalli/enkit/lib/khttp/kcookie"
	"github.com/ccontavalli/enkit/lib/oauth"
	"github.com/ccontavalli/enkit/lib/oauth/authorization"
	"github.com/ccontavalli/enkit/lib/oauth/omail"
)

const (
	DefaultEmailMethodID          = "email"
	DefaultEmailMethodDisplayName = "Email"
	DefaultOAuthBasePath          = "/login/oauth"
	DefaultRedirectTargetParam    = "r"
	DefaultResendCooldown         = 30 * time.Second
)

type EmailSender func(ctx context.Context, email, target, origin string) error

type TokenValidation struct {
	Data     oauth.AuthData
	Kind     string
	Metadata map[string]string
	// IssueCredentialsCookie requires an email authenticator or
	// WithCredentialIssuer.
	IssueCredentialsCookie bool
}

type TokenValidator func(ctx context.Context, token string) (TokenValidation, error)

// AuthDataProcessor may enrich the identity or adjust the return target after
// authentication. NewServer revalidates the resulting target and authorizes
// the resulting identity before issuing credentials. An ordinary processor
// error is reported as temporary unavailability; an explicit gRPC status is
// preserved.
type AuthDataProcessor func(ctx context.Context, data *oauth.AuthData) error

// OAuthProviderConfig exposes one alternative OAuth login method. Authenticator
// may be an *oauth.Authenticator or an *oauth.MultiOauth; MultiOauth represents
// several sequential steps inside this one method.
type OAuthProviderConfig struct {
	ID            string
	DisplayName   string
	Authenticator oauth.IAuthenticator
	LoginPath     string
	CallbackPath  string
	State         interface{}
	LoginMods     []oauth.LoginModifier
}

// OAuthOptions configures the base HTTP path and alternative OAuth providers.
type OAuthOptions struct {
	BasePath  string
	PublicURL string
	Providers []OAuthProviderConfig
}

type redirectAuthMethod struct {
	ID          string
	DisplayName string
	URL         string
	TargetParam string
	TargetBase  string
}

type Option func(*options) error

type options struct {
	emailAuth         *omail.Authenticator
	emailSender       EmailSender
	authorizer        authorization.Authorizer
	targetPolicy      TargetPolicy
	cookieOptions     []kcookie.Modifier
	resendCooldown    time.Duration
	oauthOptions      *OAuthOptions
	redirectMethods   []redirectAuthMethod
	tokenValidators   []TokenValidator
	authDataProcessor AuthDataProcessor
	credentialIssuer  *oauth.Extractor
	emailExtractor    *oauth.Extractor
	oauthExtractors   []*oauth.Extractor
	extractors        []*oauth.Extractor
}

func defaultOptions() *options {
	return &options{
		targetPolicy: TargetPolicy{
			DefaultTarget:        "/",
			AllowRelativeTargets: true,
		},
		cookieOptions:  []kcookie.Modifier{kcookie.WithPath("/")},
		resendCooldown: DefaultResendCooldown,
	}
}

// WithEmailAuthenticator enables email login and registers its final credential
// cookie extractor.
func WithEmailAuthenticator(auth *omail.Authenticator) Option {
	return func(o *options) error {
		o.emailAuth = auth
		o.emailExtractor = nil
		if auth != nil {
			if auth.Extractor != nil {
				o.emailExtractor = auth.Extractor
			}
		}
		return nil
	}
}

func WithEmailSender(sender EmailSender) Option {
	return func(o *options) error {
		o.emailSender = sender
		return nil
	}
}

func WithCookieOptions(mods ...kcookie.Modifier) Option {
	return func(o *options) error {
		o.cookieOptions = append([]kcookie.Modifier(nil), mods...)
		return nil
	}
}

func WithResendCooldown(cooldown time.Duration) Option {
	return func(o *options) error {
		if cooldown < 0 {
			return fmt.Errorf("resend cooldown cannot be negative")
		}
		o.resendCooldown = cooldown
		return nil
	}
}

func WithAuthorizer(authorizer authorization.Authorizer) Option {
	return func(o *options) error {
		o.authorizer = authorizer
		return nil
	}
}

func WithTargetPolicy(policy TargetPolicy) Option {
	return func(o *options) error {
		o.targetPolicy = policy
		return nil
	}
}

// WithOAuthOptions configures alternative OAuth login methods and registers each
// method's final credential cookie extractor.
func WithOAuthOptions(opts OAuthOptions) Option {
	return func(o *options) error {
		normalized := normalizeOAuthOptions(&opts)
		o.oauthOptions = normalized
		o.oauthExtractors = OAuthExtractors(normalized)
		return nil
	}
}

// WithOAuthProviders appends alternative OAuth login methods. A user chooses one
// provider; providers are not chained unless a provider's Authenticator is an
// *oauth.MultiOauth.
func WithOAuthProviders(providers ...OAuthProviderConfig) Option {
	return func(o *options) error {
		if len(providers) == 0 {
			return nil
		}
		current := OAuthOptions{}
		if o.oauthOptions != nil {
			current = *o.oauthOptions
		}
		current.Providers = append(current.Providers, providers...)
		normalized := normalizeOAuthOptions(&current)
		o.oauthOptions = normalized
		o.oauthExtractors = OAuthExtractors(normalized)
		return nil
	}
}

// WithRedirector adds an alternative login method backed by an external
// authentication service and registers the redirector's cookie extractor.
func WithRedirector(id, displayName string, redirector *oauth.Redirector) Option {
	return func(o *options) error {
		if redirector == nil {
			return nil
		}
		o.redirectMethods = append(o.redirectMethods, redirectAuthMethod{
			ID:          id,
			DisplayName: displayName,
			URL:         redirector.AuthURL.String(),
			TargetParam: DefaultRedirectTargetParam,
		})
		if redirector.Extractor != nil {
			o.extractors = append(o.extractors, redirector.Extractor)
		}
		return nil
	}
}

func WithTokenValidators(validators ...TokenValidator) Option {
	return func(o *options) error {
		o.tokenValidators = append(o.tokenValidators, validators...)
		return nil
	}
}

// WithCredentialIssuer configures the signing extractor used when a custom
// token validator requests a credential cookie. The extractor is also
// registered for GetProfile and Logout.
func WithCredentialIssuer(issuer *oauth.Extractor) Option {
	return func(o *options) error {
		if issuer == nil {
			return fmt.Errorf("credential issuer cannot be nil")
		}
		o.credentialIssuer = issuer
		return nil
	}
}

// WithAuthDataProcessor installs the processor run before final authorization.
func WithAuthDataProcessor(processor AuthDataProcessor) Option {
	return func(o *options) error {
		o.authDataProcessor = processor
		return nil
	}
}

// WithExtractors adds accepted credential cookie formats without exposing new
// login methods. GetProfile and Logout accept the first valid configured
// extractor; identities from different cookies are not merged.
func WithExtractors(extractors ...*oauth.Extractor) Option {
	return func(o *options) error {
		o.extractors = append(o.extractors, extractors...)
		return nil
	}
}
