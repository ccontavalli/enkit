package oauth

import (
	"encoding/json"
	"math/rand"
	"testing"
	"time"

	"github.com/ccontavalli/enkit/lib/srand"
	"github.com/ccontavalli/enkit/lib/token"
	"github.com/pelletier/go-toml"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v2"
)

func TestRedirectorFlagsReadLegacySerializedFormats(t *testing.T) {
	legacy := map[string]string{
		"json": `{
			"Version": 1,
			"BaseCookie": "Identity",
			"LoginTime": 3600000000000,
			"MaxLoginTime": 86400000000000,
			"AuthURL": "https://identity.example.test/login"
		}`,
		"yaml": `extractorflags:
  version: 1
  basecookie: Identity
  logintime: 1h0m0s
  maxlogintime: 24h0m0s
authurl: https://identity.example.test/login
`,
		"toml": `AuthURL = "https://identity.example.test/login"
BaseCookie = "Identity"
LoginTime = "1h0m0s"
MaxLoginTime = "24h0m0s"
Version = 1
`,
	}
	decoders := map[string]func([]byte, interface{}) error{
		"json": json.Unmarshal,
		"yaml": yaml.Unmarshal,
		"toml": toml.Unmarshal,
	}

	for _, format := range []string{"json", "yaml", "toml"} {
		t.Run(format, func(t *testing.T) {
			decoded := DefaultRedirectorFlags()
			require.NoError(t, decoders[format]([]byte(legacy[format]), decoded))
			assert.Equal(t, 1, decoded.Version)
			assert.Equal(t, "Identity", decoded.BaseCookie)
			assert.Equal(t, time.Hour, decoded.LoginTime)
			assert.Equal(t, 24*time.Hour, decoded.MaxLoginTime)
			assert.Equal(t, "https://identity.example.test/login", decoded.AuthURL)
		})
	}
}

func TestSigningExtractorFlags(t *testing.T) {
	t.Run("NoKeys", func(t *testing.T) {
		flags := DefaultSigningExtractorFlags()
		_, err := NewExtractor(WithRng(srand.Default), WithSigningExtractorFlags(flags))
		assert.NoError(t, err, "NewExtractor should succeed and generate keys if none are provided")
		assert.Empty(t, flags.SymmetricKey)
		assert.Empty(t, flags.TokenSigningKey)
		assert.Empty(t, flags.TokenVerifyingKey)
	})

	t.Run("AllKeysProvided", func(t *testing.T) {
		flags := DefaultSigningExtractorFlags()
		symmetricKey, err := token.GenerateSymmetricKey(srand.Default, 256)
		assert.NoError(t, err)
		flags.SymmetricKey = symmetricKey

		verify, sign, err := token.GenerateSigningKey(srand.Default)
		assert.NoError(t, err)
		flags.TokenSigningKey = (*sign.ToBytes())[:]
		flags.TokenVerifyingKey = (*verify.ToBytes())[:]

		_, err = NewExtractor(WithRng(srand.Default), WithSigningExtractorFlags(flags))
		assert.NoError(t, err, "NewExtractor should succeed if all keys are provided")
	})

	t.Run("OnlySigningKey", func(t *testing.T) {
		flags := DefaultSigningExtractorFlags()
		_, sign, err := token.GenerateSigningKey(srand.Default)
		assert.NoError(t, err)
		flags.TokenSigningKey = (*sign.ToBytes())[:]
		_, err = NewExtractor(WithRng(srand.Default), WithSigningExtractorFlags(flags))
		assert.Error(t, err, "NewExtractor should fail if only a signing key is provided")
	})

	t.Run("OnlyVerifyingKey", func(t *testing.T) {
		flags := DefaultSigningExtractorFlags()
		verify, _, err := token.GenerateSigningKey(srand.Default)
		assert.NoError(t, err)
		flags.TokenVerifyingKey = (*verify.ToBytes())[:]
		_, err = NewExtractor(WithRng(srand.Default), WithSigningExtractorFlags(flags))
		assert.NoError(t, err, "NewExtractor should succeed if only a verifying key is provided for a signing extractor")
	})
}

func TestExtractorFlagsRequirePositiveLifetimes(t *testing.T) {
	for name, lifetimes := range map[string][2]time.Duration{
		"missing login":    {0, 24 * time.Hour},
		"missing maximum":  {time.Hour, 0},
		"negative login":   {-time.Second, 24 * time.Hour},
		"negative maximum": {time.Hour, -time.Second},
	} {
		t.Run(name, func(t *testing.T) {
			flags := &ExtractorFlags{
				SymmetricKey: []byte("0123456789abcdef"),
				LoginTime:    lifetimes[0],
				MaxLoginTime: lifetimes[1],
			}
			options := DefaultOptions(rand.New(rand.NewSource(1)))
			assert.Error(t, WithExtractorFlags(flags)(&options))
		})
	}
}

func TestPrepareCredentialsCookiePreservesAuthData(t *testing.T) {
	extractor, err := NewExtractor(WithRng(srand.Default), WithSigningExtractorFlags(DefaultSigningExtractorFlags()))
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
