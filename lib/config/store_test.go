package config_test

import (
	"testing"

	"github.com/ccontavalli/enkit/lib/config"
	"github.com/ccontavalli/enkit/lib/config/directory"
	"github.com/ccontavalli/enkit/lib/config/marshal"
	"github.com/stretchr/testify/assert"
)

func TestStoreImplementations(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	directory.Refresh()

	hd, err := directory.OpenHomeDir("application")
	assert.Nil(t, err)

	var _ = []config.Loader{
		hd,
	}

	var _ = []config.Store{
		config.OpenSimple(hd, marshal.Json),
		config.OpenMulti(hd, marshal.Toml, marshal.Json),
	}
}

func TestScopeEncoding(t *testing.T) {
	components, err := config.EncodeScope(config.DefaultKeyCodec(), "app/name", "namespace/name")
	assert.NoError(t, err)
	assert.Equal(t, []string{"app%2Fname", "namespace%2Fname"}, components)

	joined, err := config.JoinScope(config.DefaultKeyCodec(), "/", "app/name", "namespace/name")
	assert.NoError(t, err)
	assert.Equal(t, "app%2Fname/namespace%2Fname", joined)
}

func TestScopeValidation(t *testing.T) {
	assert.EqualError(t, config.ValidateScope(""), "workspace app name cannot be empty")
	assert.EqualError(t, config.ValidateScope("app", "namespace", ""), "workspace namespace component 1 cannot be empty")
	assert.NoError(t, config.ValidateScope("app", "namespace"))
}
