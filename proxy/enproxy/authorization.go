package enproxy

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"

	"github.com/ccontavalli/enkit/lib/logger"
	"github.com/ccontavalli/enkit/lib/oauth"
	"github.com/ccontavalli/enkit/lib/oauth/authorization"
	"github.com/ccontavalli/enkit/proxy/httpp"
	"github.com/ccontavalli/enkit/proxy/nasshp"
)

func compilePolicies(config Config, modifiers []authorization.Modifier) (map[string]*authorization.Policy, error) {
	policies := make(map[string]*authorization.Policy, len(config.Policies))
	for name, policyConfig := range config.Policies {
		if err := validateModuleName("policy", name); err != nil {
			return nil, err
		}
		policy, err := compilePolicy(policyConfig, modifiers)
		if err != nil {
			return nil, fmt.Errorf("policy %q: %w", name, err)
		}
		policies[name] = policy
	}
	return policies, nil
}

func compilePolicy(config authorization.PolicyConfig, modifiers []authorization.Modifier) (*authorization.Policy, error) {
	return authorization.Compile(append([]authorization.Modifier{authorization.WithConfig(config)}, modifiers...)...)
}

func defaultRouteAuthorizationModifiers() []authorization.Modifier {
	return []authorization.Modifier{authorization.WithDestinationMatchers()}
}

func mappingPolicyName(config Config, mapping Mapping) string {
	name := strings.TrimSpace(mapping.Policy)
	if name == "" && mapping.Auth != httpp.MappingPublic {
		if _, found := config.Policies[defaultModuleName]; found {
			return defaultModuleName
		}
	}
	return name
}

func validateAuthenticationPolicyReferences(config Config) error {
	for name, module := range config.AuthenticationModules {
		policy := strings.TrimSpace(module.Policy)
		if policy == "" {
			continue
		}
		if _, exists := config.Policies[policy]; !exists {
			return fmt.Errorf("authentication module %q references unknown policy %q", name, policy)
		}
	}
	return nil
}

func validateAuthenticationPolicies(config Config, registrations []authorization.Modifier) error {
	compiled := map[string]bool{}
	for moduleName, module := range config.AuthenticationModules {
		policyName := strings.TrimSpace(module.Policy)
		if policyName == "" || compiled[policyName] {
			continue
		}
		policyConfig, found := config.Policies[policyName]
		if !found {
			continue
		}
		if _, err := compilePolicy(policyConfig, registrations); err != nil {
			return fmt.Errorf("authentication module %q policy %q: %w", moduleName, policyName, err)
		}
		compiled[policyName] = true
	}
	return nil
}

type routeSecurity struct {
	authentications map[string]*authenticationInstance
	policies        map[string]*authorization.Policy
	cookieNames     []string
	authorizers     []authorizerReplacement
	log             logger.Logger
}

func (security *routeSecurity) commit() {
	if security == nil {
		return
	}
	for _, replacement := range security.authorizers {
		replacement.commit()
	}
}

func validateRouteSecurityReferences(config Config, mapping Mapping) error {
	if mapping.Auth == httpp.MappingPublic {
		if strings.TrimSpace(mapping.Policy) != "" {
			return fmt.Errorf("public mapping cannot select a policy")
		}
		return nil
	}
	authName := authenticationName(mapping.Auth)
	if authName != defaultModuleName {
		if _, ok := config.AuthenticationModules[authName]; !ok {
			return fmt.Errorf("unknown authentication module %q", authName)
		}
	}
	policy := mappingPolicyName(config, mapping)
	if policy == "" {
		if mapping.Target.Nassh != nil {
			return fmt.Errorf("nassh mapping requires an explicit policy or policies.%s", defaultModuleName)
		}
		return nil
	}
	if _, ok := config.Policies[policy]; !ok {
		return fmt.Errorf("unknown policy %q", policy)
	}
	return nil
}

var destinationMatcherKinds = []string{
	authorization.MatcherDestinationIP,
	authorization.MatcherDestinationDomain,
	authorization.MatcherDestinationPort,
	authorization.MatcherDestinationProtocol,
}

func usedDestinationMatchers(policy *authorization.Policy) []string {
	var used []string
	for _, kind := range destinationMatcherKinds {
		if policy.UsesMatcher(kind) {
			used = append(used, kind)
		}
	}
	return used
}

func validateRouteAuthorizationCapabilities(
	config Config,
	mapping Mapping,
	policy *authorization.Policy,
) error {
	used := usedDestinationMatchers(policy)
	if len(used) == 0 || mapping.Target.Nassh != nil {
		return nil
	}
	if mapping.Target.Proxy == nil {
		return fmt.Errorf(
			"policy %q uses destination matcher(s) %s, but %s targets do not provide a destination",
			mappingPolicyName(config, mapping),
			strings.Join(used, ", "),
			targetKindName(mapping.Target),
		)
	}

	module, err := resolveModule("proxy", config.ProxyModules, mapping.Module)
	if err != nil {
		return err
	}
	effective, err := resolveProxyTarget(module, moduleTargetFromMapping(mapping, mapping.Target.Proxy))
	if err != nil {
		return err
	}
	destination, found := staticAuthorizationDestination(&ProxyTarget{To: effective.To})
	if !found {
		return fmt.Errorf(
			"policy %q uses destination matcher(s) %s, but proxy backend %q does not provide a URL destination",
			mappingPolicyName(config, mapping), strings.Join(used, ", "), effective.To,
		)
	}
	if policy.UsesMatcher(authorization.MatcherDestinationPort) && destination.Port == 0 {
		return fmt.Errorf(
			"policy %q uses %s, but proxy backend %q has no explicit or well-known HTTP port",
			mappingPolicyName(config, mapping), authorization.MatcherDestinationPort, effective.To,
		)
	}
	if policy.UsesMatcher(authorization.MatcherDestinationIP) && !destination.IP.IsValid() {
		return fmt.Errorf(
			"policy %q uses %s, but proxy backend %q is a hostname; use %s or configure an IP-literal backend",
			mappingPolicyName(config, mapping),
			authorization.MatcherDestinationIP,
			destination.Hostname,
			authorization.MatcherDestinationDomain,
		)
	}
	return nil
}

func targetKindName(target Target) string {
	switch {
	case target.Control != nil:
		return "control"
	case target.Metrics != nil:
		return "metrics"
	case target.Authentication != nil:
		return "authentication"
	case target.Nassh != nil:
		return "nassh"
	case target.Proxy != nil:
		return "proxy"
	default:
		return "unknown"
	}
}

func (security *routeSecurity) validate(mapping Mapping) error {
	if mapping.Auth == httpp.MappingPublic {
		if strings.TrimSpace(mapping.Policy) != "" {
			return fmt.Errorf("public mapping cannot select a policy")
		}
		return nil
	}
	authName := authenticationName(mapping.Auth)
	instance := security.authentications[authName]
	if instance == nil {
		if authName == defaultModuleName {
			switch {
			case mapping.Target.Control != nil:
				return fmt.Errorf("control target requires authentication to be configured")
			case mapping.Target.Metrics != nil:
				return fmt.Errorf("metrics target requires authentication to be configured")
			case mapping.Target.Nassh != nil:
				return fmt.Errorf("nassh target requires authentication to be configured")
			case mapping.Target.Proxy != nil:
				return fmt.Errorf("proxy target requires authentication to be configured")
			}
		}
		return fmt.Errorf("unknown authentication module %q", authName)
	}
	if instance.authenticate == nil {
		return fmt.Errorf("authentication module %q is unavailable", authName)
	}
	policy := strings.TrimSpace(mapping.Policy)
	if policy != "" && security.policies[policy] == nil {
		return fmt.Errorf("unknown policy %q", policy)
	}
	return nil
}

func authenticationName(auth httpp.MappingAuth) string {
	name := strings.TrimSpace(string(auth))
	if name == "" || name == "required" {
		return defaultModuleName
	}
	return name
}

func (security *routeSecurity) wrap(target moduleTarget, handler http.Handler) http.Handler {
	if target.Auth == httpp.MappingPublic {
		if target.StripAuthenticationCookies && len(security.cookieNames) > 0 {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				handler.ServeHTTP(w, stripRequestCookies(r, security.cookieNames))
			})
		}
		return handler
	}
	authName := authenticationName(target.Auth)
	instance := security.authentications[authName]
	policy := security.policies[strings.TrimSpace(target.Policy)]
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		creds, err := instance.authenticate(w, r, oauth.CreateRedirectURL(r))
		if err != nil {
			var authorizationErr *authenticationAuthorizationError
			if errors.As(err, &authorizationErr) {
				security.writeAuthorizationError(w, authName, authorizationErr.err)
				return
			}
			if security.log != nil {
				security.log.Warnf(
					"authentication module %q rejected request: %v",
					authName,
					err,
				)
			}
			http.Error(w, "authentication failed", http.StatusBadRequest)
			return
		}
		if creds == nil {
			return
		}
		ctx := logger.SetCtx(oauth.SetCredentials(r.Context(), creds), security.log)
		if target.Config != nil {
			ctx = setStaticAuthorizationDestination(ctx, target.Config)
		}
		if targetKindIsNassh(target.Config) {
			ctx = nasshp.SetAuthorizer(ctx, policy)
		} else if policy != nil {
			if err := policy.Authorize(ctx, creds.Identity); err != nil {
				security.writeAuthorizationError(w, strings.TrimSpace(target.Policy), err)
				return
			}
		}
		request := r.WithContext(ctx)
		if target.StripAuthenticationCookies {
			request = stripRequestCookies(request, security.cookieNames)
		}
		handler.ServeHTTP(w, request)
	})
}

func (security *routeSecurity) writeAuthorizationError(w http.ResponseWriter, source string, err error) {
	status := http.StatusServiceUnavailable
	message := "authorization unavailable"
	if errors.Is(err, authorization.ErrDenied) {
		status = http.StatusForbidden
		message = "forbidden"
	}
	if security.log != nil {
		security.log.Warnf("authorization %q rejected request: %v", source, err)
	}
	http.Error(w, message, status)
}

func targetKindIsNassh(config any) bool {
	_, found := config.(*NasshTarget)
	return found
}

func setStaticAuthorizationDestination(ctx context.Context, config any) context.Context {
	destination, found := staticAuthorizationDestination(config)
	if !found {
		return ctx
	}
	return authorization.SetDestination(ctx, destination)
}

func staticAuthorizationDestination(config any) (authorization.Destination, bool) {
	proxy, found := config.(*ProxyTarget)
	if !found || proxy == nil {
		return authorization.Destination{}, false
	}
	target, err := url.Parse(strings.TrimSpace(proxy.To))
	if err != nil || target.Hostname() == "" {
		return authorization.Destination{}, false
	}
	port := target.Port()
	if port == "" {
		switch strings.ToLower(target.Scheme) {
		case "http":
			port = "80"
		case "https":
			port = "443"
		}
	}
	parsedPort, _ := strconv.ParseUint(port, 10, 16)
	destination := authorization.Destination{
		Protocol: strings.ToLower(target.Scheme),
		Hostname: target.Hostname(),
		Port:     uint16(parsedPort),
	}
	if address, err := netip.ParseAddr(target.Hostname()); err == nil {
		destination.IP = address.Unmap()
	}
	return destination, true
}

func stripRequestCookies(r *http.Request, names []string) *http.Request {
	if len(names) == 0 {
		return r
	}
	remove := make(map[string]bool, len(names))
	for _, name := range names {
		remove[name] = true
	}
	cookies := r.Cookies()
	cloned := r.Clone(r.Context())
	cloned.Header.Del("Cookie")
	for _, cookie := range cookies {
		if !remove[cookie.Name] {
			cloned.AddCookie(cookie)
		}
	}
	return cloned
}
