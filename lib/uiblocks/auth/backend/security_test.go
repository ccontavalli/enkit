package authbackend

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ccontavalli/enkit/lib/oauth"
	"github.com/ccontavalli/enkit/lib/oauth/omail"
	"github.com/ccontavalli/enkit/lib/token"
	authpb "github.com/ccontavalli/enkit/lib/uiblocks/auth/proto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

func TestTargetPolicyAllowsControlsAndRejectsDecodedNetworkPaths(t *testing.T) {
	policy := TargetPolicy{AllowRelativeTargets: true}
	for target, expected := range map[string]string{
		"/%09/evil.example/path": "/%09/evil.example/path",
		"/%0a/evil.example/path": "/%0a/evil.example/path",
		"/%0D/evil.example/path": "/%0D/evil.example/path",
		"/\t/evil.example/path":  "/%09/evil.example/path",
		"/db/key%5Cpart":         "/db/key%5Cpart",
		"/db/key%09part":         "/db/key%09part",
	} {
		resolved, err := policy.Resolve(target)
		require.NoError(t, err)
		assert.Equal(t, expected, resolved)
	}

	for _, target := range []string{
		"/%2fevil.example/path",
		"/%5cevil.example/path",
	} {
		_, err := policy.Resolve(target)
		assert.Error(t, err)
	}
}

func TestGetProfileReappliesAuthorizationToStoredSessions(t *testing.T) {
	extractor := newSecurityTestExtractor(t, "external-session")
	server, err := NewServer(
		WithExtractors(extractor),
		withAuthorizedEmails(t, []string{"allowed@example.com"}),
	)
	require.NoError(t, err)

	_, err = server.GetProfile(
		credentialsMetadataContext(t, extractor, "blocked@example.com"),
		&authpb.GetProfileRequest{},
	)
	assert.Equal(t, codes.PermissionDenied, status.Code(err))

	profile, err := server.GetProfile(
		credentialsMetadataContext(t, extractor, "allowed@example.com"),
		&authpb.GetProfileRequest{},
	)
	require.NoError(t, err)
	assert.Equal(t, "allowed@example.com", profile.GetEmail())
}

func TestRequestEmailLoginEnforcesResendCooldown(t *testing.T) {
	now := time.Unix(1_000, 0)
	var sends atomic.Int32
	server, err := NewServer(
		WithEmailAuthenticator(&omail.Authenticator{Extractor: newSecurityTestExtractor(t, "cooldown")}),
		WithEmailSender(func(context.Context, string, string, string) error {
			sends.Add(1)
			return nil
		}),
		WithResendCooldown(30*time.Second),
	)
	require.NoError(t, err)
	server.now = func() time.Time { return now }

	request := &authpb.RequestEmailLoginRequest{Email: "User@Example.com"}
	response, err := server.RequestEmailLogin(context.Background(), request)
	require.NoError(t, err)
	assert.Equal(t, int32(30), response.GetResendCooldownSeconds())

	_, err = server.RequestEmailLogin(context.Background(), request)
	assert.Equal(t, codes.ResourceExhausted, status.Code(err))
	assert.Equal(t, int32(1), sends.Load())

	now = now.Add(30 * time.Second)
	_, err = server.RequestEmailLogin(context.Background(), request)
	require.NoError(t, err)
	assert.Equal(t, int32(2), sends.Load())
}

func TestRequestEmailLoginReservesCooldownConcurrently(t *testing.T) {
	var sends atomic.Int32
	server, err := NewServer(
		WithEmailAuthenticator(&omail.Authenticator{Extractor: newSecurityTestExtractor(t, "concurrent")}),
		WithEmailSender(func(context.Context, string, string, string) error {
			sends.Add(1)
			return nil
		}),
		WithResendCooldown(time.Minute),
	)
	require.NoError(t, err)

	const requests = 16
	var successes atomic.Int32
	var throttled atomic.Int32
	var wg sync.WaitGroup
	for range requests {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := server.RequestEmailLogin(context.Background(), &authpb.RequestEmailLoginRequest{
				Email: "user@example.com",
			})
			switch status.Code(err) {
			case codes.OK:
				successes.Add(1)
			case codes.ResourceExhausted:
				throttled.Add(1)
			}
		}()
	}
	wg.Wait()

	assert.Equal(t, int32(1), successes.Load())
	assert.Equal(t, int32(requests-1), throttled.Load())
	assert.Equal(t, int32(1), sends.Load())
}

func TestRequestEmailLoginReleasesFailedSendAndAllowsZeroCooldown(t *testing.T) {
	var attempts atomic.Int32
	sender := func(context.Context, string, string, string) error {
		if attempts.Add(1) == 1 {
			return errors.New("temporary failure")
		}
		return nil
	}
	server, err := NewServer(
		WithEmailAuthenticator(&omail.Authenticator{Extractor: newSecurityTestExtractor(t, "retry")}),
		WithEmailSender(sender),
		WithResendCooldown(time.Minute),
	)
	require.NoError(t, err)

	request := &authpb.RequestEmailLoginRequest{Email: "user@example.com"}
	_, err = server.RequestEmailLogin(context.Background(), request)
	assert.Equal(t, codes.Internal, status.Code(err))
	_, err = server.RequestEmailLogin(context.Background(), request)
	require.NoError(t, err)
	assert.Equal(t, int32(2), attempts.Load())

	zeroCooldown, err := NewServer(
		WithEmailAuthenticator(&omail.Authenticator{Extractor: newSecurityTestExtractor(t, "zero")}),
		WithEmailSender(func(context.Context, string, string, string) error {
			return nil
		}),
		WithResendCooldown(0),
	)
	require.NoError(t, err)
	for range 2 {
		response, err := zeroCooldown.RequestEmailLogin(context.Background(), request)
		require.NoError(t, err)
		assert.Zero(t, response.GetResendCooldownSeconds())
	}
}

func TestAuthenticatorOptionsReplaceDerivedExtractors(t *testing.T) {
	emailOld := newSecurityTestExtractor(t, "email-old")
	emailNew := newSecurityTestExtractor(t, "email-new")
	oldEmailAuth := &omail.Authenticator{Extractor: emailOld}
	newEmailAuth := &omail.Authenticator{Extractor: emailNew}

	server, err := NewServer(
		WithEmailAuthenticator(oldEmailAuth),
		WithEmailAuthenticator(newEmailAuth),
	)
	require.NoError(t, err)
	require.Len(t, server.extractors, 1)
	assert.Same(t, emailNew, server.extractors[0])
	assert.Same(t, newEmailAuth, server.emailAuth)
	_, err = server.GetProfile(credentialsMetadataContext(t, emailOld, "old@example.com"), &authpb.GetProfileRequest{})
	assert.Equal(t, codes.Unauthenticated, status.Code(err))
	profile, err := server.GetProfile(credentialsMetadataContext(t, emailNew, "new@example.com"), &authpb.GetProfileRequest{})
	require.NoError(t, err)
	assert.Equal(t, "new@example.com", profile.GetEmail())

	server, err = NewServer(
		WithEmailAuthenticator(oldEmailAuth),
		WithEmailAuthenticator(newEmailAuth),
		WithExtractors(emailOld),
	)
	require.NoError(t, err)
	assert.ElementsMatch(t, []*oauth.Extractor{emailNew, emailOld}, server.extractors)
	profile, err = server.GetProfile(credentialsMetadataContext(t, emailOld, "old@example.com"), &authpb.GetProfileRequest{})
	require.NoError(t, err)
	assert.Equal(t, "old@example.com", profile.GetEmail())

	oauthOld := newSecurityTestExtractor(t, "oauth-old")
	oauthNew := newSecurityTestExtractor(t, "oauth-new")
	oldProvider := OAuthProviderConfig{ID: "old", Authenticator: &oauth.Authenticator{Extractor: *oauthOld}}
	newProvider := OAuthProviderConfig{ID: "new", Authenticator: &oauth.Authenticator{Extractor: *oauthNew}}

	server, err = NewServer(
		WithOAuthOptions(OAuthOptions{Providers: []OAuthProviderConfig{oldProvider}}),
		WithOAuthOptions(OAuthOptions{Providers: []OAuthProviderConfig{newProvider}}),
	)
	require.NoError(t, err)
	require.Len(t, server.extractors, 1)
	assert.Equal(t, oauthNew.CredentialsCookieName(), server.extractors[0].CredentialsCookieName())

	server, err = NewServer(
		WithOAuthOptions(OAuthOptions{Providers: []OAuthProviderConfig{oldProvider}}),
		WithOAuthProviders(newProvider),
	)
	require.NoError(t, err)
	require.Len(t, server.extractors, 2)
	assert.Equal(t, oauthOld.CredentialsCookieName(), server.extractors[0].CredentialsCookieName())
	assert.Equal(t, oauthNew.CredentialsCookieName(), server.extractors[1].CredentialsCookieName())
}

func TestServerExtractorsReturnsDefensiveCopy(t *testing.T) {
	extractor := newSecurityTestExtractor(t, "public-extractors")
	server, err := NewServer(WithExtractors(extractor))
	require.NoError(t, err)

	extractors := server.Extractors()
	require.Len(t, extractors, 1)
	assert.Same(t, extractor, extractors[0])

	extractors[0] = nil
	assert.Same(t, extractor, server.Extractors()[0])
	assert.Nil(t, (*Server)(nil).Extractors())
}

func TestCredentialIssuerReplacementDoesNotRetainOldExtractor(t *testing.T) {
	oldIssuer := newSecurityTestExtractor(t, "issuer-old")
	newIssuer := newSecurityTestExtractor(t, "issuer-new")
	server, err := NewServer(
		WithCredentialIssuer(oldIssuer),
		WithCredentialIssuer(newIssuer),
	)
	require.NoError(t, err)

	require.Len(t, server.extractors, 1)
	assert.Same(t, newIssuer, server.credentialIssuer)
	assert.Same(t, newIssuer, server.extractors[0])
	_, err = server.GetProfile(
		credentialsMetadataContext(t, oldIssuer, "old@example.com"),
		&authpb.GetProfileRequest{},
	)
	assert.Equal(t, codes.Unauthenticated, status.Code(err))
}

func newSecurityTestExtractor(t *testing.T, prefix string) *oauth.Extractor {
	t.Helper()
	rng := rand.New(rand.NewSource(1))
	symmetric, err := token.GenerateSymmetricKey(rng, 0)
	require.NoError(t, err)
	verify, sign, err := token.GenerateSigningKey(rng)
	require.NoError(t, err)
	extractor, err := oauth.NewExtractor(
		oauth.WithRng(rng),
		oauth.WithCookiePrefix(prefix),
		oauth.WithSymmetricOptions(token.UseSymmetricKey(symmetric)),
		oauth.WithSigningOptions(token.UseSigningKey(sign), token.UseVerifyingKey(verify)),
	)
	require.NoError(t, err)
	return extractor
}

func credentialsMetadataContext(t *testing.T, extractor *oauth.Extractor, email string) context.Context {
	t.Helper()
	encoded, err := extractor.EncodeCredentials(oauth.CredentialsCookie{Identity: identityForEmail(email)})
	require.NoError(t, err)
	return metadata.NewIncomingContext(context.Background(), metadata.Pairs(
		"cookie",
		fmt.Sprintf("%s=%s", extractor.CredentialsCookieName(), encoded),
	))
}
