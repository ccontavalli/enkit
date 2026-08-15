package authbackend

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/ccontavalli/enkit/lib/kflags"
	"github.com/ccontavalli/enkit/lib/khttp/kcookie"
	"github.com/ccontavalli/enkit/lib/oauth"
	"github.com/ccontavalli/enkit/lib/oauth/omail"
	"github.com/ccontavalli/enkit/lib/oauth/providers"
	"github.com/ccontavalli/enkit/lib/srand"
	"github.com/pelletier/go-toml"
)

const (
	AuthMethodEmail    = "email"
	AuthMethodGoogle   = "google"
	AuthMethodGitHub   = "github"
	AuthMethodRedirect = "redirect"
)

// Flags configures a complete auth backend from command-line flags. Method is
// repeatable and accepts email, google, github, and redirect.
type Flags struct {
	Methods []string `json:"methods,omitempty" yaml:"methods,omitempty" toml:"methods,omitempty"`

	PublicURL            string        `json:"publicurl,omitempty" yaml:"publicurl,omitempty" toml:"publicurl,omitempty"`
	EmailCallbackURL     string        `json:"emailcallbackurl,omitempty" yaml:"emailcallbackurl,omitempty" toml:"emailcallbackurl,omitempty"`
	OAuthBasePath        string        `json:"oauthbasepath,omitempty" yaml:"oauthbasepath,omitempty" toml:"oauthbasepath,omitempty"`
	DefaultTarget        string        `json:"defaulttarget,omitempty" yaml:"defaulttarget,omitempty" toml:"defaulttarget,omitempty"`
	AllowRelativeTargets bool          `json:"allowrelativetargets" yaml:"allowrelativetargets" toml:"allowrelativetargets"`
	AllowedTargetRegexps []string      `json:"allowedtargetregexps,omitempty" yaml:"allowedtargetregexps,omitempty" toml:"allowedtargetregexps,omitempty"`
	EmailResendCooldown  time.Duration `json:"emailresendcooldown,omitempty" yaml:"emailresendcooldown,omitempty" toml:"emailresendcooldown,omitempty"`

	CookieDomain string `json:"cookiedomain,omitempty" yaml:"cookiedomain,omitempty" toml:"cookiedomain,omitempty"`
	CookieSecure bool   `json:"cookiesecure" yaml:"cookiesecure" toml:"cookiesecure"`

	Email  *omail.AuthenticatorFlags `json:"email,omitempty" yaml:"email,omitempty" toml:"email,omitempty"`
	Google *providers.Flags          `json:"google,omitempty" yaml:"google,omitempty" toml:"google,omitempty"`
	GitHub *providers.Flags          `json:"github,omitempty" yaml:"github,omitempty" toml:"github,omitempty"`

	GoogleDisplayName   string                 `json:"googledisplayname,omitempty" yaml:"googledisplayname,omitempty" toml:"googledisplayname,omitempty"`
	GitHubDisplayName   string                 `json:"githubdisplayname,omitempty" yaml:"githubdisplayname,omitempty" toml:"githubdisplayname,omitempty"`
	RedirectID          string                 `json:"redirectid,omitempty" yaml:"redirectid,omitempty" toml:"redirectid,omitempty"`
	RedirectDisplayName string                 `json:"redirectdisplayname,omitempty" yaml:"redirectdisplayname,omitempty" toml:"redirectdisplayname,omitempty"`
	Redirect            *oauth.RedirectorFlags `json:"redirect,omitempty" yaml:"redirect,omitempty" toml:"redirect,omitempty"`
}

type flagsWire Flags

func (f *Flags) UnmarshalJSON(data []byte) error {
	decoded := flagsWire(*DefaultFlags())
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	*f = Flags(decoded)
	return nil
}

func (f *Flags) UnmarshalYAML(unmarshal func(interface{}) error) error {
	decoded := flagsWire(*DefaultFlags())
	if err := unmarshal(&decoded); err != nil {
		return err
	}
	*f = Flags(decoded)
	return nil
}

func (f *Flags) UnmarshalTOML(value interface{}) error {
	values, ok := value.(map[string]interface{})
	if !ok {
		return fmt.Errorf("auth flags must be a TOML table, got %T", value)
	}
	tree, err := toml.TreeFromMap(values)
	if err != nil {
		return err
	}
	decoded := flagsWire(*DefaultFlags())
	if err := tree.Unmarshal(&decoded); err != nil {
		return err
	}
	*f = Flags(decoded)
	return nil
}

// DefaultFlags returns auth backend flags with secure, non-enabling defaults.
// At least one method must be selected explicitly.
func DefaultFlags() *Flags {
	email := omail.DefaultAuthenticatorFlags()
	email.BaseCookie = "Email"
	google := providers.DefaultFlags()
	google.Provider = AuthMethodGoogle
	google.BaseCookie = "Google"
	github := providers.DefaultFlags()
	github.Provider = AuthMethodGitHub
	github.BaseCookie = "GitHub"
	redirect := oauth.DefaultRedirectorFlags()
	redirect.BaseCookie = "Redirect"
	return &Flags{
		DefaultTarget:        "/",
		OAuthBasePath:        DefaultOAuthBasePath,
		AllowRelativeTargets: true,
		EmailResendCooldown:  DefaultResendCooldown,
		CookieSecure:         true,
		Email:                email,
		Google:               google,
		GitHub:               github,
		GoogleDisplayName:    "Google",
		GitHubDisplayName:    "GitHub",
		RedirectID:           AuthMethodRedirect,
		RedirectDisplayName:  "Single Sign-On",
		Redirect:             redirect,
	}
}

// Register registers auth backend flags under prefix.
func (f *Flags) Register(set kflags.FlagSet, prefix string) *Flags {
	f.ensureNestedDefaults()
	set.StringArrayVar(&f.Methods, prefix+"method", f.Methods, "Authentication method to enable; repeat for email, google, github, or redirect")
	set.StringVar(&f.PublicURL, prefix+"public-url", f.PublicURL, "Public base URL used to derive OAuth callback URLs")
	set.StringVar(&f.EmailCallbackURL, prefix+"email-callback-url", f.EmailCallbackURL, "Public UI URL that receives email login tokens; defaults to public-url")
	set.StringVar(&f.OAuthBasePath, prefix+"oauth-base-path", f.OAuthBasePath, "HTTP path prefix for OAuth login and callback routes")
	set.StringVar(&f.DefaultTarget, prefix+"default-target", f.DefaultTarget, "Default redirect target after authentication")
	set.BoolVar(&f.AllowRelativeTargets, prefix+"allow-relative-targets", f.AllowRelativeTargets, "Allow relative redirect targets")
	set.StringArrayVar(&f.AllowedTargetRegexps, prefix+"allowed-target-regexp", f.AllowedTargetRegexps, "Allowed absolute or network-path redirect target regexp; repeatable")
	set.DurationVar(&f.EmailResendCooldown, prefix+"email-resend-cooldown", f.EmailResendCooldown, "Minimum delay between login emails sent to the same address; zero disables the cooldown")
	set.StringVar(&f.CookieDomain, prefix+"cookie-domain", f.CookieDomain, "Domain for issued credential cookies")
	set.BoolVar(&f.CookieSecure, prefix+"cookie-secure", f.CookieSecure, "Restrict issued credential cookies to HTTPS")
	set.StringVar(&f.GoogleDisplayName, prefix+"google-display-name", f.GoogleDisplayName, "Display name for Google login")
	set.StringVar(&f.GitHubDisplayName, prefix+"github-display-name", f.GitHubDisplayName, "Display name for GitHub login")
	set.StringVar(&f.RedirectID, prefix+"redirect-id", f.RedirectID, "Stable identifier for the external redirect login method")
	set.StringVar(&f.RedirectDisplayName, prefix+"redirect-display-name", f.RedirectDisplayName, "Display name for the external redirect login method")
	registerEmailMethodFlags(set, prefix+"email-", f.Email)
	registerOAuthMethodFlags(set, prefix+"google-", f.Google, true)
	registerOAuthMethodFlags(set, prefix+"github-", f.GitHub, false)
	f.Redirect.Register(set, prefix+"redirect-")
	return f
}

// WithFlags constructs all selected authentication methods and applies global
// target, cookie, and cooldown policy.
func WithFlags(flags *Flags) Option {
	return func(opts *options) error {
		if flags == nil {
			return kflags.NewUsageErrorf("auth flags are required")
		}
		flags = cloneFlagsWithNestedDefaults(flags)
		methods, err := normalizeAuthMethods(flags.Methods)
		if err != nil {
			return err
		}
		if len(methods) == 0 {
			return kflags.NewUsageErrorf("at least one --auth-method must be specified")
		}
		redirectTargetBase := ""
		for _, method := range methods {
			if method != AuthMethodRedirect {
				continue
			}
			publicURL, err := parsePublicURL(flags.PublicURL, "public")
			if err != nil {
				return err
			}
			redirectTargetBase = publicURL.String()
			break
		}

		targetPolicy, err := targetPolicyFromFlags(flags)
		if err != nil {
			return err
		}
		if flags.EmailResendCooldown < 0 {
			return kflags.NewUsageErrorf("--auth-email-resend-cooldown cannot be negative")
		}
		opts.targetPolicy = targetPolicy
		opts.resendCooldown = flags.EmailResendCooldown
		opts.cookieOptions = cookieModifiersFromFlags(flags)
		var oauthProviders []OAuthProviderConfig
		for _, method := range methods {
			switch method {
			case AuthMethodEmail:
				if flags.Email.TokenLifetime <= 0 {
					return kflags.NewUsageErrorf(
						"--auth-email-token-lifetime must be greater than zero",
					)
				}
				auth, err := emailAuthenticatorFromFlags(flags)
				if err != nil {
					return fmt.Errorf("configure email authentication: %w", err)
				}
				opts.emailAuth = auth
				opts.emailExtractor = auth.Extractor
			case AuthMethodGoogle:
				provider, err := oauthProviderFromFlags(flags, AuthMethodGoogle, flags.Google, flags.GoogleDisplayName)
				if err != nil {
					return fmt.Errorf("configure Google authentication: %w", err)
				}
				oauthProviders = append(oauthProviders, provider)
			case AuthMethodGitHub:
				provider, err := oauthProviderFromFlags(flags, AuthMethodGitHub, flags.GitHub, flags.GitHubDisplayName)
				if err != nil {
					return fmt.Errorf("configure GitHub authentication: %w", err)
				}
				oauthProviders = append(oauthProviders, provider)
			case AuthMethodRedirect:
				if strings.TrimSpace(flags.RedirectID) == "" {
					return kflags.NewUsageErrorf("--auth-redirect-id cannot be empty")
				}
				redirector, err := oauth.NewRedirector(oauth.WithRedirectorFlags(flags.Redirect))
				if err != nil {
					return fmt.Errorf("configure external redirect authentication: %w", err)
				}
				opts.redirectMethods = append(opts.redirectMethods, redirectAuthMethod{
					ID:          flags.RedirectID,
					DisplayName: flags.RedirectDisplayName,
					URL:         redirector.AuthURL.String(),
					TargetParam: DefaultRedirectTargetParam,
					TargetBase:  redirectTargetBase,
				})
				if redirector.Extractor != nil {
					opts.extractors = append(opts.extractors, redirector.Extractor)
				}
			}
		}
		if len(oauthProviders) > 0 {
			normalized := normalizeOAuthOptions(&OAuthOptions{
				BasePath:  flags.OAuthBasePath,
				PublicURL: flags.PublicURL,
				Providers: oauthProviders,
			})
			opts.oauthOptions = normalized
			opts.oauthExtractors = OAuthExtractors(normalized)
		}
		return nil
	}
}

func (f *Flags) ensureNestedDefaults() {
	*f = *cloneFlagsWithNestedDefaults(f)
}

func cloneFlagsWithNestedDefaults(flags *Flags) *Flags {
	defaults := DefaultFlags()
	cloned := *flags
	cloned.Methods = append([]string(nil), flags.Methods...)
	cloned.AllowedTargetRegexps = append(
		[]string(nil),
		flags.AllowedTargetRegexps...,
	)
	if cloned.OAuthBasePath == "" {
		cloned.OAuthBasePath = defaults.OAuthBasePath
	}
	if cloned.DefaultTarget == "" {
		cloned.DefaultTarget = defaults.DefaultTarget
	}
	if cloned.GoogleDisplayName == "" {
		cloned.GoogleDisplayName = defaults.GoogleDisplayName
	}
	if cloned.GitHubDisplayName == "" {
		cloned.GitHubDisplayName = defaults.GitHubDisplayName
	}
	if cloned.RedirectID == "" {
		cloned.RedirectID = defaults.RedirectID
	}
	if cloned.RedirectDisplayName == "" {
		cloned.RedirectDisplayName = defaults.RedirectDisplayName
	}
	cloned.Email = cloneEmailFlags(flags.Email, defaults.Email)
	cloned.Google = cloneProviderFlags(flags.Google, defaults.Google)
	cloned.GitHub = cloneProviderFlags(flags.GitHub, defaults.GitHub)
	cloned.Redirect = cloneRedirectorFlags(flags.Redirect, defaults.Redirect)
	return &cloned
}

func cloneEmailFlags(
	flags, defaults *omail.AuthenticatorFlags,
) *omail.AuthenticatorFlags {
	if flags == nil {
		flags = defaults
	}
	cloned := *flags
	if cloned.SmtpPort == 0 {
		cloned.SmtpPort = defaults.SmtpPort
	}
	if len(cloned.SubjectTemplate) == 0 {
		cloned.SubjectTemplate = defaults.SubjectTemplate
	}
	if len(cloned.BodyHTMLTemplate) == 0 {
		cloned.BodyHTMLTemplate = defaults.BodyHTMLTemplate
	}
	if len(cloned.BodyTextTemplate) == 0 {
		cloned.BodyTextTemplate = defaults.BodyTextTemplate
	}
	if cloned.TokenLifetime == 0 {
		cloned.TokenLifetime = defaults.TokenLifetime
	}
	cloned.SmtpPasswordFile = append([]byte(nil), cloned.SmtpPasswordFile...)
	cloned.SubjectTemplate = append([]byte(nil), cloned.SubjectTemplate...)
	cloned.BodyHTMLTemplate = append([]byte(nil), cloned.BodyHTMLTemplate...)
	cloned.BodyTextTemplate = append([]byte(nil), cloned.BodyTextTemplate...)
	cloned.SymmetricKey = append([]byte(nil), cloned.SymmetricKey...)
	cloned.SigningExtractorFlags = *cloneSigningExtractorFlags(
		&flags.SigningExtractorFlags,
		&defaults.SigningExtractorFlags,
	)
	return &cloned
}

func cloneProviderFlags(
	flags, defaults *providers.Flags,
) *providers.Flags {
	if flags == nil {
		flags = defaults
	}
	cloned := *flags
	cloned.Flags = *cloneOAuthFlags(&flags.Flags, &defaults.Flags)
	if flags.Google == nil {
		google := *defaults.Google
		cloned.Google = &google
	} else {
		google := *flags.Google
		if google.FetchMethod == "" {
			google.FetchMethod = defaults.Google.FetchMethod
		}
		if google.GroupsPolicy == "" {
			google.GroupsPolicy = defaults.Google.GroupsPolicy
		}
		cloned.Google = &google
	}
	if cloned.Provider == "" {
		cloned.Provider = defaults.Provider
	}
	return &cloned
}

func cloneOAuthFlags(flags, defaults *oauth.Flags) *oauth.Flags {
	if flags == nil {
		flags = defaults
	}
	cloned := *flags
	if cloned.AuthTime == 0 {
		cloned.AuthTime = defaults.AuthTime
	}
	cloned.OauthSecretJSON = append([]byte(nil), cloned.OauthSecretJSON...)
	cloned.OAuthFile = append([]byte(nil), cloned.OAuthFile...)
	cloned.SigningExtractorFlags = *cloneSigningExtractorFlags(
		&flags.SigningExtractorFlags,
		&defaults.SigningExtractorFlags,
	)
	return &cloned
}

func cloneSigningExtractorFlags(
	flags, defaults *oauth.SigningExtractorFlags,
) *oauth.SigningExtractorFlags {
	if flags == nil {
		flags = defaults
	}
	return &oauth.SigningExtractorFlags{
		ExtractorFlags: *cloneExtractorFlags(
			&flags.ExtractorFlags,
			&defaults.ExtractorFlags,
		),
		TokenSigningKey: append([]byte(nil), flags.TokenSigningKey...),
	}
}

func cloneRedirectorFlags(
	flags, defaults *oauth.RedirectorFlags,
) *oauth.RedirectorFlags {
	if flags == nil {
		flags = defaults
	}
	return &oauth.RedirectorFlags{
		ExtractorFlags: *cloneExtractorFlags(
			&flags.ExtractorFlags,
			&defaults.ExtractorFlags,
		),
		AuthURL: flags.AuthURL,
	}
}

func cloneExtractorFlags(
	flags, defaults *oauth.ExtractorFlags,
) *oauth.ExtractorFlags {
	if flags == nil {
		flags = defaults
	}
	cloned := *flags
	if cloned.BaseCookie == "" {
		cloned.BaseCookie = defaults.BaseCookie
	}
	if cloned.LoginTime == 0 {
		cloned.LoginTime = defaults.LoginTime
	}
	if cloned.MaxLoginTime == 0 {
		cloned.MaxLoginTime = defaults.MaxLoginTime
	}
	cloned.SymmetricKey = append([]byte(nil), cloned.SymmetricKey...)
	cloned.TokenVerifyingKey = append(
		[]byte(nil),
		cloned.TokenVerifyingKey...,
	)
	return &cloned
}

func normalizeAuthMethods(values []string) ([]string, error) {
	methods := make([]string, 0, len(values))
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		method := strings.ToLower(strings.TrimSpace(value))
		switch method {
		case AuthMethodEmail, AuthMethodGoogle, AuthMethodGitHub, AuthMethodRedirect:
		default:
			return nil, kflags.NewUsageErrorf("unknown auth method %q; expected email, google, github, or redirect", value)
		}
		if _, ok := seen[method]; ok {
			return nil, kflags.NewUsageErrorf("auth method %q was specified more than once", method)
		}
		seen[method] = struct{}{}
		methods = append(methods, method)
	}
	return methods, nil
}

func emailAuthenticatorFromFlags(flags *Flags) (*omail.Authenticator, error) {
	callback := strings.TrimSpace(flags.EmailCallbackURL)
	if callback == "" {
		callback = strings.TrimSpace(flags.PublicURL)
	}
	callbackURL, err := parsePublicURL(callback, "email callback")
	if err != nil {
		return nil, err
	}
	return omail.NewAuthenticator(
		srand.Default,
		omail.FromAuthenticatorFlags(flags.Email),
		omail.WithEmailerModifiers(omail.WithCallbackURL(callbackURL)),
	)
}

func oauthProviderFromFlags(flags *Flags, id string, providerFlags *providers.Flags, displayName string) (OAuthProviderConfig, error) {
	providerCopy := *providerFlags
	googleFlags := *providerFlags.Google
	providerCopy.Google = &googleFlags
	providerCopy.Provider = id
	publicURL, err := parsePublicURL(flags.PublicURL, "public")
	if err != nil {
		return OAuthProviderConfig{}, err
	}
	oauthOptions := normalizeOAuthOptions(&OAuthOptions{BasePath: flags.OAuthBasePath})
	callbackPath := providerCallbackPath(oauthOptions.BasePath, OAuthProviderConfig{ID: id})
	providerCopy.TargetURL = publicURL.ResolveReference(&url.URL{Path: callbackPath}).String()
	auth, err := oauth.New(srand.Default, providers.WithFlags(&providerCopy))
	if err != nil {
		return OAuthProviderConfig{}, err
	}
	return OAuthProviderConfig{
		ID:            id,
		DisplayName:   displayName,
		Authenticator: auth,
	}, nil
}

func registerOAuthMethodFlags(set kflags.FlagSet, prefix string, flags *providers.Flags, google bool) {
	flags.Flags.Register(set, prefix)
	if google {
		flags.Google.Register(set, prefix)
	}
	set.StringVar(&flags.GroupsKeep, prefix+"groups-keep", flags.GroupsKeep, "Only propagate groups matching this regular expression")
	set.StringVar(&flags.GroupsRename, prefix+"groups-rename", flags.GroupsRename, "Rename propagated groups using this regular expression substitution")
}

func registerEmailMethodFlags(set kflags.FlagSet, prefix string, flags *omail.AuthenticatorFlags) {
	flags.EmailerFlags.Register(set, prefix)
	flags.SigningExtractorFlags.Register(set, prefix)
}

func cookieModifiersFromFlags(flags *Flags) []kcookie.Modifier {
	mods := []kcookie.Modifier{
		kcookie.WithPath("/"),
		kcookie.WithSecure(flags.CookieSecure),
		kcookie.WithSameSite(http.SameSiteLaxMode),
	}
	if domain := strings.TrimSpace(flags.CookieDomain); domain != "" {
		mods = append(mods, kcookie.WithDomain(domain))
	}
	return mods
}

func targetPolicyFromFlags(flags *Flags) (TargetPolicy, error) {
	policy := TargetPolicy{
		DefaultTarget:        strings.TrimSpace(flags.DefaultTarget),
		AllowRelativeTargets: flags.AllowRelativeTargets,
	}
	if policy.DefaultTarget == "" {
		policy.DefaultTarget = "/"
	}
	for _, pattern := range flags.AllowedTargetRegexps {
		pattern = strings.TrimSpace(pattern)
		if pattern == "" {
			continue
		}
		compiled, err := regexp.Compile(pattern)
		if err != nil {
			return TargetPolicy{}, kflags.NewUsageErrorf("invalid --auth-allowed-target-regexp %q: %v", pattern, err)
		}
		policy.AllowedRegexps = append(policy.AllowedRegexps, compiled)
	}
	return policy, nil
}

func parsePublicURL(value, name string) (*url.URL, error) {
	parsed, err := url.Parse(strings.TrimSpace(value))
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return nil, kflags.NewUsageErrorf("valid --auth-%s-url is required", strings.ReplaceAll(name, " ", "-"))
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return nil, kflags.NewUsageErrorf("--auth-%s-url must use http or https", strings.ReplaceAll(name, " ", "-"))
	}
	return parsed, nil
}
