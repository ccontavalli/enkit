package ogrpc

import (
	"context"
	"fmt"
	"math/rand"
	"testing"
	"time"

	"github.com/ccontavalli/enkit/lib/oauth"
	"github.com/ccontavalli/enkit/lib/srand"
	"github.com/ccontavalli/enkit/lib/token"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

func TestGetCredentialsAnyUsesFirstValidExtractor(t *testing.T) {
	first := newTestExtractor(t, "first")
	second := newTestExtractor(t, "second")
	encoded, err := second.EncodeCredentials(oauth.CredentialsCookie{
		Identity: oauth.Identity{
			Id:           "email:user@example.com",
			Username:     "user",
			Organization: "example.com",
		},
	})
	require.NoError(t, err)
	ctx := metadata.NewIncomingContext(context.Background(), metadata.Pairs(
		"cookie",
		fmt.Sprintf("%s=%s", second.CredentialsCookieName(), encoded),
	))

	creds, err := GetCredentialsAny([]*oauth.Extractor{first, second}, ctx)
	require.NoError(t, err)
	require.NotNil(t, creds)
	assert.Equal(t, "user@example.com", creds.Identity.GlobalName())
}

func TestGetCredentialsAnyRejectsMissingCookie(t *testing.T) {
	ctx := metadata.NewIncomingContext(context.Background(), metadata.Pairs("cookie", "other=value"))
	_, err := GetCredentialsAny([]*oauth.Extractor{newTestExtractor(t, "first")}, ctx)
	assert.Equal(t, codes.Unauthenticated, status.Code(err))
}

func newTestExtractor(t *testing.T, prefix string) *oauth.Extractor {
	t.Helper()
	rng := rand.New(srand.Source)
	symmetric, err := token.GenerateSymmetricKey(rng, 0)
	require.NoError(t, err)
	verify, sign, err := token.GenerateSigningKey(rng)
	require.NoError(t, err)
	extractor, err := oauth.NewExtractor(
		oauth.WithRng(rng),
		oauth.WithCookiePrefix(prefix),
		oauth.WithLoginTime(time.Hour),
		oauth.WithMaxLoginTime(24*time.Hour),
		oauth.WithSymmetricOptions(token.UseSymmetricKey(symmetric)),
		oauth.WithSigningOptions(token.UseSigningKey(sign), token.UseVerifyingKey(verify)),
	)
	require.NoError(t, err)
	return extractor
}
