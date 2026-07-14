package oauth

import (
	"math/rand"
	"testing"

	"github.com/ccontavalli/enkit/lib/srand"
	"github.com/ccontavalli/enkit/lib/token"
	"github.com/stretchr/testify/assert"
)

func TestSigningExtractorFlags(t *testing.T) {
	rng := rand.New(srand.Source)

	t.Run("NoKeys", func(t *testing.T) {
		flags := DefaultSigningExtractorFlags()
		_, err := NewExtractor(WithRng(rng), WithSigningExtractorFlags(flags))
		assert.NoError(t, err, "NewExtractor should succeed and generate keys if none are provided")
	})

	t.Run("AllKeysProvided", func(t *testing.T) {
		flags := DefaultSigningExtractorFlags()
		symmetricKey, err := token.GenerateSymmetricKey(rng, 256)
		assert.NoError(t, err)
		flags.SymmetricKey = symmetricKey

		verify, sign, err := token.GenerateSigningKey(rng)
		assert.NoError(t, err)
		flags.TokenSigningKey = (*sign.ToBytes())[:]
		flags.TokenVerifyingKey = (*verify.ToBytes())[:]

		_, err = NewExtractor(WithRng(rng), WithSigningExtractorFlags(flags))
		assert.NoError(t, err, "NewExtractor should succeed if all keys are provided")
	})

	t.Run("OnlySigningKey", func(t *testing.T) {
		flags := DefaultSigningExtractorFlags()
		_, sign, err := token.GenerateSigningKey(rng)
		assert.NoError(t, err)
		flags.TokenSigningKey = (*sign.ToBytes())[:]
		_, err = NewExtractor(WithRng(rng), WithSigningExtractorFlags(flags))
		assert.Error(t, err, "NewExtractor should fail if only a signing key is provided")
	})

	t.Run("OnlyVerifyingKey", func(t *testing.T) {
		flags := DefaultSigningExtractorFlags()
		verify, _, err := token.GenerateSigningKey(rng)
		assert.NoError(t, err)
		flags.TokenVerifyingKey = (*verify.ToBytes())[:]
		_, err = NewExtractor(WithRng(rng), WithSigningExtractorFlags(flags))
		assert.NoError(t, err, "NewExtractor should succeed if only a verifying key is provided for a signing extractor")
	})
}

func TestPrepareCredentialsCookiePreservesAuthData(t *testing.T) {
	rng := rand.New(srand.Source)
	extractor, err := NewExtractor(WithRng(rng), WithSigningExtractorFlags(DefaultSigningExtractorFlags()))
	assert.NoError(t, err)

	data, cookie, err := extractor.PrepareCredentialsCookie(AuthData{
		Creds: &CredentialsCookie{Identity: Identity{
			Id:           "email:required@example.com",
			Username:     "required",
			Organization: "example.com",
		}},
		Identities: []Identity{{
			Id:           "email:optional@example.com",
			Username:     "optional",
			Organization: "example.com",
		}},
		Target: "/target",
		State:  "state",
	})
	assert.NoError(t, err)
	assert.NotNil(t, cookie)
	assert.Len(t, data.Identities, 1)
	assert.Equal(t, "optional@example.com", data.Identities[0].GlobalName())
	assert.Equal(t, "/target", data.Target)
	assert.Equal(t, "state", data.State)
}
