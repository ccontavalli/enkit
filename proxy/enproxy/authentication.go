package enproxy

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	pathpkg "path"
	"sort"
	"strings"
	"sync/atomic"

	"github.com/ccontavalli/enkit/lib/oauth"
	"github.com/ccontavalli/enkit/lib/oauth/authorization"
	ocookie "github.com/ccontavalli/enkit/lib/oauth/cookie"
	"github.com/ccontavalli/enkit/lib/oauth/providers"
	authbackend "github.com/ccontavalli/enkit/lib/uiblocks/auth/backend"
	"github.com/ccontavalli/enkit/proxy/httpp"
	"github.com/ccontavalli/enkit/proxy/utils"
)

// AuthenticationModule defines one credential issuer accepted by protected
// routes. Hosted serves the reusable enkit login backend and UI. External
// redirects directly to an existing authentication service.
type AuthenticationModule struct {
	Hosted   *authbackend.Flags     `json:"hosted,omitempty" yaml:"hosted,omitempty" toml:"hosted,omitempty"`
	External *oauth.RedirectorFlags `json:"external,omitempty" yaml:"external,omitempty" toml:"external,omitempty"`
	// Policy references a shared named identity policy.
	Policy string `json:"policy,omitempty" yaml:"policy,omitempty" toml:"policy,omitempty"`
	// Authorized is a fail-closed inline identity policy. It is mutually
	// exclusive with Policy.
	Authorized []string `json:"authorized,omitempty" yaml:"authorized,omitempty" toml:"authorized,omitempty"`
}

type hostedAuthentication struct {
	server        *authbackend.Server
	publicURL     *url.URL
	oauthBasePath string
}

type authenticationInstance struct {
	key          string
	authenticate oauth.Authenticate
	cookieNames  []string
	hosted       *hostedAuthentication
	authorizer   *replaceableAuthorizer
}

type authenticationAuthorizationError struct {
	err error
}

func (err *authenticationAuthorizationError) Error() string {
	return err.err.Error()
}

func (err *authenticationAuthorizationError) Unwrap() error {
	return err.err
}

func wrapAuthenticationAuthorizationError(err error) error {
	if err == nil {
		return nil
	}
	return &authenticationAuthorizationError{err: err}
}

type authorizerValue struct {
	authorizer authorization.Authorizer
}

type replaceableAuthorizer struct {
	value atomic.Pointer[authorizerValue]
}

type authorizerReplacement struct {
	target *replaceableAuthorizer
	next   authorization.Authorizer
}

func (replacement authorizerReplacement) commit() {
	replacement.target.Replace(replacement.next)
}

func newReplaceableAuthorizer(authorizer authorization.Authorizer) *replaceableAuthorizer {
	replaceable := &replaceableAuthorizer{}
	replaceable.Replace(authorizer)
	return replaceable
}

func (authorizer *replaceableAuthorizer) Replace(next authorization.Authorizer) {
	if authorizer == nil {
		return
	}
	authorizer.value.Store(&authorizerValue{authorizer: next})
}

func (authorizer *replaceableAuthorizer) Authorize(ctx context.Context, identity oauth.Identity) error {
	if authorizer == nil {
		return nil
	}
	current := authorizer.value.Load()
	if current == nil || current.authorizer == nil {
		return nil
	}
	return current.authorizer.Authorize(ctx, identity)
}

type authenticationCookieScope struct {
	name     string
	domain   string
	hostOnly bool
	unknown  bool
}

func authenticationModuleKey(module AuthenticationModule) (string, error) {
	copy := module
	copy.Policy = ""
	copy.Authorized = nil
	return jsonKey(copy)
}

func validateAuthenticationModule(name string, module AuthenticationModule, registrations []authorization.Modifier) error {
	if err := validateModuleName("authentication", name); err != nil {
		return err
	}
	if name == string(httpp.MappingPublic) || name == "required" {
		return fmt.Errorf("authentication module name %q is reserved", name)
	}
	count := 0
	if module.Hosted != nil {
		count++
	}
	if module.External != nil {
		count++
	}
	if count != 1 {
		return fmt.Errorf("authentication module %q must define exactly one of hosted or external", name)
	}
	if strings.TrimSpace(module.Policy) != "" && len(module.Authorized) > 0 {
		return fmt.Errorf("authentication module %q cannot define both policy and authorized", name)
	}
	if len(module.Authorized) > 0 {
		if _, err := compilePolicy(authorization.PolicyConfig{Rules: module.Authorized}, registrations); err != nil {
			return fmt.Errorf("authentication module %q authorized: %w", name, err)
		}
	}
	return nil
}

func buildAuthenticationInstance(
	module AuthenticationModule,
	authorizer authorization.Authorizer,
	key string,
) (*authenticationInstance, error) {
	var err error
	if key == "" {
		key, err = authenticationModuleKey(module)
	}
	if err != nil {
		return nil, err
	}
	replaceable := newReplaceableAuthorizer(authorizer)
	if module.Hosted != nil {
		flags := cloneAuthBackendFlags(module.Hosted)
		publicURL, err := url.Parse(strings.TrimSpace(flags.PublicURL))
		if err != nil || publicURL.Scheme == "" || publicURL.Host == "" {
			return nil, fmt.Errorf("hosted authentication requires a valid publicurl")
		}
		if publicURL.Scheme != "http" && publicURL.Scheme != "https" {
			return nil, fmt.Errorf("hosted authentication publicurl must use http or https")
		}
		if strings.TrimSpace(flags.OAuthBasePath) == "" ||
			flags.OAuthBasePath == authbackend.DefaultOAuthBasePath {
			flags.OAuthBasePath = pathJoin(authenticationBasePath(publicURL.Path), "oauth")
		}
		basePath := authenticationBasePath(publicURL.Path)
		oauthBasePath := controlBasePath(flags.OAuthBasePath)
		if basePath != "/" &&
			oauthBasePath != basePath &&
			!strings.HasPrefix(oauthBasePath, ensureTrailingSlash(basePath)) {
			return nil, fmt.Errorf("hosted authentication oauthbasepath must be within publicurl path")
		}

		options := []authbackend.Option{authbackend.WithFlags(flags)}
		options = append(options, authbackend.WithAuthorizer(replaceable))
		server, err := authbackend.NewServer(options...)
		if err != nil {
			return nil, err
		}
		extractors := server.Extractors()
		return &authenticationInstance{
			key: key,
			authenticate: authenticateWithExtractors(
				extractors,
				publicURL,
				flags.AllowRelativeTargets,
				replaceable,
			),
			cookieNames: extractorCookieNames(extractors),
			authorizer:  replaceable,
			hosted: &hostedAuthentication{
				server:        server,
				publicURL:     publicURL,
				oauthBasePath: oauthBasePath,
			},
		}, nil
	}

	external := *module.External
	redirector, err := oauth.NewRedirector(oauth.WithRedirectorFlags(&external))
	if err != nil {
		return nil, err
	}
	return &authenticationInstance{
		key:          key,
		authenticate: authenticateWithAuthorizer(redirector.Authenticate, replaceable),
		cookieNames:  []string{redirector.CredentialsCookieName()},
		authorizer:   replaceable,
	}, nil
}

// normalizeAuthenticationModules applies enproxy configuration defaults without
// making lib/oauth's programmatic Flags API responsible for config decoding.
func normalizeAuthenticationModules(
	modules map[string]AuthenticationModule,
) map[string]AuthenticationModule {
	if modules == nil {
		return nil
	}
	normalized := make(map[string]AuthenticationModule, len(modules))
	externalDefaults := oauth.DefaultRedirectorFlags()
	for name, module := range modules {
		if module.External != nil {
			external := *module.External
			if external.LoginTime == 0 {
				external.LoginTime = externalDefaults.LoginTime
			}
			if external.MaxLoginTime == 0 {
				external.MaxLoginTime = externalDefaults.MaxLoginTime
			}
			external.SymmetricKey = append([]byte(nil), external.SymmetricKey...)
			external.TokenVerifyingKey = append(
				[]byte(nil),
				external.TokenVerifyingKey...,
			)
			module.External = &external
		}
		normalized[name] = module
	}
	return normalized
}

func pathJoin(base, child string) string {
	return strings.TrimSuffix(base, "/") + "/" + strings.TrimPrefix(child, "/")
}

func authenticationBasePath(publicURLPath string) string {
	cleaned := pathpkg.Clean("/" + strings.TrimSpace(publicURLPath))
	if cleaned == "." {
		return "/"
	}
	return cleaned
}

func cloneAuthBackendFlags(flags *authbackend.Flags) *authbackend.Flags {
	if flags == nil {
		return nil
	}
	copy := *flags
	copy.Methods = append([]string(nil), flags.Methods...)
	copy.AllowedTargetRegexps = append([]string(nil), flags.AllowedTargetRegexps...)
	return &copy
}

func authenticateWithExtractors(
	extractors []*oauth.Extractor,
	publicURL *url.URL,
	allowRelativeTargets bool,
	authorizer authorization.Authorizer,
) oauth.Authenticate {
	return func(w http.ResponseWriter, r *http.Request, target *url.URL) (*oauth.CredentialsCookie, error) {
		for _, extractor := range extractors {
			if extractor == nil {
				continue
			}
			creds, _, err := extractor.GetCredentialsFromRequest(r)
			if err == nil && creds != nil {
				if authorizer != nil {
					if err := authorizer.Authorize(r.Context(), creds.Identity); err != nil {
						return nil, wrapAuthenticationAuthorizationError(err)
					}
				}
				return creds, nil
			}
		}

		login := *publicURL
		query := login.Query()
		if target != nil {
			redirectTarget := *target
			if allowRelativeTargets &&
				canonicalHTTPAuthority(redirectTarget.Host, redirectTarget.Scheme) ==
					canonicalHTTPAuthority(publicURL.Host, publicURL.Scheme) {
				redirectTarget.Scheme = ""
				redirectTarget.Host = ""
				redirectTarget.User = nil
			}
			query.Set("target", redirectTarget.String())
		}
		login.RawQuery = query.Encode()
		http.Redirect(w, r, login.String(), http.StatusTemporaryRedirect)
		return nil, nil
	}
}

func authenticateWithAuthorizer(
	authenticate oauth.Authenticate,
	authorizer authorization.Authorizer,
) oauth.Authenticate {
	if authenticate == nil || authorizer == nil {
		return authenticate
	}
	return func(w http.ResponseWriter, r *http.Request, target *url.URL) (*oauth.CredentialsCookie, error) {
		creds, err := authenticate(w, r, target)
		if err != nil || creds == nil {
			return creds, err
		}
		if err := authorizer.Authorize(r.Context(), creds.Identity); err != nil {
			return nil, wrapAuthenticationAuthorizationError(err)
		}
		return creds, nil
	}
}

func canonicalHTTPAuthority(authority, scheme string) string {
	authority = strings.TrimSpace(authority)
	parsed, err := url.Parse("//" + authority)
	if err != nil {
		return strings.TrimRight(strings.ToLower(authority), ".")
	}
	host := strings.TrimRight(strings.ToLower(parsed.Hostname()), ".")
	port := parsed.Port()
	if (strings.EqualFold(scheme, "https") && port == "443") ||
		(strings.EqualFold(scheme, "http") && port == "80") {
		port = ""
	}
	if port != "" {
		return net.JoinHostPort(host, port)
	}
	if strings.Contains(host, ":") {
		return "[" + host + "]"
	}
	return host
}

func extractorCookieNames(extractors []*oauth.Extractor) []string {
	seen := map[string]bool{}
	var names []string
	for _, extractor := range extractors {
		if extractor == nil {
			continue
		}
		name := extractor.CredentialsCookieName()
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		names = append(names, name)
	}
	return names
}

func reconcileAuthentications(
	config Config,
	policies map[string]*authorization.Policy,
	defaultModule *AuthenticationModule,
	defaultAuthorizer authorization.Authorizer,
	identityMatchers []authorization.Modifier,
	fallback oauth.Authenticate,
	fallbackCookies []string,
	current map[string]*authenticationInstance,
	disabled bool,
) (map[string]*authenticationInstance, []authorizerReplacement, error) {
	if disabled {
		return map[string]*authenticationInstance{}, nil, nil
	}

	definitions := make(map[string]AuthenticationModule, len(config.AuthenticationModules)+1)
	if defaultModule != nil {
		definitions[defaultModuleName] = *defaultModule
	}
	for name, module := range config.AuthenticationModules {
		definitions[name] = module
	}
	if _, configured := config.AuthenticationModules[defaultModuleName]; configured {
		defaultAuthorizer = nil
	}

	names := make([]string, 0, len(definitions))
	for name := range definitions {
		names = append(names, name)
	}
	sort.Strings(names)

	next := make(map[string]*authenticationInstance, len(definitions)+1)
	for _, name := range names {
		module := definitions[name]
		if err := validateAuthenticationModule(name, module, identityMatchers); err != nil {
			return nil, nil, err
		}
		if policyName := strings.TrimSpace(module.Policy); policyName != "" && policies[policyName] == nil {
			return nil, nil, fmt.Errorf("authentication module %q references unknown policy %q", name, policyName)
		}
	}
	if err := validateAuthenticationCookieScopes(definitions, fallbackCookies); err != nil {
		return nil, nil, err
	}
	replacements := make([]authorizerReplacement, 0, len(definitions))
	for _, name := range names {
		module := definitions[name]
		authorizer := authorization.Authorizer(nil)
		if name == defaultModuleName && defaultAuthorizer != nil {
			authorizer = defaultAuthorizer
		} else {
			var err error
			authorizer, err = authenticationModuleAuthorizer(module, policies, identityMatchers)
			if err != nil {
				return nil, nil, fmt.Errorf("authentication module %q: %w", name, err)
			}
		}
		key, err := authenticationModuleKey(module)
		if err != nil {
			return nil, nil, err
		}
		if existing := current[name]; existing != nil && existing.key == key {
			replacements = append(replacements, authorizerReplacement{
				target: existing.authorizer,
				next:   authorizer,
			})
			next[name] = existing
			continue
		}
		instance, err := buildAuthenticationInstance(module, authorizer, key)
		if err != nil {
			return nil, nil, fmt.Errorf("authentication module %q: %w", name, err)
		}
		next[name] = instance
	}

	if next[defaultModuleName] == nil && fallback != nil {
		next[defaultModuleName] = &authenticationInstance{
			key:          "legacy-default",
			authenticate: fallback,
			cookieNames:  append([]string(nil), fallbackCookies...),
		}
	}
	return next, replacements, nil
}

func authenticationModuleAuthorizer(
	module AuthenticationModule,
	policies map[string]*authorization.Policy,
	identityMatchers []authorization.Modifier,
) (authorization.Authorizer, error) {
	if name := strings.TrimSpace(module.Policy); name != "" {
		policy := policies[name]
		if policy == nil {
			return nil, fmt.Errorf("unknown policy %q", name)
		}
		return policy, nil
	}
	if len(module.Authorized) == 0 {
		return nil, nil
	}
	return compilePolicy(authorization.PolicyConfig{Rules: module.Authorized}, identityMatchers)
}

func validateAuthenticationCookieScopes(
	modules map[string]AuthenticationModule,
	fallbackCookies []string,
) error {
	names := make([]string, 0, len(modules))
	for name := range modules {
		names = append(names, name)
	}
	sort.Strings(names)

	type ownedScope struct {
		module string
		scope  authenticationCookieScope
	}
	var seen []ownedScope
	add := func(module string, scopes []authenticationCookieScope) error {
		for _, scope := range scopes {
			for _, previous := range seen {
				if previous.module == module ||
					previous.scope.name != scope.name ||
					!authenticationCookieScopesOverlap(previous.scope, scope) {
					continue
				}
				return fmt.Errorf(
					"authentication modules %q and %q use credential cookie %q in overlapping browser scopes; configure distinct base cookie names",
					previous.module,
					module,
					scope.name,
				)
			}
			seen = append(seen, ownedScope{module: module, scope: scope})
		}
		return nil
	}
	for _, name := range names {
		if err := add(name, configuredAuthenticationModuleCookieScopes(modules[name])); err != nil {
			return err
		}
	}
	if modules[defaultModuleName].Hosted == nil &&
		modules[defaultModuleName].External == nil &&
		len(fallbackCookies) > 0 {
		scopes := make([]authenticationCookieScope, 0, len(fallbackCookies))
		for _, name := range fallbackCookies {
			scopes = append(scopes, authenticationCookieScope{name: name, unknown: true})
		}
		if err := add(defaultModuleName, scopes); err != nil {
			return err
		}
	}
	return nil
}

func configuredAuthenticationModuleCookieScopes(module AuthenticationModule) []authenticationCookieScope {
	names := configuredAuthenticationModuleCookieNames(module)
	scopes := make([]authenticationCookieScope, 0, len(names))
	if module.Hosted == nil {
		for _, name := range names {
			scopes = append(scopes, authenticationCookieScope{name: name, unknown: true})
		}
		return scopes
	}

	domain := strings.TrimPrefix(
		strings.ToLower(strings.TrimSpace(module.Hosted.CookieDomain)),
		".",
	)
	hostOnly := domain == ""
	if hostOnly {
		publicURL, err := url.Parse(strings.TrimSpace(module.Hosted.PublicURL))
		if err == nil {
			domain = strings.ToLower(publicURL.Hostname())
		}
	}
	for _, name := range names {
		scopes = append(scopes, authenticationCookieScope{
			name:     name,
			domain:   domain,
			hostOnly: hostOnly,
			unknown:  domain == "",
		})
	}
	return scopes
}

func authenticationCookieScopesOverlap(first, second authenticationCookieScope) bool {
	if first.unknown || second.unknown {
		return true
	}
	switch {
	case first.hostOnly && second.hostOnly:
		return first.domain == second.domain
	case first.hostOnly:
		return cookieDomainContainsHost(second.domain, first.domain)
	case second.hostOnly:
		return cookieDomainContainsHost(first.domain, second.domain)
	default:
		return cookieDomainContainsHost(first.domain, second.domain) ||
			cookieDomainContainsHost(second.domain, first.domain)
	}
}

func cookieDomainContainsHost(domain, host string) bool {
	return host == domain || strings.HasSuffix(host, "."+domain)
}

func (ep *Enproxy) compileRouteSecurity(
	config Config,
	current map[string]*authenticationInstance,
	retainedCookieNames []string,
) (*routeSecurity, map[string]*authenticationInstance, error) {
	routePolicies, err := compilePolicies(config, ep.routeAuthorizationMatchers)
	if err != nil {
		return nil, nil, err
	}
	identityPolicies := make(map[string]*authorization.Policy)
	identityModules := make(map[string]AuthenticationModule, len(config.AuthenticationModules)+1)
	if ep.defaultAuthentication != nil {
		identityModules[defaultModuleName] = *ep.defaultAuthentication
	}
	for name, module := range config.AuthenticationModules {
		identityModules[name] = module
	}
	for moduleName, module := range identityModules {
		policyName := strings.TrimSpace(module.Policy)
		if policyName == "" || identityPolicies[policyName] != nil {
			continue
		}
		policyConfig, found := config.Policies[policyName]
		if !found {
			return nil, nil, fmt.Errorf("authentication module %q references unknown policy %q", moduleName, policyName)
		}
		policy, err := compilePolicy(policyConfig, ep.identityAuthorizationMatchers)
		if err != nil {
			return nil, nil, fmt.Errorf("authentication module %q policy %q: %w", moduleName, policyName, err)
		}
		identityPolicies[policyName] = policy
	}
	authentications, replacements, err := reconcileAuthentications(
		config,
		identityPolicies,
		ep.defaultAuthentication,
		ep.defaultAuthenticationAuthorizer,
		ep.identityAuthorizationMatchers,
		ep.authenticate,
		ep.authenticationCookieNames,
		current,
		ep.withoutAuthentication,
	)
	if err != nil {
		return nil, nil, err
	}
	for name, instance := range authentications {
		if instance.hosted != nil && !hostedAuthenticationMounted(config, name, instance.hosted.publicURL) {
			return nil, nil, fmt.Errorf(
				"hosted authentication module %q must be mounted at its publicurl host and path",
				name,
			)
		}
	}
	return &routeSecurity{
		authentications: authentications,
		policies:        routePolicies,
		authorizers:     replacements,
		cookieNames: mergeAuthenticationCookieNames(
			retainedCookieNames,
			ep.authenticationCookieNames,
			configuredAuthenticationCookieNames(config, ep.defaultAuthentication),
			authenticationCookieNames(authentications),
		),
		log: ep.log,
	}, authentications, nil
}

func authenticationCookieNames(instances map[string]*authenticationInstance) []string {
	var names []string
	for _, instance := range instances {
		if instance == nil {
			continue
		}
		names = append(names, instance.cookieNames...)
	}
	return mergeAuthenticationCookieNames(names)
}

func mergeAuthenticationCookieNames(groups ...[]string) []string {
	seen := map[string]bool{}
	var names []string
	for _, group := range groups {
		for _, name := range group {
			if name == "" || seen[name] {
				continue
			}
			seen[name] = true
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

func configuredAuthenticationCookieNames(
	config Config,
	defaultModule *AuthenticationModule,
) []string {
	var names []string
	if defaultModule != nil {
		names = append(names, configuredAuthenticationModuleCookieNames(*defaultModule)...)
	}
	for _, module := range config.AuthenticationModules {
		names = append(names, configuredAuthenticationModuleCookieNames(module)...)
	}
	return mergeAuthenticationCookieNames(names)
}

func configuredAuthenticationModuleCookieNames(module AuthenticationModule) []string {
	var names []string
	if module.External != nil {
		names = append(names, extractorFlagsCookieName(
			&module.External.ExtractorFlags,
			oauth.DefaultExtractorFlags(),
		))
	}
	if module.Hosted == nil {
		return mergeAuthenticationCookieNames(names)
	}

	flags := module.Hosted
	defaults := authbackend.DefaultFlags()
	for _, method := range flags.Methods {
		switch strings.ToLower(strings.TrimSpace(method)) {
		case authbackend.AuthMethodEmail:
			var extractor *oauth.ExtractorFlags
			if flags.Email != nil {
				extractor = &flags.Email.SigningExtractorFlags.ExtractorFlags
			}
			names = append(names, extractorFlagsCookieName(
				extractor,
				&defaults.Email.SigningExtractorFlags.ExtractorFlags,
			))
		case authbackend.AuthMethodGoogle:
			names = append(names, extractorFlagsCookieName(
				providerExtractorFlags(flags.Google),
				providerExtractorFlags(defaults.Google),
			))
		case authbackend.AuthMethodGitHub:
			names = append(names, extractorFlagsCookieName(
				providerExtractorFlags(flags.GitHub),
				providerExtractorFlags(defaults.GitHub),
			))
		case authbackend.AuthMethodRedirect:
			var extractor *oauth.ExtractorFlags
			if flags.Redirect != nil {
				extractor = &flags.Redirect.ExtractorFlags
			}
			names = append(names, extractorFlagsCookieName(
				extractor,
				&defaults.Redirect.ExtractorFlags,
			))
		}
	}
	return mergeAuthenticationCookieNames(names)
}

func providerExtractorFlags(flags *providers.Flags) *oauth.ExtractorFlags {
	if flags == nil {
		return nil
	}
	return &flags.SigningExtractorFlags.ExtractorFlags
}

func extractorFlagsCookieName(flags, defaults *oauth.ExtractorFlags) string {
	baseCookie := ""
	if defaults != nil {
		baseCookie = defaults.BaseCookie
	}
	if flags != nil && flags.BaseCookie != "" {
		baseCookie = flags.BaseCookie
	}
	return ocookie.CredentialsCookieName(baseCookie)
}

func hostedAuthenticationMounted(config Config, name string, publicURL *url.URL) bool {
	if publicURL == nil {
		return false
	}
	host := canonicalHTTPAuthority(publicURL.Host, publicURL.Scheme)
	basePath := authenticationBasePath(publicURL.Path)
	servedMuxes := authenticationServedMuxes(config)
	for _, mux := range effectiveMuxes(config) {
		if !servedMuxes[mux.Name] {
			continue
		}
		for _, mapping := range mux.Mapping {
			if mapping.Target.Authentication == nil || canonicalModuleName(mapping.Module) != name {
				continue
			}
			if utils.NormalizeHost(mapping.From.Host) != host {
				continue
			}
			if controlBasePath(mapping.From.Path) == basePath {
				return true
			}
		}
	}
	return false
}

func authenticationServedMuxes(config Config) map[string]bool {
	served := map[string]bool{}
	for _, listener := range config.Listeners {
		redirectMode := strings.ToLower(strings.TrimSpace(listener.Redirect.Mode))
		if redirectMode != "" && redirectMode != "disabled" {
			continue
		}
		if len(listener.Muxes) == 0 {
			served[defaultMuxName] = true
			continue
		}
		for _, name := range listener.Muxes {
			served[strings.TrimSpace(name)] = true
		}
	}
	return served
}
