package authbackend

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"

	"github.com/ccontavalli/enkit/lib/khttp/kcookie"
	"github.com/ccontavalli/enkit/lib/oauth"
	authpb "github.com/ccontavalli/enkit/lib/uiblocks/auth/proto"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

var authMethodIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

func validateAuthMethodID(id string) error {
	if id != strings.TrimSpace(id) || !authMethodIDPattern.MatchString(id) || id == "." || id == ".." {
		return fmt.Errorf("authentication method ID %q must be one safe path segment", id)
	}
	return nil
}

func validateAuthMethodIDs(opts *options) error {
	seen := make(map[string]string)
	add := func(id, owner string) error {
		if err := validateAuthMethodID(id); err != nil {
			return fmt.Errorf("%s: %w", owner, err)
		}
		if previous, exists := seen[id]; exists {
			return fmt.Errorf("authentication method ID %q is used by both %s and %s", id, previous, owner)
		}
		seen[id] = owner
		return nil
	}
	if opts.emailAuth != nil {
		if err := add(DefaultEmailMethodID, "email authentication"); err != nil {
			return err
		}
	}
	if opts.oauthOptions != nil {
		for _, provider := range opts.oauthOptions.Providers {
			if provider.Authenticator == nil {
				continue
			}
			if err := add(provider.ID, fmt.Sprintf("OAuth provider %q", provider.ID)); err != nil {
				return err
			}
		}
	}
	for _, redirect := range opts.redirectMethods {
		if err := add(redirect.ID, fmt.Sprintf("redirect method %q", redirect.ID)); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) RegisterOAuthRoutes(mux *http.ServeMux) error {
	if s == nil || mux == nil || s.oauthOptions == nil {
		return nil
	}
	if err := validateOAuthRoutes(s.oauthOptions); err != nil {
		return err
	}
	for _, configured := range s.oauthOptions.Providers {
		provider := configured
		if provider.Authenticator == nil || strings.TrimSpace(provider.ID) == "" {
			continue
		}
		mux.HandleFunc(providerLoginPath(s.oauthOptions.BasePath, provider), func(w http.ResponseWriter, r *http.Request) {
			target, err := s.targetPolicy.Resolve(r.URL.Query().Get("target"))
			if err != nil {
				http.Error(w, "invalid target", http.StatusBadRequest)
				return
			}
			mods := append([]oauth.LoginModifier(nil), provider.LoginMods...)
			mods = append(mods, oauth.WithTarget(target))
			if provider.State != nil {
				mods = append(mods, oauth.WithState(provider.State))
			}
			if err := provider.Authenticator.PerformLogin(w, r, mods...); err != nil {
				http.Error(w, "oauth login failed", http.StatusInternalServerError)
				log.Printf("ERROR - could not start oauth login for %s - %s", provider.ID, err)
			}
		})
		mux.HandleFunc(
			providerCallbackPath(s.oauthOptions.BasePath, provider),
			s.oauthAuthHandler(provider.Authenticator),
		)
	}
	return nil
}

func (s *Server) oauthAuthHandler(
	authenticator oauth.IAuthenticator,
) http.HandlerFunc {
	var extractAuth func(http.ResponseWriter, *http.Request) (oauth.AuthData, error)
	var setAuthCookie func(oauth.AuthData, http.ResponseWriter, ...kcookie.Modifier) (oauth.AuthData, error)
	switch auth := authenticator.(type) {
	case *oauth.Authenticator:
		extractAuth = auth.ExtractAuth
		setAuthCookie = auth.SetAuthCookie
	case *oauth.MultiOauth:
		extractAuth = auth.ExtractAuth
		setAuthCookie = auth.RequiredAuth.SetAuthCookie
	default:
		return func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "unsupported oauth authenticator", http.StatusInternalServerError)
			log.Printf("ERROR - unsupported oauth authenticator %T", authenticator)
		}
	}
	return func(w http.ResponseWriter, r *http.Request) {
		data, err := extractAuth(w, r)
		if err != nil {
			http.Error(w, "oauth authentication failed", http.StatusInternalServerError)
			log.Printf("ERROR - could not complete oauth authentication - %s", err)
			return
		}
		if data.Creds == nil {
			return
		}
		if !data.Complete() {
			http.Error(w, "oauth authentication failed", http.StatusInternalServerError)
			log.Printf("ERROR - oauth authentication returned incomplete credentials")
			return
		}
		if err := s.finalizeAuthData(r.Context(), &data); err != nil {
			message := "authentication failed"
			httpStatus := http.StatusInternalServerError
			switch status.Code(err) {
			case codes.InvalidArgument:
				message = "invalid authentication result"
				httpStatus = http.StatusBadRequest
			case codes.PermissionDenied, codes.Unauthenticated:
				message = "not authorized"
				httpStatus = http.StatusForbidden
			case codes.Unavailable:
				message = "authorization unavailable"
				httpStatus = http.StatusServiceUnavailable
			}
			http.Error(w, message, httpStatus)
			log.Printf("ERROR - oauth authorization failed - %s", err)
			return
		}
		data, err = setAuthCookie(data, w, s.cookieOptions...)
		if err != nil {
			http.Error(w, "oauth authentication failed", http.StatusInternalServerError)
			log.Printf("ERROR - could not set oauth credentials cookie - %s", err)
			return
		}
		if !oauth.CheckRedirect(w, r, data) {
			http.Redirect(w, r, s.targetPolicy.DefaultTarget, http.StatusTemporaryRedirect)
		}
	}
}

func (s *Server) finalizeAuthData(ctx context.Context, data *oauth.AuthData) error {
	if data == nil || data.Creds == nil {
		return nil
	}
	target, err := s.targetPolicy.Resolve(data.Target)
	if err != nil {
		return statusFromError(codes.InvalidArgument, err)
	}
	data.Target = target
	if s.authDataProcessor != nil {
		if err := s.authDataProcessor(ctx, data); err != nil {
			return statusFromError(codes.Unavailable, err)
		}
	}
	// Processors may enrich AuthData, but cannot bypass redirect or
	// authorization policy.
	target, err = s.targetPolicy.Resolve(data.Target)
	if err != nil {
		return statusFromError(codes.InvalidArgument, err)
	}
	data.Target = target
	return s.authorize(ctx, data.Creds.Identity)
}

func (s *Server) oauthMethods(target string) []*authpb.AuthMethod {
	if s == nil || s.oauthOptions == nil {
		return nil
	}
	methods := make([]*authpb.AuthMethod, 0, len(s.oauthOptions.Providers))
	for _, provider := range s.oauthOptions.Providers {
		if provider.Authenticator == nil || strings.TrimSpace(provider.ID) == "" {
			continue
		}
		displayName := strings.TrimSpace(provider.DisplayName)
		if displayName == "" {
			displayName = provider.ID
		}
		loginURL := providerLoginPath(s.oauthOptions.BasePath, provider)
		if publicURL, err := url.Parse(strings.TrimSpace(s.oauthOptions.PublicURL)); err == nil &&
			publicURL.Scheme != "" && publicURL.Host != "" {
			publicURL.Path = loginURL
			publicURL.RawPath = ""
			publicURL.RawQuery = ""
			publicURL.Fragment = ""
			loginURL = publicURL.String()
		}
		methods = append(methods, &authpb.AuthMethod{
			Id:          provider.ID,
			Kind:        authpb.AuthMethodKind_AUTH_METHOD_KIND_OAUTH,
			DisplayName: displayName,
			AuthUrl:     withQueryParam(loginURL, "target", target),
		})
	}
	return methods
}

func (s *Server) redirectAuthMethods(target string) []*authpb.AuthMethod {
	methods := make([]*authpb.AuthMethod, 0, len(s.redirectMethods))
	for _, method := range s.redirectMethods {
		if method.URL == "" || strings.TrimSpace(method.ID) == "" {
			continue
		}
		displayName := strings.TrimSpace(method.DisplayName)
		if displayName == "" {
			displayName = method.ID
		}
		param := strings.TrimSpace(method.TargetParam)
		if param == "" {
			param = DefaultRedirectTargetParam
		}
		redirectTarget := absoluteRedirectTarget(method.TargetBase, target)
		methods = append(methods, &authpb.AuthMethod{
			Id:          method.ID,
			Kind:        authpb.AuthMethodKind_AUTH_METHOD_KIND_REDIRECT,
			DisplayName: displayName,
			AuthUrl:     withQueryParam(method.URL, param, redirectTarget),
		})
	}
	return methods
}

func absoluteRedirectTarget(base, target string) string {
	parsedTarget, err := url.Parse(target)
	if err != nil || parsedTarget.IsAbs() || parsedTarget.Host != "" {
		return target
	}
	parsedBase, err := url.Parse(strings.TrimSpace(base))
	if err != nil || parsedBase.Scheme == "" || parsedBase.Host == "" {
		return target
	}
	return parsedBase.ResolveReference(parsedTarget).String()
}

func normalizeOAuthOptions(opts *OAuthOptions) *OAuthOptions {
	if opts == nil {
		return nil
	}
	normalized := *opts
	if strings.TrimSpace(normalized.BasePath) == "" {
		normalized.BasePath = DefaultOAuthBasePath
	}
	if !strings.HasPrefix(normalized.BasePath, "/") {
		normalized.BasePath = "/" + normalized.BasePath
	}
	normalized.Providers = append([]OAuthProviderConfig(nil), opts.Providers...)
	return &normalized
}

func validateOAuthRoutes(opts *OAuthOptions) error {
	if opts == nil {
		return nil
	}
	mux := http.NewServeMux()
	owners := make(map[string]string)
	for _, provider := range opts.Providers {
		if provider.Authenticator == nil {
			continue
		}
		if err := validateAuthMethodID(provider.ID); err != nil {
			return err
		}
		routes := []struct {
			kind string
			path string
		}{
			{kind: "login", path: providerLoginPath(opts.BasePath, provider)},
			{kind: "callback", path: providerCallbackPath(opts.BasePath, provider)},
		}
		for _, route := range routes {
			owner := fmt.Sprintf("provider %q %s", provider.ID, route.kind)
			if previous, ok := owners[route.path]; ok {
				return fmt.Errorf(
					"OAuth route %q for %s conflicts with %s",
					route.path,
					owner,
					previous,
				)
			}
			owners[route.path] = owner
			if err := validateOAuthServeMuxPattern(mux, route.path); err != nil {
				return fmt.Errorf("invalid OAuth route %q for %s: %w", route.path, owner, err)
			}
		}
	}
	return nil
}

func validateOAuthServeMuxPattern(mux *http.ServeMux, pattern string) (err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("%v", recovered)
		}
	}()
	mux.HandleFunc(pattern, func(http.ResponseWriter, *http.Request) {})
	return nil
}

func providerLoginPath(basePath string, provider OAuthProviderConfig) string {
	loginPath := strings.TrimSpace(provider.LoginPath)
	if loginPath == "" {
		loginPath = path.Join(basePath, provider.ID)
	}
	if !strings.HasPrefix(loginPath, "/") {
		loginPath = "/" + loginPath
	}
	return loginPath
}

func providerCallbackPath(basePath string, provider OAuthProviderConfig) string {
	callbackPath := strings.TrimSpace(provider.CallbackPath)
	if callbackPath == "" {
		callbackPath = strings.TrimSuffix(providerLoginPath(basePath, provider), "/") + "/callback"
	}
	if !strings.HasPrefix(callbackPath, "/") {
		callbackPath = "/" + callbackPath
	}
	return callbackPath
}

func withQueryParam(rawURL, key, value string) string {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return rawURL
	}
	q := parsed.Query()
	q.Set(key, value)
	parsed.RawQuery = q.Encode()
	return parsed.String()
}

// OAuthExtractors returns the final credential extractor for each configured
// alternative provider. MultiOauth contributes only its required authenticator's
// extractor because supplementary authenticators do not issue session cookies.
func OAuthExtractors(opts *OAuthOptions) []*oauth.Extractor {
	if opts == nil {
		return nil
	}
	extractors := make([]*oauth.Extractor, 0, len(opts.Providers))
	for _, provider := range opts.Providers {
		switch auth := provider.Authenticator.(type) {
		case *oauth.Authenticator:
			extractors = append(extractors, &auth.Extractor)
		case *oauth.MultiOauth:
			extractors = append(extractors, &auth.RequiredAuth.Extractor)
		}
	}
	return extractors
}
