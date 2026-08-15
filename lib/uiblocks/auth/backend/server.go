package authbackend

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/ccontavalli/enkit/lib/khttp/kcookie"
	"github.com/ccontavalli/enkit/lib/khttp/kgrpc"
	"github.com/ccontavalli/enkit/lib/oauth"
	"github.com/ccontavalli/enkit/lib/oauth/authorization"
	"github.com/ccontavalli/enkit/lib/oauth/ogrpc"
	"github.com/ccontavalli/enkit/lib/oauth/omail"
	authpb "github.com/ccontavalli/enkit/lib/uiblocks/auth/proto"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

type Server struct {
	authpb.UnimplementedAuthServiceServer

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
	extractors        []*oauth.Extractor
	resendMu          sync.Mutex
	resendAfter       map[string]time.Time
	resendCleanupAt   time.Time
	now               func() time.Time
}

func NewServer(mods ...Option) (*Server, error) {
	opts := defaultOptions()
	for _, mod := range mods {
		if mod == nil {
			continue
		}
		if err := mod(opts); err != nil {
			return nil, err
		}
	}
	if err := validateAuthMethodIDs(opts); err != nil {
		return nil, err
	}
	if err := validateOAuthRoutes(opts.oauthOptions); err != nil {
		return nil, err
	}
	credentialIssuer := opts.credentialIssuer
	if credentialIssuer == nil && opts.emailAuth != nil {
		credentialIssuer = opts.emailAuth.Extractor
	}
	extractors := make([]*oauth.Extractor, 0, 2+len(opts.oauthExtractors)+len(opts.extractors))
	if opts.emailExtractor != nil {
		extractors = append(extractors, opts.emailExtractor)
	}
	if credentialIssuer != nil {
		extractors = append(extractors, credentialIssuer)
	}
	extractors = append(extractors, opts.oauthExtractors...)
	extractors = append(extractors, opts.extractors...)
	return &Server{
		emailAuth:         opts.emailAuth,
		emailSender:       opts.emailSender,
		authorizer:        opts.authorizer,
		targetPolicy:      opts.targetPolicy,
		cookieOptions:     opts.cookieOptions,
		resendCooldown:    opts.resendCooldown,
		oauthOptions:      opts.oauthOptions,
		redirectMethods:   append([]redirectAuthMethod(nil), opts.redirectMethods...),
		tokenValidators:   append([]TokenValidator(nil), opts.tokenValidators...),
		authDataProcessor: opts.authDataProcessor,
		credentialIssuer:  credentialIssuer,
		extractors:        uniqueExtractors(extractors),
		resendAfter:       make(map[string]time.Time),
		now:               time.Now,
	}, nil
}

func Register(registrar grpc.ServiceRegistrar, server *Server) {
	if server == nil {
		panic("authbackend.Register requires a server")
	}
	authpb.RegisterAuthServiceServer(registrar, server)
}

// Extractors returns the credential extractors accepted by this server.
func (s *Server) Extractors() []*oauth.Extractor {
	if s == nil {
		return nil
	}
	return append([]*oauth.Extractor(nil), s.extractors...)
}

func (s *Server) GetAuthMethods(ctx context.Context, req *authpb.GetAuthMethodsRequest) (*authpb.GetAuthMethodsResponse, error) {
	target, err := s.targetPolicy.Resolve(req.GetTarget())
	if err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "%v", err)
	}
	methods := []*authpb.AuthMethod{}
	if s.emailEnabled() {
		methods = append(methods, &authpb.AuthMethod{
			Id:          DefaultEmailMethodID,
			Kind:        authpb.AuthMethodKind_AUTH_METHOD_KIND_EMAIL,
			DisplayName: DefaultEmailMethodDisplayName,
		})
	}
	methods = append(methods, s.oauthMethods(target)...)
	methods = append(methods, s.redirectAuthMethods(target)...)
	_ = ctx
	return &authpb.GetAuthMethodsResponse{
		Methods: methods,
		Target:  target,
	}, nil
}

func (s *Server) RequestEmailLogin(ctx context.Context, req *authpb.RequestEmailLoginRequest) (*authpb.RequestEmailLoginResponse, error) {
	if !s.emailEnabled() {
		return nil, status.Errorf(codes.FailedPrecondition, "email login is disabled")
	}
	email, ok := canonicalEmailRecipient(req.GetEmail())
	if !ok {
		return nil, status.Errorf(codes.InvalidArgument, "valid email is required")
	}
	target, err := s.targetPolicy.Resolve(req.GetTarget())
	if err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "%v", err)
	}
	if err := s.authorize(ctx, identityForEmail(email)); err != nil {
		return nil, err
	}
	reservation, retryAfter := s.reserveEmailLogin(email)
	if retryAfter > 0 {
		return nil, status.Errorf(codes.ResourceExhausted, "login email recently sent; retry in %d seconds", durationSeconds(retryAfter))
	}
	sent := false
	defer func() {
		if !sent {
			s.releaseEmailLogin(email, reservation)
		}
	}()
	if s.emailSender != nil {
		if err := s.emailSender(ctx, email, target, kgrpc.ClientOrigin(ctx)); err != nil {
			return nil, status.Errorf(codes.Internal, "send login email: %v", err)
		}
	} else {
		params := url.Values{"email": []string{email}}
		if err := s.emailAuth.SendLoginEmail(params, kgrpc.ClientOrigin(ctx), oauth.WithTarget(target)); err != nil {
			return nil, status.Errorf(codes.Internal, "send login email: %v", err)
		}
	}
	sent = true
	return &authpb.RequestEmailLoginResponse{ResendCooldownSeconds: durationSeconds(s.resendCooldown)}, nil
}

func (s *Server) ValidateToken(ctx context.Context, req *authpb.ValidateTokenRequest) (*authpb.ValidateTokenResponse, error) {
	token := strings.TrimSpace(req.GetToken())
	if token == "" {
		return nil, status.Errorf(codes.InvalidArgument, "token is required")
	}
	validation, err := s.validateToken(ctx, token)
	if err != nil {
		return nil, status.Errorf(codes.PermissionDenied, "token validation failed: %v", err)
	}
	data := validation.Data
	if data.Creds == nil {
		return nil, status.Errorf(codes.PermissionDenied, "token did not contain credentials")
	}
	if err := s.finalizeAuthData(ctx, &data); err != nil {
		return nil, err
	}
	if validation.IssueCredentialsCookie {
		if err := s.setCredentialsHeader(ctx, data); err != nil {
			return nil, err
		}
	}
	return &authpb.ValidateTokenResponse{
		Profile:       profileFromCredentials(data.Creds),
		Target:        data.Target,
		TokenKind:     validation.Kind,
		TokenMetadata: validation.Metadata,
	}, nil
}

func (s *Server) GetProfile(ctx context.Context, req *authpb.GetProfileRequest) (*authpb.Profile, error) {
	_ = req
	creds, err := s.credentialsFromContext(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.authorize(ctx, creds.Identity); err != nil {
		return nil, err
	}
	return profileFromCredentials(creds), nil
}

func (s *Server) Logout(ctx context.Context, req *authpb.LogoutRequest) (*authpb.LogoutResponse, error) {
	_ = req
	cookies := make([]string, 0, len(s.extractors))
	seen := make(map[string]struct{})
	for _, extractor := range s.extractors {
		if extractor == nil {
			continue
		}
		name := extractor.CredentialsCookieName()
		if name == "" {
			continue
		}
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		expiredCookie := kcookie.New(name, "", s.cookieOptions...)
		expiredCookie.Value = ""
		expiredCookie.MaxAge = -1
		expiredCookie.Expires = time.Unix(0, 0).UTC()
		cookies = append(cookies, expiredCookie.String())
	}
	if len(cookies) == 0 {
		return &authpb.LogoutResponse{}, nil
	}
	pairs := make([]string, 0, len(cookies)*2)
	for _, cookie := range cookies {
		pairs = append(pairs, "Set-Cookie", cookie)
	}
	if err := grpc.SetHeader(ctx, metadata.Pairs(pairs...)); err != nil {
		return nil, status.Errorf(codes.Internal, "set logout cookie header: %v", err)
	}
	return &authpb.LogoutResponse{}, nil
}

func (s *Server) emailEnabled() bool {
	return s.emailAuth != nil
}

func (s *Server) reserveEmailLogin(email string) (time.Time, time.Duration) {
	if s.resendCooldown <= 0 {
		return time.Time{}, 0
	}
	now := s.now()
	s.resendMu.Lock()
	defer s.resendMu.Unlock()
	if s.resendCleanupAt.IsZero() || !now.Before(s.resendCleanupAt) {
		for currentEmail, deadline := range s.resendAfter {
			if !deadline.After(now) {
				delete(s.resendAfter, currentEmail)
			}
		}
		cleanupInterval := s.resendCooldown
		if cleanupInterval < time.Minute {
			cleanupInterval = time.Minute
		}
		s.resendCleanupAt = now.Add(cleanupInterval)
	}
	if deadline := s.resendAfter[email]; deadline.After(now) {
		return time.Time{}, deadline.Sub(now)
	}
	deadline := now.Add(s.resendCooldown)
	s.resendAfter[email] = deadline
	return deadline, 0
}

func (s *Server) releaseEmailLogin(email string, reservation time.Time) {
	if reservation.IsZero() {
		return
	}
	s.resendMu.Lock()
	defer s.resendMu.Unlock()
	if s.resendAfter[email].Equal(reservation) {
		delete(s.resendAfter, email)
	}
}

func durationSeconds(duration time.Duration) int32 {
	if duration <= 0 {
		return 0
	}
	seconds := duration / time.Second
	if duration%time.Second != 0 {
		seconds++
	}
	return int32(seconds)
}

func (s *Server) authorize(ctx context.Context, identity oauth.Identity) error {
	if s.authorizer == nil {
		return nil
	}
	if err := s.authorizer.Authorize(ctx, identity); err != nil {
		if _, ok := status.FromError(err); ok {
			return err
		}
		if errors.Is(err, authorization.ErrDenied) {
			return status.Error(codes.PermissionDenied, err.Error())
		}
		return status.Error(codes.Unavailable, err.Error())
	}
	return nil
}

func (s *Server) validateToken(ctx context.Context, token string) (TokenValidation, error) {
	var firstErr error
	if s.emailAuth != nil {
		data, err := s.emailAuth.ValidateEmailToken(token)
		if err == nil {
			return TokenValidation{Data: data, IssueCredentialsCookie: true}, nil
		}
		firstErr = err
	}
	for _, validator := range s.tokenValidators {
		if validator == nil {
			continue
		}
		validation, err := validator(ctx, token)
		if err == nil {
			return validation, nil
		}
		if firstErr == nil {
			firstErr = err
		}
	}
	if firstErr != nil {
		return TokenValidation{}, firstErr
	}
	return TokenValidation{}, fmt.Errorf("token validator unavailable")
}

func (s *Server) setCredentialsHeader(ctx context.Context, data oauth.AuthData) error {
	if s.credentialIssuer == nil {
		return status.Errorf(codes.FailedPrecondition, "credential cookie issuer is not configured")
	}
	if data.Creds == nil {
		return status.Errorf(codes.Internal, "cannot issue credential cookie without credentials")
	}
	prepared, cookie, err := s.credentialIssuer.PrepareCredentialsCookie(data, s.cookieOptions...)
	if err != nil {
		return status.Errorf(codes.Internal, "encode credentials: %v", err)
	}
	_ = prepared
	if err := grpc.SetHeader(ctx, metadata.Pairs("Set-Cookie", cookie.String())); err != nil {
		return status.Errorf(codes.Internal, "set credentials cookie header: %v", err)
	}
	return nil
}

func (s *Server) credentialsFromContext(ctx context.Context) (*oauth.CredentialsCookie, error) {
	if creds := oauth.GetCredentials(ctx); creds != nil {
		return creds, nil
	}
	creds, err := ogrpc.GetCredentialsAny(s.extractors, ctx)
	if err != nil {
		return nil, err
	}
	return creds, nil
}

func profileFromCredentials(creds *oauth.CredentialsCookie) *authpb.Profile {
	if creds == nil {
		return &authpb.Profile{}
	}
	identity := creds.Identity
	return &authpb.Profile{
		Email:        identityEmail(identity),
		Username:     identity.Username,
		Organization: identity.Organization,
		Groups:       append([]string(nil), identity.Groups...),
	}
}

func uniqueExtractors(extractors []*oauth.Extractor) []*oauth.Extractor {
	seen := make(map[*oauth.Extractor]struct{})
	unique := make([]*oauth.Extractor, 0, len(extractors))
	for _, extractor := range extractors {
		if extractor == nil {
			continue
		}
		if _, ok := seen[extractor]; ok {
			continue
		}
		seen[extractor] = struct{}{}
		unique = append(unique, extractor)
	}
	return unique
}

func statusFromError(defaultCode codes.Code, err error) error {
	if err == nil {
		return nil
	}
	if _, ok := status.FromError(err); ok {
		return err
	}
	return status.Error(defaultCode, err.Error())
}
